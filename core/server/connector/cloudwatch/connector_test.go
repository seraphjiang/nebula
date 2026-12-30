package cloudwatch

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"nebula.dev/nebula/core/server/apierr"
	"nebula.dev/nebula/core/server/connector"
)

const (
	secretKey = "SUPERSECRETKEY/abc"
	cfgJSON   = `{"region":"eu-west-1","timeoutSeconds":5}`
)

type fakeAWS struct {
	mu       sync.Mutex
	srv      *httptest.Server
	handler  func(w http.ResponseWriter, r *http.Request, form url.Values, body []byte)
	requests []string // action or target
}

func newFake(t *testing.T, h func(w http.ResponseWriter, r *http.Request, form url.Values, body []byte)) *fakeAWS {
	f := &fakeAWS{handler: h}
	f.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		buf := new(strings.Builder)
		b := make([]byte, 1<<16)
		for {
			n, err := r.Body.Read(b)
			buf.Write(b[:n])
			if err != nil {
				break
			}
		}
		body := []byte(buf.String())
		auth := r.Header.Get("Authorization")
		if !strings.HasPrefix(auth, "AWS4-HMAC-SHA256 Credential=AKIATEST/") || !strings.Contains(auth, "/eu-west-1/") {
			http.Error(w, "unsigned", 403)
			return
		}
		form, _ := url.ParseQuery(string(body))
		f.mu.Lock()
		if tg := r.Header.Get("X-Amz-Target"); tg != "" {
			f.requests = append(f.requests, tg)
		} else {
			f.requests = append(f.requests, form.Get("Action"))
		}
		f.mu.Unlock()
		f.handler(w, r, form, body)
	}))
	old := endpointFor
	endpointFor = func(service, region string) string { return f.srv.URL + "/" }
	oldI, oldM := pollInitial, pollMax
	pollInitial, pollMax = time.Millisecond, 2*time.Millisecond
	t.Cleanup(func() { f.srv.Close(); endpointFor = old; pollInitial, pollMax = oldI, oldM })
	return f
}

func inst() connector.Instance {
	return connector.Instance{ID: "x", Config: json.RawMessage(cfgJSON),
		Secrets: map[string]string{"accessKeyId": "AKIATEST", "secretAccessKey": secretKey}}
}

func run(t *testing.T, q string, from, to time.Time, max int) ([]connector.Frame, error) {
	return (&Connector{}).Query(context.Background(), inst(), connector.Request{Query: json.RawMessage(q), From: from, To: to, MaxRows: max})
}

var t0 = time.Date(2024, 5, 1, 12, 0, 0, 0, time.UTC)

const metricXML1 = `<GetMetricDataResponse xmlns="http://monitoring.amazonaws.com/doc/2010-08-01/"><GetMetricDataResult>
<MetricDataResults><member><Id>cpu</Id><Label>CPUUtilization</Label>
<Timestamps><member>2024-05-01T12:00:00Z</member><member>2024-05-01T12:05:00Z</member></Timestamps>
<Values><member>12.5</member><member>14.25</member></Values><StatusCode>PartialData</StatusCode>
<Messages><member><Code>MaxMetricsExceeded</Code><Value>too many</Value></member></Messages></member></MetricDataResults>
<NextToken>tok2</NextToken></GetMetricDataResult></GetMetricDataResponse>`
const metricXML2 = `<GetMetricDataResponse><GetMetricDataResult><MetricDataResults><member><Id>cpu</Id><Label>CPUUtilization</Label>
<Timestamps><member>2024-05-01T12:10:00Z</member></Timestamps><Values><member>20</member></Values><StatusCode>Complete</StatusCode></member>
</MetricDataResults></GetMetricDataResult></GetMetricDataResponse>`

