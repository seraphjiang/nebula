package center

import (
	"context"
	"encoding/json"
	"io"
	"mime"
	"mime/multipart"
	"net/http"

	"nebula.dev/nebula/core/server/apierr"
	"nebula.dev/nebula/core/server/httpapi"
)

func decode[T any](b json.RawMessage) (T, error) {
	var v T
	if len(b) == 0 {
		return v, apierr.Validation("a JSON body is required", "")
	}
	if err := json.Unmarshal(b, &v); err != nil {
		return v, apierr.Validation("the request body does not match the schema", err.Error())
	}
	return v, nil
}

// readSubmission reads the multipart body of a submission: a `package` part (the .nebulaext) and a `signature` part (the .minisig text). The
// size is bounded here, before anything is parsed.
func readSubmission(r *httpapi.Request, max int64) ([]byte, string, error) {
	mt, params, perr := mime.ParseMediaType(r.ContentType)
	if perr != nil || mt != "multipart/form-data" || params["boundary"] == "" {
		return nil, "", apierr.New(http.StatusUnsupportedMediaType, "unsupported_media_type", "send multipart/form-data with a 'package' and a 'signature' part", "")
	}
	if r.Stream == nil {
		return nil, "", apierr.Validation("no body", "")
	}
	mr := multipart.NewReader(io.LimitReader(r.Stream, max+(64<<10)), params["boundary"])
	var archive []byte
	var sig string
	seen := map[string]bool{}
	for {
		part, err := mr.NextPart()
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, "", apierr.Validation("the upload is not valid multipart data", "")
		}
		name := part.FormName()
		if seen[name] {
			return nil, "", apierr.Validation("part "+name+" was sent twice", "")
		}
		seen[name] = true
		switch name {
		case "package":
			b, err := io.ReadAll(io.LimitReader(part, max+1))
			if err != nil {
				return nil, "", apierr.Validation("the package part could not be read", "")
			}
			if int64(len(b)) > max {
				return nil, "", apierr.New(http.StatusRequestEntityTooLarge, "payload_too_large", "the package is larger than the center limit", "")
			}
			archive = b
		case "signature":
			b, _ := io.ReadAll(io.LimitReader(part, 8<<10+1))
			if len(b) > 8<<10 {
				return nil, "", apierr.Validation("the signature is too large", "")
			}
			sig = string(b)
		default:
			return nil, "", apierr.Validation("unknown part "+name, "")
		}
	}
	if len(archive) == 0 || sig == "" {
		return nil, "", apierr.Validation("both a package and a signature part are required", "")
	}
	return archive, sig, nil
}

func items[T any](v []T) map[string]any { return map[string]any{"items": v} }

