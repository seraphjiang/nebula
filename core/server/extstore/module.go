package extstore

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"mime"
	"mime/multipart"
	"net/http"
	"strconv"
	"strings"
	"sync"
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

func adminCheck(ctx context.Context) error {
	_, err := admin(ctx)
	return err
}

// readUpload reads the multipart body as a stream: the package part is capped at max bytes (413 beyond it), the
// optional signature part at 8 KiB, and unknown or repeated parts are refused. Nothing is written to disk.
func readUpload(r *httpapi.Request, max int64) (archive []byte, sig string, err error) {
	mt, params, perr := mime.ParseMediaType(r.ContentType)
	if perr != nil || mt != "multipart/form-data" || params["boundary"] == "" {
		return nil, "", apierr.New(http.StatusUnsupportedMediaType, "unsupported_media_type", "send multipart/form-data with a 'package' part", "Example: curl -F package=@my.nebulaext")
	}
	if r.Stream == nil {
		return nil, "", apierr.Validation("no body", "")
	}
	mr := multipart.NewReader(io.LimitReader(r.Stream, max+(256<<10)), params["boundary"])
	seen := map[string]bool{}
	for {
		part, perr := mr.NextPart()
		if perr == io.EOF {
			break
		}
		if perr != nil {
			return nil, "", apierr.Validation("the upload is not valid multipart data: "+perr.Error(), "")
		}
		name := part.FormName()
		if seen[name] {
			return nil, "", apierr.Validation("part "+name+" was sent twice", "")
		}
		seen[name] = true
		switch name {
		case "package":
			if fn := part.FileName(); fn != "" && !strings.HasSuffix(fn, ".nebulaext") {
				return nil, "", apierr.New(http.StatusUnsupportedMediaType, "unsupported_media_type", "the package file must be named *.nebulaext", "Build it with `nebula ext pack`.")
			}
			b, rerr := io.ReadAll(io.LimitReader(part, max+1))
			if rerr != nil {
				return nil, "", apierr.Validation("the package part could not be read: "+rerr.Error(), "")
			}
			if int64(len(b)) > max {
				return nil, "", apierr.New(http.StatusRequestEntityTooLarge, "payload_too_large", "the package is larger than "+strconv.FormatInt(max, 10)+" bytes", "The limit is the config key extensions.upload.max_bytes.")
			}
			if len(b) < 2 || b[0] != 0x1f || b[1] != 0x8b {
				return nil, "", apierr.New(http.StatusUnsupportedMediaType, "unsupported_media_type", "the package is not a gzip archive", "A .nebulaext is a tar.gz built by `nebula ext pack`.")
			}
			archive = b
		case "signature":
			b, _ := io.ReadAll(io.LimitReader(part, 8<<10+1))
			if len(b) > 8<<10 {
				return nil, "", apierr.New(http.StatusRequestEntityTooLarge, "payload_too_large", "the signature is larger than 8 KiB", "")
			}
			sig = string(b)
		default:
			return nil, "", apierr.Validation("unknown part "+strconv.Quote(name), "Send 'package' and optionally 'signature'.")
		}
	}
	if archive == nil {
		return nil, "", apierr.Validation("the multipart body has no 'package' part", "")
	}
	return archive, sig, nil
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
	ver := newVerifier(al)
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
		"verifyAuditChain": w(func(ctx context.Context, r *httpapi.Request) (any, error) {
			p, err := admin(ctx)
			if err != nil {
				return nil, err
			}
			fresh := r.Query.Get("fresh") == "1" || r.Query.Get("fresh") == "true"
			return ver.answer(ctx, p.TenantID, fresh)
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
		"uploadExtension": w(func(ctx context.Context, r *httpapi.Request) (any, error) {
			if err := adminCheck(ctx); err != nil { // before reading a byte of the body
				return nil, err
			}
			release, err := s.AcquireUpload()
			if err != nil {
				return nil, err
			}
			defer release()
			archive, sig, err := readUpload(r, s.UploadLimit())
			if err != nil {
				return nil, err
			}
			return s.Upload(ctx, archive, sig, r.DryRun)
		}),
		"listRegistryTypes": w(func(ctx context.Context, r *httpapi.Request) (any, error) {
			items, err := s.RegistryTypes(ctx)
			return map[string]any{"items": items}, err
		}),
		"listRegistries": w(func(ctx context.Context, r *httpapi.Request) (any, error) {
			items, err := s.ListRegistries(ctx)
			return map[string]any{"items": items}, err
		}),
		"addRegistry": w(func(ctx context.Context, r *httpapi.Request) (any, error) {
			req, err := decode[AddRegistryRequest](r.Body)
			if err != nil {
				return nil, err
			}
			return s.AddRegistry(ctx, req, r.DryRun)
		}),
		"removeRegistry": w(func(ctx context.Context, r *httpapi.Request) (any, error) {
			return nil, s.RemoveRegistry(ctx, r.Path["name"], r.DryRun)
		}),
		"setRegistryCredentials": w(func(ctx context.Context, r *httpapi.Request) (any, error) {
			creds, err := decode[map[string]string](r.Body)
			if err != nil {
				return nil, err
			}
			return nil, s.SetRegistryCredentials(ctx, r.Path["name"], creds, r.DryRun)
		}),
		"listRegistryExtensions": w(func(ctx context.Context, r *httpapi.Request) (any, error) {
			items, err := s.ListRegistryExtensions(ctx, r.Path["name"], r.Query.Get("q"))
			return map[string]any{"items": items}, err
		}),
		"reviewRegistryExtension": w(func(ctx context.Context, r *httpapi.Request) (any, error) {
			return s.ReviewRegistryExtension(ctx, r.Path["name"], r.Path["id"], r.Query.Get("version"))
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

var verifyKinds = map[string]string{
	"row_changed":        "A row of the audit log was changed after it was written.",
	"row_missing":        "A row of the audit log was removed or replaced.",
	"tail_removed":       "The end of the audit log was removed.",
	"chain_rewritten":    "The audit chain was rewritten after a checkpoint was taken.",
	"checkpoint_altered": "A checkpoint file was altered or cannot be read with this server's key.",
	"head_rolled_back":   "The log or its checkpoint file ends before the head the vault recorded: rows were cut off, or the data is older than the vault.",
	"scheme_downgrade":   "Rows are unkeyed or name no checkpoint although the rows before them do: the chain was rewritten without the vault's keys.",
	"row_key_unreadable": "The audit row key could not be read from the vault: the log takes no keyed rows until it can.",
	"row_key_missing":    "Rows were written with a key this vault does not have: the vault was replaced or emptied.",
	"checkpoint_missing": "The checkpoint file was cut or removed: the rows name a checkpoint it no longer has.",
}

// The verify route (R153-01, R154-03, p65a). A check reads every row, so the instance runs at most one at a time and at most one every
// verifyMinAge. The raw result is cached (kind, who owns the first bad row, flags, checkedAt; no counts) and every caller gets it filtered for their
// own workspace: a caller never gets a 429 and a check never blocks an audit write (it reads in chunks). Callers that arrive while a check runs
// share it. `fresh` asks for a new check: it gets one only when the cached one is older than verifyMinAge (so no workspace can force more than one
// check per verifyMinAge, and all together not more than the instance runs); otherwise it is answered from the cache (cached: true) and the caller reads checkedAt. A request without
// `fresh` takes a cached result up to verifyMaxAge old (Home and Settings open on every page view).
const (
	verifyMinAge = 30 * time.Second
	verifyMaxAge = 5 * time.Minute
)

type verifier struct {
	al    *audit.Log
	now   func() time.Time
	check func(ctx context.Context) (audit.Result, error) // the check; tests replace it

	mu       sync.Mutex
	have     bool
	last     audit.Result
	lastAt   time.Time     // when the cached check finished
	inflight chan struct{} // closed when the running check is done
	flight   *verifyFlight // its result
}

type verifyFlight struct {
	res audit.Result
	err error
}

func newVerifier(al *audit.Log) *verifier {
	v := &verifier{al: al, now: time.Now}
	v.check = func(ctx context.Context) (audit.Result, error) {
		r, err := al.Check(ctx, al.Options(0))
		if err == nil {
			al.Observe(ctx, r) // the state word, the notice and the resolve are the same as for the scheduled check (p70a)
		}
		return r, err
	}
	return v
}

// answer is the route's answer for one workspace.
func (v *verifier) answer(ctx context.Context, tn string, fresh bool) (any, error) {
	res, cached, err := v.get(ctx, tn, fresh)
	if err != nil {
		return nil, apierr.Internal()
	}
	body := verifyBody(res, tn, cached)
	if cached {
		// a check run right after a repair is answered from the cache: say when a new one is accepted (X25.p25-2)
		v.mu.Lock()
		next := v.lastAt.Add(verifyMinAge).UTC()
		if next.Nanosecond() != 0 {
			next = next.Truncate(time.Second).Add(time.Second) // the answer has whole seconds: round up, never name a moment that is still too early
		}
		body["nextCheckAt"] = next.Format(time.RFC3339)
		v.mu.Unlock()
	}
	return body, nil
}

func (v *verifier) get(ctx context.Context, tn string, fresh bool) (audit.Result, bool, error) {
	for {
		v.mu.Lock()
		now := v.now()
		age := now.Sub(v.lastAt)
		if v.inflight != nil { // share the running check
			done := v.inflight
			v.mu.Unlock()
			select {
			case <-done:
			case <-ctx.Done():
				return audit.Result{}, false, ctx.Err()
			}
			v.mu.Lock()
			f := v.flight
			v.mu.Unlock()
			if f == nil {
				continue
			}
			return f.res, false, f.err
		}
		if v.have {
			want := verifyMaxAge
			if fresh {
				want = verifyMinAge // a new check only when the last is older than this: it is also each workspace's bound for forcing one
			}
			if age < want {
				res := v.last
				v.mu.Unlock()
				return res, true, nil
			}
		}
		done := make(chan struct{})
		v.inflight, v.flight = done, nil
		v.mu.Unlock()
		// the check belongs to the instance, not to the caller that started it: a caller that goes away does not cancel it for the others
		cctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Minute)
		res, err := v.check(cctx)
		cancel()
		v.mu.Lock()
		v.flight = &verifyFlight{res: res, err: err}
		if err == nil {
			v.have, v.last, v.lastAt = true, res, v.now()
		}
		v.inflight = nil
		close(done)
		v.mu.Unlock()
		return res, false, err
	}
}

// verifyBody is the raw result as one workspace may see it: the kind of break, and the row number and wording only when the first bad row is its own.
func verifyBody(res audit.Result, tn string, cached bool) map[string]any {
	notes := res.Notes
	if notes == nil {
		notes = []string{} // the spec says an array: a nil slice would answer null
	}
	out := map[string]any{"state": res.State, "checkedAt": res.At, "cached": cached, "full": res.Full, "anchor": res.Anchor, "checkpointKeyed": res.Keyed,
		"rowsKeyed": res.RowsKeyed, "headSealed": res.Sealed, "anchorConfigured": res.External, "anchorGaps": res.Gaps, "anchorBehind": res.Behind, "anchorFailures": res.Failures, "notes": notes}
	if res.State == audit.StateBroken {
		out["kind"] = res.Kind
		out["reason"] = verifyKinds[res.Kind]
		switch {
		case res.BadOwner == tn:
			out["reason"], out["firstBadSeq"] = res.Reason, res.BadSeq
		case res.BadOwner != "":
			out["elsewhere"] = true
		}
	}
	return out
}