func TestGetMetricDataPaginationAndFrames(t *testing.T) {
	f := newFake(t, func(w http.ResponseWriter, r *http.Request, form url.Values, _ []byte) {
		if form.Get("MetricDataQueries.member.1.MetricStat.Metric.Dimensions.member.1.Name") != "InstanceId" ||
			form.Get("MetricDataQueries.member.1.MetricStat.Stat") != "Average" ||
			form.Get("MetricDataQueries.member.1.MetricStat.Period") != "60" {
			t.Errorf("bad form: %v", form)
		}
		if form.Get("NextToken") == "tok2" {
			w.Write([]byte(metricXML2))
			return
		}
		w.Write([]byte(metricXML1))
	})
	fr, err := run(t, `{"kind":"metrics","queries":[{"id":"cpu","namespace":"AWS/EC2","metricName":"CPUUtilization","dimensions":{"InstanceId":"i-0abc"},"stat":"Average"}]}`, t0, t0.Add(time.Hour), 0)
	if err != nil {
		t.Fatal(err)
	}
	if len(f.requests) != 2 || len(fr) != 1 {
		t.Fatalf("reqs=%v frames=%d", f.requests, len(fr))
	}
	g := fr[0]
	if len(g.Values[0]) != 3 || g.Values[1][2] != 20.0 || g.Values[0][0] != "2024-05-01T12:00:00Z" {
		t.Fatalf("values %v", g.Values)
	}
	l := g.Fields[1].Labels
	if l["InstanceId"] != "i-0abc" || l["__name__"] != "CPUUtilization" || l["__namespace__"] != "AWS/EC2" {
		t.Fatalf("labels %v", l)
	}
	if len(g.Meta.Warnings) != 2 {
		t.Fatalf("warnings %v", g.Meta.Warnings)
	}
}

func TestGetMetricDataRowCap(t *testing.T) {
	newFake(t, func(w http.ResponseWriter, r *http.Request, form url.Values, _ []byte) { w.Write([]byte(metricXML1)) })
	fr, err := run(t, `{"kind":"metrics","queries":[{"id":"cpu","namespace":"AWS/EC2","metricName":"CPUUtilization","stat":"Sum"}]}`, t0, t0.Add(time.Hour), 1)
	if err != nil {
		t.Fatal(err)
	}
	if len(fr[0].Values[0]) != 1 || !fr[0].Meta.Truncated {
		t.Fatalf("cap not enforced: %+v", fr[0])
	}
}

func TestPageCapStopsRunawayTokens(t *testing.T) {
	var n int32
	newFake(t, func(w http.ResponseWriter, r *http.Request, form url.Values, _ []byte) {
		atomic.AddInt32(&n, 1)
		w.Write([]byte(metricXML1)) // always returns NextToken
	})
	fr, err := run(t, `{"kind":"metrics","queries":[{"id":"cpu","namespace":"N","metricName":"M","stat":"Sum"}]}`, t0, t0.Add(time.Hour), 1000000)
	if err != nil {
		t.Fatal(err)
	}
	if n != maxPages || !fr[0].Meta.Truncated {
		t.Fatalf("pages=%d truncated=%v", n, fr[0].Meta.Truncated)
	}
}

func TestMetricValidation(t *testing.T) {
	newFake(t, func(w http.ResponseWriter, r *http.Request, form url.Values, _ []byte) {
		t.Error("must not call upstream")
	})
	for name, q := range map[string]string{
		"no range":   `{"kind":"metrics","queries":[{"id":"a","namespace":"N","metricName":"M","stat":"Sum"}]}`,
		"bad id":     `{"kind":"metrics","queries":[{"id":"A-1","namespace":"N","metricName":"M","stat":"Sum"}]}`,
		"no stat":    `{"kind":"metrics","queries":[{"id":"a","namespace":"N","metricName":"M"}]}`,
		"dup":        `{"kind":"metrics","queries":[{"id":"a","expression":"1"},{"id":"a","expression":"2"}]}`,
		"unknown":    `{"kind":"metrics","bogus":1}`,
		"bad kind":   `{"kind":"drop"}`,
		"empty list": `{"kind":"metrics","queries":[]}`,
	} {
		from, to := t0, t0.Add(time.Hour)
		if name == "no range" {
			from, to = time.Time{}, time.Time{}
		}
		_, err := run(t, q, from, to, 0)
		var ae *apierr.Error
		if !errors.As(err, &ae) || ae.Status != 422 {
			t.Errorf("%s: want validation error, got %v", name, err)
		}
	}
}

func TestConfigValidation(t *testing.T) {
	c := &Connector{}
	for _, cfg := range []string{`{"region":"evil.com/x"}`, `{"region":"us-east-1/../x"}`, `{}`, `{"region":"us-east-1","endpoint":"http://169.254.169.254"}`, `{"region":"us-east-1","timeoutSeconds":999}`} {
		err := c.Test(context.Background(), connector.Instance{Config: json.RawMessage(cfg), Secrets: map[string]string{"accessKeyId": "a", "secretAccessKey": "b"}})
		if err == nil {
			t.Errorf("config %s accepted", cfg)
		}
	}
	if err := c.Test(context.Background(), connector.Instance{Config: json.RawMessage(`{"region":"us-east-1"}`)}); err == nil {
		t.Error("missing secrets accepted")
	}
	if got := endpointFor("monitoring", "us-east-1"); got != "https://monitoring.us-east-1.amazonaws.com/" {
		t.Error(got)
	}
	if got := endpointFor("logs", "cn-north-1"); got != "https://logs.cn-north-1.amazonaws.com.cn/" {
		t.Error(got)
	}
}