// Module is the HTTP surface (operations in api/openapi.yaml, tag center).
func (s *Service) Module() httpapi.Module {
	return httpapi.Module{Name: "center", Routes: s.Routes, Handlers: map[string]httpapi.Handler{
		"getCenterInfo": func(ctx context.Context, r *httpapi.Request) (any, error) { return s.GetInfo(ctx) },
		"createCenterInvite": func(ctx context.Context, r *httpapi.Request) (any, error) {
			req, err := decode[InviteRequest](r.Body)
			if err != nil {
				return nil, err
			}
			return s.CreateInvite(ctx, req)
		},
		"listCenterPublishers": func(ctx context.Context, r *httpapi.Request) (any, error) {
			v, err := s.ListPublishers(ctx)
			return items(v), err
		},
		"createCenterPublisher": func(ctx context.Context, r *httpapi.Request) (any, error) {
			req, err := decode[SignupRequest](r.Body)
			if err != nil {
				return nil, err
			}
			return s.Signup(ctx, req)
		},
		"getMyCenterPublisher": func(ctx context.Context, r *httpapi.Request) (any, error) {
			switch r.Query.Get("optional") {
			case "":
				return s.Me(ctx)
			case "true":
				return s.MeOrNone(ctx)
			}
			return nil, apierr.Validation("optional must be true", "Leave it out, or send optional=true.")
		},
		"setCenterPublisherStatus": func(ctx context.Context, r *httpapi.Request) (any, error) {
			req, err := decode[StatusRequest](r.Body)
			if err != nil {
				return nil, err
			}
			return s.SetPublisherStatus(ctx, r.Path["id"], req)
		},
		"addCenterPublisherKey": func(ctx context.Context, r *httpapi.Request) (any, error) {
			req, err := decode[KeyRequest](r.Body)
			if err != nil {
				return nil, err
			}
			return s.AddKey(ctx, req)
		},
		"retireCenterPublisherKey": func(ctx context.Context, r *httpapi.Request) (any, error) {
			return s.RetireKey(ctx, r.Path["keyId"])
		},
		"rotateCenterPublisherKey": func(ctx context.Context, r *httpapi.Request) (any, error) {
			req, err := decode[RotateRequest](r.Body)
			if err != nil {
				return nil, err
			}
			return s.RotateKey(ctx, r.Path["keyId"], req)
		},
		"revokeCenterPublisherKey": func(ctx context.Context, r *httpapi.Request) (any, error) {
			req, err := decode[ReasonRequest](r.Body)
			if err != nil {
				return nil, err
			}
			return s.RevokeKey(ctx, r.Path["keyId"], req)
		},
		"claimCenterNamespace": func(ctx context.Context, r *httpapi.Request) (any, error) {
			req, err := decode[ClaimRequest](r.Body)
			if err != nil {
				return nil, err
			}
			return s.ClaimNamespace(ctx, req)
		},
		"verifyCenterNamespace": func(ctx context.Context, r *httpapi.Request) (any, error) {
			req, err := decode[VerifyRequest](r.Body)
			if err != nil {
				return nil, err
			}
			return s.VerifyNamespace(ctx, req)
		},
		"submitCenterVersion": func(ctx context.Context, r *httpapi.Request) (any, error) {
			if _, err := s.person(ctx); err != nil { // before reading a byte of the body
				return nil, err
			}
			archive, sig, err := readSubmission(r, s.lims.MaxPackage)
			if err != nil {
				return nil, err
			}
			return s.Submit(ctx, archive, sig)
		},
		"listCenterSubmissions": func(ctx context.Context, r *httpapi.Request) (any, error) {
			v, err := s.ListSubmissions(ctx, r.Query.Get("state"))
			return items(v), err
		},
		"getCenterSubmission": func(ctx context.Context, r *httpapi.Request) (any, error) {
			return s.GetSubmission(ctx, r.Path["id"])
		},
		"approveCenterSubmission": func(ctx context.Context, r *httpapi.Request) (any, error) {
			return s.Approve(ctx, r.Path["id"])
		},
		"rejectCenterSubmission": func(ctx context.Context, r *httpapi.Request) (any, error) {
			req, err := decode[DecisionRequest](r.Body)
			if err != nil {
				return nil, err
			}
			return s.Reject(ctx, r.Path["id"], req)
		},
		"commentCenterSubmission": func(ctx context.Context, r *httpapi.Request) (any, error) {
			req, err := decode[CommentRequest](r.Body)
			if err != nil {
				return nil, err
			}
			return s.Comment(ctx, r.Path["id"], req)
		},
		"requestChangesCenterSubmission": func(ctx context.Context, r *httpapi.Request) (any, error) {
			req, err := decode[DecisionRequest](r.Body)
			if err != nil {
				return nil, err
			}
			return s.RequestChanges(ctx, r.Path["id"], req)
		},
		"checkCenterNamespace": func(ctx context.Context, r *httpapi.Request) (any, error) {
			req, err := decode[ClaimRequest](r.Body)
			if err != nil {
				return nil, err
			}
			return s.CheckNamespace(ctx, req)
		},
		"listCenterExtensions": func(ctx context.Context, r *httpapi.Request) (any, error) {
			v, err := s.ListExtensions(ctx)
			return items(v), err
		},
		"yankCenterVersion": func(ctx context.Context, r *httpapi.Request) (any, error) {
			req, err := decode[ReasonRequest](r.Body)
			if err != nil {
				return nil, err
			}
			return s.Yank(ctx, r.Path["id"], r.Path["version"], req)
		},
		"unyankCenterVersion": func(ctx context.Context, r *httpapi.Request) (any, error) {
			return s.Unyank(ctx, r.Path["id"], r.Path["version"])
		},
		"deprecateCenterVersion": func(ctx context.Context, r *httpapi.Request) (any, error) {
			req, err := decode[DeprecateRequest](r.Body)
			if err != nil {
				return nil, err
			}
			return s.Deprecate(ctx, r.Path["id"], r.Path["version"], req)
		},
		"revokeCenterVersion": func(ctx context.Context, r *httpapi.Request) (any, error) {
			req, err := decode[ReasonRequest](r.Body)
			if err != nil {
				return nil, err
			}
			return s.Revoke(ctx, r.Path["id"], r.Path["version"], req)
		},
		"publishCenterSubmission": func(ctx context.Context, r *httpapi.Request) (any, error) {
			return s.Publish(ctx, r.Path["id"])
		},
	}}
}
