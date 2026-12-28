package corr_test

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"nebula.dev/nebula/core/server/apierr"
	"nebula.dev/nebula/core/server/corr"
)

const goodTP = "00-4bf92f3577b34da6a3ce929d0e0e4736-00f067aa0ba902b7-01"

func TestParseTraceparentStrict(t *testing.T) {
	if tid, pid, fl, ok := corr.ParseTraceparent(goodTP); !ok || tid != "4bf92f3577b34da6a3ce929d0e0e4736" || pid != "00f067aa0ba902b7" || fl != 1 {
		t.Fatalf("good header refused: %v", ok)
	}
	bad := []string{"", "x", goodTP + "-extra", goodTP + " ", " " + goodTP, strings.ToUpper(goodTP), "01" + goodTP[2:], "ff" + goodTP[2:],
		"00-00000000000000000000000000000000-00f067aa0ba902b7-01", "00-4bf92f3577b34da6a3ce929d0e0e4736-0000000000000000-01",
		"00-zzf92f3577b34da6a3ce929d0e0e4736-00f067aa0ba902b7-01", "00-4bf92f3577b34da6a3ce929d0e0e473-00f067aa0ba902b7-01",
		"00-4bf92f3577b34da6a3ce929d0e0e4736-00f067aa0ba902b7-0g", "00-4bf92f3577b34da6a3ce929d0e0e4736-00f067aa0ba902b7-01\n", "00_4bf92f3577b34da6a3ce929d0e0e4736_00f067aa0ba902b7_01",
		"00-4bf92f3577b34da6a3ce929d0e0e4736-00f067aa0ba902b7-01\x00", strings.Repeat("0", 5000)}
	for _, s := range bad {
		if _, _, _, ok := corr.ParseTraceparent(s); ok {
			t.Errorf("accepted %q", s)
		}
	}
}

func TestParseCorrelationStrict(t *testing.T) {
	id := corr.NewCorrelation()
	if len(id) != 28 {
		t.Fatalf("id %q", id)
	}
	if _, ok := corr.ParseCorrelation(id); !ok {
		t.Fatal("own id refused")
	}
	for _, s := range []string{"", "c_", strings.ToUpper(id), id + "a", id[:27], "x_" + id[2:], "c_" + strings.Repeat("1", 26), "c_" + strings.Repeat("a", 25) + "\n", "c_" + strings.Repeat("a", 25) + "é", "c_<script>aaaaaaaaaaaaaaaaaaa"} {
		if _, ok := corr.ParseCorrelation(s); ok {
			t.Errorf("accepted %q", s)
		}
	}
}

func req(h map[string]string) *http.Request {
	r := httptest.NewRequest("GET", "/v1/x", nil)
	for k, v := range h {
		r.Header.Set(k, v)
	}
	return r
}

func TestBeginTakesValidAndReplacesInvalid(t *testing.T) {
	own := corr.NewCorrelation()
	_, i := corr.Begin(req(map[string]string{corr.HeaderCorrelation: own, corr.HeaderTraceparent: goodTP}))
	if i.Correlation != own || i.TraceID != "4bf92f3577b34da6a3ce929d0e0e4736" || i.ParentSpanID != "00f067aa0ba902b7" || i.SpanID == "00f067aa0ba902b7" || !i.FromClient {
		t.Errorf("valid values not continued: %+v", i)
	}
	evil := "c_aaaaaaaaaaaaaaaaaaaaaaaaaa\r\nX-Injected: 1"
	_, j := corr.Begin(req(map[string]string{corr.HeaderCorrelation: "x" + evil, corr.HeaderTraceparent: "00-ZZ"}))
	if j.Correlation == "" || strings.Contains(j.Correlation, "Injected") || j.TraceID == "" || j.ParentSpanID != "" || j.FromClient {
		t.Errorf("invalid values not replaced: %+v", j)
	}
	if _, ok := corr.ParseCorrelation(j.Correlation); !ok {
		t.Errorf("replacement not valid: %q", j.Correlation)
	}
}

func TestBeginIsIdempotentAndHeadersAreSanitized(t *testing.T) {
	r, i := corr.Begin(req(nil))
	r2, i2 := corr.Begin(r)
	if i != i2 || r2 != r {
		t.Error("second Begin changed the context")
	}
	w := httptest.NewRecorder()
	corr.SetResponseHeaders(w.Header(), i)
	if w.Header().Get(corr.HeaderCorrelation) != i.Correlation || w.Header().Get(corr.HeaderRequestID) != i.RequestID {
		t.Error("headers missing")
	}
	tp := w.Header().Get(corr.HeaderTraceresp)
	if _, _, _, ok := corr.ParseTraceparent(tp); !ok {
		t.Errorf("traceresponse is not a valid traceparent: %q", tp)
	}
}