func TestListMetricsAndTest(t *testing.T) {
	newFake(t, func(w http.ResponseWriter, r *http.Request, form url.Values, _ []byte) {
		if form.Get("Namespace") != "AWS/EC2" && form.Get("Action") == "ListMetrics" && form.Get("Namespace") != "" {
			t.Error("namespace not forwarded")
		}
		w.Write([]byte(`<ListMetricsResponse><ListMetricsResult><Metrics>
<member><Namespace>AWS/EC2</Namespace><MetricName>CPUUtilization</MetricName><Dimensions><member><Name>InstanceId</Name><Value>i-1</Value></member></Dimensions></member>
<member><Namespace>AWS/EC2</Namespace><MetricName>NetworkIn</MetricName><Dimensions/></member></Metrics></ListMetricsResult></ListMetricsResponse>`))
	})
	fr, err := run(t, `{"kind":"listMetrics","namespace":"AWS/EC2"}`, time.Time{}, time.Time{}, 0)
	if err != nil {
		t.Fatal(err)
	}
	if len(fr[0].Values[1]) != 2 || fr[0].Values[1][1] != "NetworkIn" || fr[0].Values[2][0].(map[string]string)["InstanceId"] != "i-1" {
		t.Fatalf("%v", fr[0].Values)
	}
	fr, _ = run(t, `{"kind":"listMetrics"}`, time.Time{}, time.Time{}, 1)
	if len(fr[0].Values[0]) != 1 || !fr[0].Meta.Truncated {
		t.Fatal("cap")
	}
	if err := (&Connector{}).Test(context.Background(), inst()); err != nil {
		t.Fatal(err)
	}
}

func TestErrorMapping(t *testing.T) {
	cases := []struct {
		status int
		body   string
		code   string
		http   int
	}{
		{403, `<ErrorResponse><Error><Type>Sender</Type><Code>SignatureDoesNotMatch</Code><Message>bad sig</Message></Error></ErrorResponse>`, "upstream_unauthorized", 502},
		{403, `<ErrorResponse><Error><Code>InvalidClientTokenId</Code><Message>x</Message></Error></ErrorResponse>`, "upstream_unauthorized", 502},
		{400, `<ErrorResponse><Error><Code>Throttling</Code><Message>Rate exceeded</Message></Error></ErrorResponse>`, "upstream_rate_limited", 429},
		{400, `<ErrorResponse><Error><Code>InvalidParameterValue</Code><Message>bad stat</Message></Error></ErrorResponse>`, "validation_failed", 422},
		{400, `{"__type":"com.amazonaws.logs#ThrottlingException","message":"slow down"}`, "upstream_rate_limited", 429},
		{400, `{"__type":"ResourceNotFoundException","message":"group missing"}`, "upstream_not_found", 404},
		{400, `{"__type":"AccessDeniedException","message":"nope"}`, "upstream_unauthorized", 502},
		{503, `<html>oops</html>`, "upstream_error", 502},
	}
	for _, c := range cases {
		err := mapAWSError(c.status, []byte(c.body))
		var ae *apierr.Error
		if !errors.As(err, &ae) || ae.Code != c.code || ae.Status != c.http {
			t.Errorf("%s: got %v", c.body, err)
		}
	}
}

func TestUpstreamErrorEndToEndNoSecretLeak(t *testing.T) {
	newFake(t, func(w http.ResponseWriter, r *http.Request, form url.Values, _ []byte) {
		w.WriteHeader(403)
		w.Write([]byte(`<ErrorResponse><Error><Code>AccessDenied</Code><Message>denied</Message></Error></ErrorResponse>`))
	})
	err := (&Connector{}).Test(context.Background(), inst())
	var ae *apierr.Error
	if !errors.As(err, &ae) || ae.Code != "upstream_unauthorized" {
		t.Fatal(err)
	}
	if strings.Contains(err.Error(), secretKey) || strings.Contains(ae.Hint, secretKey) {
		t.Fatal("secret leaked")
	}
}

