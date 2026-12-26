package extstore

import (
	"bytes"
	"context"
	"encoding/json"
	"strconv"
	"time"

	"nebula.dev/nebula/core/server/apierr"
	"nebula.dev/nebula/core/server/audit"
	"nebula.dev/nebula/core/server/httpapi"
)

func decode[T any](b json.RawMessage) (T, error) {
	var v T
	dec := json.NewDecoder(bytes.NewReader(b))
	dec.DisallowUnknownFields()
	if len(b) == 0 {
		return v, nil
	}
	if err := dec.Decode(&v); err != nil {
		return v, apierr.Validation("the request body does not match the schema: "+err.Error(), "")
	}
	return v, nil
}

func parseTime(s string) (time.Time, error) {
	if s == "" {
		return time.Time{}, nil
	}
	t, err := time.Parse(time.RFC3339Nano, s)
	if err != nil {
		return t, apierr.Validation("not an RFC 3339 timestamp: "+s, "")
	}
	return t, nil
}

// Module exposes the store, update, revocation and audit operations.
func Module(s *Service, al *audit.Log) httpapi.Module {
	// Every handler runs with the request id on the context so audit rows can be joined with logs.
	w := func(h httpapi.Handler) httpapi.Handler {
		return func(ctx context.Context, r *httpapi.Request) (any, error) {
			return h(audit.WithRequestID(ctx, httpapi.RequestID(ctx)), r)
		}
	}
	return httpapi.Module{Name: "extstore", Handlers: map[string]httpapi.Handler{
		"listAuditEvents": w(func(ctx context.Context, r *httpapi.Request) (any, error) {
			if _, err := admin(ctx); err != nil {
				return nil, err
			}
			q := r.Query
			f := audit.Filter{Action: q.Get("action"), Target: q.Get("target"), Actor: q.Get("actor"), Cursor: q.Get("cursor")}
			var err error
			if f.Since, err = parseTime(q.Get("since")); err != nil {
				return nil, err
			}
			if f.Until, err = parseTime(q.Get("until")); err != nil {
				return nil, err
			}
			f.Limit, _ = strconv.Atoi(q.Get("limit"))
			return al.Query(ctx, f)
		}),
		"installRegistryExtension": w(func(ctx context.Context, r *httpapi.Request) (any, error) {
			req, err := decode[InstallRequest](r.Body)
			if err != nil {
				return nil, err
			}
			return s.Install(ctx, r.Path["id"], req, r.DryRun)
		}),
		"listExtensionVersions": w(func(ctx context.Context, r *httpapi.Request) (any, error) {
			return s.Versions(ctx, r.Path["id"])
		}),
		"stageExtensionUpdate": w(func(ctx context.Context, r *httpapi.Request) (any, error) {
			req, err := decode[UpdateRequest](r.Body)
			if err != nil {
				return nil, err
			}
			return s.StageUpdate(ctx, r.Path["id"], req, r.DryRun)
		}),
		"approveExtensionUpdate": w(func(ctx context.Context, r *httpapi.Request) (any, error) {
			req, err := decode[ApproveRequest](r.Body)
			if err != nil {
				return nil, err
			}
			return s.ApproveUpdate(ctx, r.Path["id"], req, r.DryRun)
		}),
		"rollbackExtension": w(func(ctx context.Context, r *httpapi.Request) (any, error) {
			return s.Rollback(ctx, r.Path["id"], r.DryRun)
		}),
		"listRevocations": w(func(ctx context.Context, r *httpapi.Request) (any, error) {
			items, err := s.ListRevocations(ctx)
			return map[string]any{"items": items}, err
		}),
		"refreshRevocations": w(func(ctx context.Context, r *httpapi.Request) (any, error) { return s.RefreshAs(ctx) }),
		"getStorePolicy":     w(func(ctx context.Context, r *httpapi.Request) (any, error) { return s.GetPolicy(ctx) }),
		"setStorePolicy": w(func(ctx context.Context, r *httpapi.Request) (any, error) {
			b, err := decode[struct {
				AllowUnsigned bool `json:"allowUnsigned"`
			}](r.Body)
			if err != nil {
				return nil, err
			}
			return s.SetAllowUnsigned(ctx, b.AllowUnsigned, r.DryRun)
		}),
		"addTrustedKey": w(func(ctx context.Context, r *httpapi.Request) (any, error) {
			b, err := decode[struct {
				PublicKey string `json:"publicKey"`
				Label     string `json:"label"`
			}](r.Body)
			if err != nil {
				return nil, err
			}
			return s.AddTrustedKey(ctx, b.PublicKey, b.Label, r.DryRun)
		}),
		"removeTrustedKey": w(func(ctx context.Context, r *httpapi.Request) (any, error) {
			return nil, s.RemoveTrustedKey(ctx, r.Path["keyId"], r.DryRun)
		}),
	}}
}
