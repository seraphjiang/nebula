package queryengine

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"log/slog"
	"math/rand/v2"
	"net/http"
	"sync"
	"time"

	"nebula.dev/nebula/core/server/apierr"
	"nebula.dev/nebula/core/server/query"
)

// ShadowSettings bound the extra load of shadow mode (it doubles the query load of what it samples, S-074).
type ShadowSettings struct {
	Percent     int           // share of requests that also run on the engine, 0 to 100
	MaxInFlight int           // shadow runs at once (default 2); beyond it the request is skipped
	Timeout     time.Duration // per shadow run (default 20s)
}

// Diff is the outcome of one shadow comparison. It holds hashes, counts and codes only: never a row, a value, a field name or a
// query text.
type Diff struct {
	Equal          bool
	Legacy, Engine Shape
}

// Shape is the comparable summary of one answer.
type Shape struct {
	Code   string // error code, "" for success
	Frames int
	Rows   int
	Layout string // hash of field names and types of every frame
	Values string // hash of all values
}

// Facade is the server path of POST /v1/query. It chooses by mode between the legacy router, the enforcement shell and both.
type Facade struct {
	Shell *Shell
	// Legacy is today's path (the language router of the datasource service). A non zero now pins relative times.
	Legacy func(ctx context.Context, req query.Request, now time.Time) (*query.Result, error)
	Mode   func(ctx context.Context) Mode
	Shadow func(ctx context.Context) ShadowSettings
	Log    *slog.Logger
	// ShadowContext prepares the context of a shadow run (the datasource service marks it so it skips the cost guard and its audit row says shadow).
	ShadowContext func(context.Context) context.Context
	// OnDiff receives every shadow comparison (tests and metrics); it must not block.
	OnDiff func(Diff)

	mu       sync.Mutex
	inflight chan struct{}
}

// Run is a datasource.QueryRunner.
func (f *Facade) Run(ctx context.Context, req query.Request) (*query.Result, error) {
	mode := ModeLegacy
	if f.Mode != nil {
		mode = f.Mode(ctx)
	}
	switch mode {
	case ModeEngine:
		return f.engine(ctx, req, time.Time{}, false)
	case ModeShadow:
		return f.shadow(ctx, req)
	}
	return f.Legacy(ctx, req, time.Time{})
}

func (f *Facade) engine(ctx context.Context, req query.Request, now time.Time, shadow bool) (*query.Result, error) {
	r := FromQuery(req)
	r.Now, r.Shadow = now, shadow
	res, err := f.Shell.Query(ctx, r)
	if err != nil {
		return nil, err
	}
	return ToQuery(res), nil
}

// FromQuery maps a POST /v1/query body to an engine request (one source, proxy).
func FromQuery(req query.Request) Request {
	r := Request{Sources: []SourceQuery{{Datasource: req.Datasource, Language: req.Language, Query: req.Text, Params: req.Params, Step: req.Step,
		Mode: req.Mode, TimeField: req.TimeField, Shape: req.Shape, TraceColumns: req.TraceColumns}},
		Limits: Limits{MaxRows: req.MaxRows}, Caller: Caller{Kind: "api"}}
	if req.TimeRange != nil {
		r.Time = &TimeRange{From: req.TimeRange.From, To: req.TimeRange.To}
	}
	return r
}

// ToQuery maps an engine result of the proxy path back to the body of POST /v1/query.
func ToQuery(res *Result) *query.Result {
	out := &query.Result{Frames: res.Frames, Warnings: res.Warnings}
	if len(res.Plan.Sources) == 1 {
		sp := res.Plan.Sources[0]
		out.Language, out.Datasource, out.DatasourceType, out.Text = sp.Language, sp.Datasource, sp.DatasourceType, sp.Text
	}
	return out
}

func (f *Facade) slot() func() {
	st := ShadowSettings{}
	if f.Shadow != nil {
		st = f.Shadow(context.Background())
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	n := st.MaxInFlight
	if n <= 0 {
		n = 2
	}
	if f.inflight == nil || cap(f.inflight) != n {
		f.inflight = make(chan struct{}, n)
	}
	select {
	case f.inflight <- struct{}{}:
		ch := f.inflight
		return func() { <-ch }
	default:
		return nil
	}
}

// shadow answers from the legacy path. On a bounded sample it then runs the engine as the same principal (the context carries it)
// with the same pinned clock and compares shapes and hashes in the background. The engine answer is never returned.
func (f *Facade) shadow(ctx context.Context, req query.Request) (*query.Result, error) {
	st := ShadowSettings{}
	if f.Shadow != nil {
		st = f.Shadow(ctx)
	}
	now := time.Now()
	res, err := f.Legacy(ctx, req, now)
	if st.Percent <= 0 || (st.Percent < 100 && rand.IntN(100) >= st.Percent) {
		return res, err
	}
	var ae *apierr.Error
	if errors.As(err, &ae) && ae.Status == http.StatusTooManyRequests {
		return res, err // the person was refused by the budget: a shadow run would run what the guard just refused
	}
	rel := f.slot()
	if rel == nil {
		return res, err
	}
	// compare what was answered, not a copy that later code may change
	legacy := summarize(res, err)
	timeout := st.Timeout
	if timeout <= 0 {
		timeout = 20 * time.Second
	}
	bg, cancel := context.WithTimeout(context.WithoutCancel(ctx), timeout)
	go func() {
		defer rel()
		defer cancel()
		defer func() { _ = recover() }() // a shadow run never takes the server down
		if f.ShadowContext != nil {
			bg = f.ShadowContext(bg)
		}
		eres, eerr := f.engine(bg, req, now, true)
		d := Diff{Legacy: legacy, Engine: summarize(eres, eerr)}
		d.Equal = d.Legacy == d.Engine
		if f.Log != nil && !d.Equal {
			f.Log.Warn("queryengine shadow diff", "legacyCode", d.Legacy.Code, "engineCode", d.Engine.Code, "legacyFrames", d.Legacy.Frames, "engineFrames", d.Engine.Frames,
				"legacyRows", d.Legacy.Rows, "engineRows", d.Engine.Rows, "layoutEqual", d.Legacy.Layout == d.Engine.Layout, "valuesEqual", d.Legacy.Values == d.Engine.Values)
		}
		if f.OnDiff != nil {
			f.OnDiff(d)
		}
	}()
	return res, err
}

func summarize(res *query.Result, err error) Shape {
	if err != nil {
		var ae *apierr.Error
		if errors.As(err, &ae) {
			return Shape{Code: ae.Code}
		}
		return Shape{Code: "error"}
	}
	s := Shape{Frames: len(res.Frames)}
	lh, vh := sha256.New(), sha256.New()
	for _, fr := range res.Frames {
		for _, fl := range fr.Fields {
			lh.Write([]byte(fl.Name + "\x00" + string(fl.Type) + "\x01"))
		}
		lh.Write([]byte("\x02" + string(fr.Meta.Shape)))
		if len(fr.Values) > 0 {
			s.Rows += len(fr.Values[0])
		}
		b, _ := json.Marshal(fr.Values)
		vh.Write(b)
	}
	s.Layout, s.Values = hex.EncodeToString(lh.Sum(nil)[:6]), hex.EncodeToString(vh.Sum(nil)[:6])
	return s
}