// the sampled flag of a client does not decide anything: the decision is the server's, by trace id
func TestSamplingIsServersDecision(t *testing.T) {
	defer corr.SetSampling(10)
	corr.SetSampling(0)
	_, i := corr.Begin(req(map[string]string{corr.HeaderTraceparent: goodTP}))
	if i.Sampled {
		t.Error("client flag forced sampling")
	}
	corr.SetSampling(100)
	_, i = corr.Begin(req(map[string]string{corr.HeaderTraceparent: strings.TrimSuffix(goodTP, "01") + "00"}))
	if !i.Sampled {
		t.Error("server rate ignored")
	}
}

func TestSpans(t *testing.T) {
	defer corr.SetSampling(10)
	defer corr.SetSpanSink(nil)
	corr.SetSampling(100)
	var mu sync.Mutex
	var got []corr.SpanRecord
	corr.SetSpanSink(func(r corr.SpanRecord) { mu.Lock(); got = append(got, r); mu.Unlock() })
	r, root := corr.Begin(req(nil))
	ctx, sp := corr.Start(r.Context(), "queryengine.source")
	sp.Set("datasource.type", "prometheus").Set("rows", 12).Set("not.allowed", "x").Set("tenant", "a@b.io")
	sp.End(apierr.New(500, "upstream_failed", "SECRET-MESSAGE token=abc", ""))
	_, child := corr.Start(ctx, "user supplied \n name")
	child.End(errors.New("x"))
	if len(got) != 2 {
		t.Fatalf("spans: %d", len(got))
	}
	a := got[0]
	if a.TraceID != root.TraceID || a.ParentSpanID != root.SpanID || a.Correlation != root.Correlation || a.ErrorClass != "upstream_failed" {
		t.Errorf("%+v", a)
	}
	if _, ok := a.Attrs["not.allowed"]; ok || a.Attrs["rows"] != 12 {
		t.Errorf("attrs %v", a.Attrs)
	}
	if v, _ := a.Attrs["tenant"].(string); strings.Contains(v, "a@b.io") {
		t.Errorf("personal data in attribute: %v", a.Attrs)
	}
	if got[1].Name != "invalid.name" || got[1].ParentSpanID != a.SpanID {
		t.Errorf("child %+v", got[1])
	}
	// no context, no sink, not sampled: nil span is safe
	_, nsp := corr.Start(context.Background(), "x")
	nsp.Set("rows", 1).End(nil)
}

func TestDetachedAndInject(t *testing.T) {
	ctx := corr.Detached(context.Background())
	i := corr.From(ctx)
	if _, ok := corr.ParseCorrelation(i.Correlation); !ok || i.TraceID == "" {
		t.Fatalf("%+v", i)
	}
	h := http.Header{}
	corr.Inject(h, ctx)
	if _, _, _, ok := corr.ParseTraceparent(h.Get(corr.HeaderTraceparent)); !ok || h.Get(corr.HeaderCorrelation) != i.Correlation {
		t.Errorf("%v", h)
	}
	h2 := http.Header{}
	corr.Inject(h2, context.Background())
	if len(h2) != 0 {
		t.Error("injected without context")
	}
}

// R60-04: a client cannot choose the sampling outcome by choosing its trace id.
func TestClientTraceIDCannotForceSampling(t *testing.T) {
	defer corr.SetSampling(10)
	corr.SetSampling(10)
	n, hit := 3000, 0
	for i := 0; i < n; i++ {
		// a trace id whose last eight hex digits are zero was always sampled by the old rule
		tp := "00-4bf92f3577b34da6a3ce929d00000000-00f067aa0ba902b7-01"
		if _, i2 := corr.Begin(req(map[string]string{corr.HeaderTraceparent: tp})); i2.Sampled {
			hit++
		}
	}
	if share := float64(hit) / float64(n); share < 0.05 || share > 0.17 {
		t.Errorf("chosen low-tail ids are sampled %.3f of the time, want about 0.10", share)
	}
	lo := 0
	for i := 0; i < n; i++ {
		tp := "00-4bf92f3577b34da6a3ce929dffffffff-00f067aa0ba902b7-00"
		if _, i2 := corr.Begin(req(map[string]string{corr.HeaderTraceparent: tp})); i2.Sampled {
			lo++
		}
	}
	if lo == 0 {
		t.Error("high-tail ids are never sampled: the client chooses the outcome")
	}
	corr.SetSampling(0)
	if _, i3 := corr.Begin(req(map[string]string{corr.HeaderTraceparent: goodTP})); i3.Sampled {
		t.Error("rate 0 sampled")
	}
	corr.SetSampling(100)
	if _, i3 := corr.Begin(req(map[string]string{corr.HeaderTraceparent: strings.TrimSuffix(goodTP, "01") + "00"})); !i3.Sampled {
		t.Error("rate 100 not sampled")
	}
}