func TestRedirectNotFollowed(t *testing.T) {
	var hit int32
	evil := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { atomic.AddInt32(&hit, 1) }))
	defer evil.Close()
	newFake(t, func(w http.ResponseWriter, r *http.Request, form url.Values, _ []byte) {
		http.Redirect(w, r, evil.URL, http.StatusTemporaryRedirect)
	})
	if err := (&Connector{}).Test(context.Background(), inst()); err == nil || hit != 0 {
		t.Fatalf("redirect followed: hit=%d err=%v", hit, err)
	}
}

// ---- Logs Insights polling state machine ----

func logsHandler(t *testing.T, statuses []string, final string) func(w http.ResponseWriter, r *http.Request, form url.Values, body []byte) {
	var polls int32
	return func(w http.ResponseWriter, r *http.Request, _ url.Values, body []byte) {
		switch strings.TrimPrefix(r.Header.Get("X-Amz-Target"), logsTarget) {
		case "StartQuery":
			var in map[string]any
			json.Unmarshal(body, &in)
			if in["limit"].(float64) != 1000 || in["startTime"].(float64) != float64(t0.Unix()) || in["queryString"] == "" {
				t.Errorf("bad StartQuery %v", in)
			}
			w.Write([]byte(`{"queryId":"q-123"}`))
		case "GetQueryResults":
			i := int(atomic.AddInt32(&polls, 1)) - 1
			if i < len(statuses) {
				w.Write([]byte(`{"status":"` + statuses[i] + `","results":[]}`))
				return
			}
			w.Write([]byte(final))
		case "StopQuery":
			w.Write([]byte(`{"success":true}`))
		}
	}
}

const logsDone = `{"status":"Complete","statistics":{"recordsMatched":5},"results":[
[{"field":"@timestamp","value":"2024-05-01 12:00:01.123"},{"field":"status","value":"200"},{"field":"@message","value":"GET /"},{"field":"@ptr","value":"abc"}],
[{"field":"@timestamp","value":"2024-05-01 12:00:02.000"},{"field":"status","value":"500"},{"field":"@message","value":"boom"},{"field":"@ptr","value":"abd"}]]}`

const logsQ = `{"kind":"logs","logGroups":["/aws/lambda/api"],"queryString":"fields @timestamp, status, @message"}`

func TestLogsRunningThenComplete(t *testing.T) {
	f := newFake(t, nil)
	f.handler = logsHandler(t, []string{"Scheduled", "Running", "Running"}, logsDone)
	fr, err := run(t, logsQ, t0, t0.Add(time.Hour), 0)
	if err != nil {
		t.Fatal(err)
	}
	g := fr[0]
	if len(g.Fields) != 3 || g.Fields[0].Type != connector.TypeTime || g.Fields[1].Type != connector.TypeNumber || g.Fields[2].Type != connector.TypeString {
		t.Fatalf("fields %+v", g.Fields)
	}
	if g.Values[0][0] != "2024-05-01T12:00:01.123Z" || g.Values[1][1] != 500.0 {
		t.Fatalf("values %v", g.Values)
	}
	if len(g.Meta.Warnings) != 1 {
		t.Fatalf("warn %v", g.Meta.Warnings)
	}
	for _, r := range f.requests {
		if strings.HasSuffix(r, "StopQuery") {
			t.Fatal("StopQuery after completion")
		}
	}
	if len(f.requests) != 5 { // start + 4 polls
		t.Fatalf("%v", f.requests)
	}
}

func TestLogsTerminalFailures(t *testing.T) {
	for _, st := range []string{"Failed", "Cancelled", "Timeout"} {
		f := newFake(t, nil)
		f.handler = logsHandler(t, []string{"Running"}, `{"status":"`+st+`"}`)
		_, err := run(t, logsQ, t0, t0.Add(time.Hour), 0)
		var ae *apierr.Error
		if !errors.As(err, &ae) || ae.Code != "upstream_query_"+strings.ToLower(st) {
			t.Errorf("%s: %v", st, err)
		}
		f.srv.Close()
	}
}

func TestLogsOwnTimeoutStopsQuery(t *testing.T) {
	f := newFake(t, nil)
	f.handler = logsHandler(t, nil, "")
	var polls int32
	inner := f.handler
	f.handler = func(w http.ResponseWriter, r *http.Request, form url.Values, body []byte) {
		if strings.HasSuffix(r.Header.Get("X-Amz-Target"), "GetQueryResults") {
			atomic.AddInt32(&polls, 1)
			w.Write([]byte(`{"status":"Running"}`))
			return
		}
		inner(w, r, form, body)
	}
	in := inst()
	in.Config = json.RawMessage(`{"region":"eu-west-1","timeoutSeconds":1}`)
	start := time.Now()
	_, err := (&Connector{}).Query(context.Background(), in, connector.Request{Query: json.RawMessage(logsQ), From: t0, To: t0.Add(time.Hour)})
	var ae *apierr.Error
	if !errors.As(err, &ae) || ae.Code != "upstream_timeout" || ae.Status != 504 {
		t.Fatalf("%v", err)
	}
	if time.Since(start) > 3*time.Second {
		t.Fatal("too slow")
	}
	// StopQuery goes out after the own timeout; a poll still in flight under load may land after it
	var last string
	for i := 0; i < 100; i++ {
		f.mu.Lock()
		last = f.requests[len(f.requests)-1]
		stopped := false
		for _, r := range f.requests {
			if r == logsTarget+"StopQuery" {
				stopped = true
			}
		}
		f.mu.Unlock()
		if stopped {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("expected StopQuery: %v", last)
}

func TestLogsCallerCancellation(t *testing.T) {
	f := newFake(t, nil)
	f.handler = func(w http.ResponseWriter, r *http.Request, _ url.Values, body []byte) {
		switch strings.TrimPrefix(r.Header.Get("X-Amz-Target"), logsTarget) {
		case "StartQuery":
			w.Write([]byte(`{"queryId":"q"}`))
		case "GetQueryResults":
			w.Write([]byte(`{"status":"Running"}`))
		default:
			w.Write([]byte(`{}`))
		}
	}
	ctx, cancel := context.WithCancel(context.Background())
	go func() { time.Sleep(30 * time.Millisecond); cancel() }()
	_, err := (&Connector{}).Query(ctx, inst(), connector.Request{Query: json.RawMessage(logsQ), From: t0, To: t0.Add(time.Hour)})
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("want context.Canceled, got %v", err)
	}
	// StopQuery goes out after the cancel; wait for it (up to 5 s) instead of a fixed 50 ms that a loaded machine misses (X25.flake-14).
	var all []string
	for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline); time.Sleep(10 * time.Millisecond) {
		f.mu.Lock()
		all = append([]string(nil), f.requests...)
		f.mu.Unlock()
		for _, r := range all { // a poll already in flight may land after StopQuery; the request only ever goes out on cancel (X25.flake-19)
			if r == logsTarget+"StopQuery" {
				return
			}
		}
	}
	t.Fatalf("StopQuery not sent on cancel: %v", all)
}

func TestLogsRowCapAndValidation(t *testing.T) {
	f := newFake(t, nil)
	f.handler = func(w http.ResponseWriter, r *http.Request, _ url.Values, body []byte) {
		if strings.HasSuffix(r.Header.Get("X-Amz-Target"), "StartQuery") {
			var in map[string]any
			json.Unmarshal(body, &in)
			if l := in["limit"].(float64); l != 10000 && l != 1 {
				t.Errorf("limit not capped: %v", in["limit"])
			}
			w.Write([]byte(`{"queryId":"q"}`))
			return
		}
		w.Write([]byte(logsDone))
	}
	fr, err := run(t, logsQ, t0, t0.Add(time.Hour), 99999999)
	if err != nil {
		t.Fatal(err)
	}
	if len(fr[0].Meta.Warnings) < 1 || !strings.Contains(strings.Join(fr[0].Meta.Warnings, ";"), "capped") {
		t.Fatalf("%v", fr[0].Meta.Warnings)
	}
	fr, _ = run(t, logsQ, t0, t0.Add(time.Hour), 1)
	if len(fr[0].Values[0]) != 1 || !fr[0].Meta.Truncated {
		t.Fatal("row trim")
	}
	for _, q := range []string{`{"kind":"logs","logGroups":[],"queryString":"x"}`, `{"kind":"logs","logGroups":["a"],"queryString":""}`} {
		if _, err := run(t, q, t0, t0.Add(time.Hour), 0); err == nil {
			t.Error(q)
		}
	}
	if _, err := run(t, logsQ, time.Time{}, time.Time{}, 0); err == nil {
		t.Error("range")
	}
}

func TestRegistered(t *testing.T) {
	c, ok := connector.Default.Get("cloudwatch")
	if !ok {
		t.Fatal("not registered")
	}
	for _, s := range []json.RawMessage{c.ConfigSchema(), c.SecretsSchema(), c.QuerySchema()} {
		if !json.Valid(s) {
			t.Fatal("invalid schema json")
		}
	}
}
