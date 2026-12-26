package cloudwatch

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strconv"
	"time"

	"nebula.dev/nebula/core/server/apierr"
	"nebula.dev/nebula/core/server/connector"
)

const (
	logsTarget      = "Logs_20140328."
	logsContentType = "application/x-amz-json-1.1"
	defaultLogRows  = 1000
	hardLogRows     = 10000
	maxLogGroups    = 50
)

// pollInitial and pollMax bound the GetQueryResults polling backoff (vars so tests run fast).
var (
	pollInitial = 500 * time.Millisecond
	pollMax     = 5 * time.Second
)

type logsResult struct {
	Status  string `json:"status"`
	Results [][]struct {
		Field string `json:"field"`
		Value string `json:"value"`
	} `json:"results"`
	Statistics struct {
		RecordsMatched float64 `json:"recordsMatched"`
	} `json:"statistics"`
}

func (s *session) logsCall(ctx context.Context, op string, in any, out any) error {
	b, _ := json.Marshal(in)
	data, err := s.post(ctx, "logs", logsContentType, logsTarget+op, b)
	if err != nil {
		return err
	}
	if out != nil {
		if err := json.Unmarshal(data, out); err != nil {
			return apierr.New(http.StatusBadGateway, "upstream_error", "malformed "+op+" response", "")
		}
	}
	return nil
}

func (s *session) logsInsights(ctx context.Context, groups []string, qs string, from, to time.Time, maxRows int) ([]connector.Frame, error) {
	if len(groups) == 0 || len(groups) > maxLogGroups {
		return nil, vErr("logGroups must contain 1 to 50 names", "")
	}
	if qs == "" {
		return nil, vErr("queryString is required", "")
	}
	if from.IsZero() || to.IsZero() || !to.After(from) {
		return nil, vErr("a time range (from < to) is required for logs queries", "")
	}
	parent := ctx
	ctx, cancel := context.WithTimeout(ctx, s.timeout)
	defer cancel()

	var started struct {
		QueryID string `json:"queryId"`
	}
	err := s.logsCall(ctx, "StartQuery", map[string]any{
		"logGroupNames": groups, "queryString": qs, "startTime": from.Unix(), "endTime": to.Unix(), "limit": maxRows,
	}, &started)
	if err != nil {
		return nil, timeoutErr(parent, err, "StartQuery")
	}
	if started.QueryID == "" {
		return nil, apierr.New(http.StatusBadGateway, "upstream_error", "StartQuery returned no queryId", "")
	}
	// Abandon the server-side query if we leave without a final status.
	done := false
	defer func() {
		if done {
			return
		}
		sctx, c := context.WithTimeout(context.WithoutCancel(parent), 5*time.Second)
		defer c()
		_ = s.logsCall(sctx, "StopQuery", map[string]string{"queryId": started.QueryID}, nil)
	}()

	delay := pollInitial
	for {
		var res logsResult
		if err := s.logsCall(ctx, "GetQueryResults", map[string]string{"queryId": started.QueryID}, &res); err != nil {
			return nil, timeoutErr(parent, err, "query")
		}
		switch res.Status {
		case "Complete":
			done = true
			return logsFrame(res, qs, maxRows), nil
		case "Failed", "Cancelled", "Timeout":
			done = true
			return nil, apierr.New(http.StatusBadGateway, "upstream_query_"+lower(res.Status),
				"CloudWatch Logs Insights query ended with status "+res.Status, "Check the query syntax, log group access and time range.")
		case "Scheduled", "Running", "":
		default:
			done = true
			return nil, apierr.New(http.StatusBadGateway, "upstream_error", "unexpected query status "+res.Status, "")
		}
		if err := sleepCtx(ctx, delay); err != nil {
			return nil, timeoutErr(parent, err, "Logs Insights query")
		}
		if delay *= 2; delay > pollMax {
			delay = pollMax
		}
	}
}

func lower(s string) string {
	b := []byte(s)
	for i, c := range b {
		if c >= 'A' && c <= 'Z' {
			b[i] = c + 32
		}
	}
	return string(b)
}

func logsFrame(res logsResult, qs string, maxRows int) []connector.Frame {
	var cols []string
	idx := map[string]int{}
	rows := res.Results
	truncated := false
	if len(rows) > maxRows {
		rows, truncated = rows[:maxRows], true
	} else if len(rows) == maxRows {
		truncated = true // Insights stops at the limit; there may be more
	}
	for _, r := range rows {
		for _, f := range r {
			if f.Field == "@ptr" {
				continue
			}
			if _, ok := idx[f.Field]; !ok {
				idx[f.Field] = len(cols)
				cols = append(cols, f.Field)
			}
		}
	}
	raw := make([][]*string, len(cols))
	for i := range raw {
		raw[i] = make([]*string, len(rows))
	}
	for ri, r := range rows {
		for _, f := range r {
			if f.Field == "@ptr" {
				continue
			}
			v := f.Value
			raw[idx[f.Field]][ri] = &v
		}
	}
	fr := connector.Frame{Name: "logs", Meta: connector.Meta{ExecutedQuery: qs, Truncated: truncated, RowLimit: maxRows}}
	for ci, name := range cols {
		typ := inferType(name, raw[ci])
		col := make([]any, len(rows))
		for ri, p := range raw[ci] {
			if p == nil {
				continue
			}
			switch typ {
			case connector.TypeNumber:
				col[ri], _ = strconv.ParseFloat(*p, 64)
			case connector.TypeTime:
				col[ri] = normTime(*p)
			default:
				col[ri] = *p
			}
		}
		fr.Fields = append(fr.Fields, connector.Field{Name: name, Type: typ})
		fr.Values = append(fr.Values, col)
	}
	if fr.Fields == nil {
		fr.Fields, fr.Values = []connector.Field{}, [][]any{}
	}
	if res.Statistics.RecordsMatched > float64(len(rows)) {
		fr.Meta.Warnings = append(fr.Meta.Warnings, fmt.Sprintf("%.0f records matched, %d returned", res.Statistics.RecordsMatched, len(rows)))
	}
	return []connector.Frame{fr}
}

func normTime(s string) any {
	for _, l := range []string{"2006-01-02 15:04:05.000", time.RFC3339Nano} {
		if t, err := time.ParseInLocation(l, s, time.UTC); err == nil {
			return t.UTC().Format(time.RFC3339Nano)
		}
	}
	return s
}

func inferType(name string, col []*string) connector.FieldType {
	if name == "@timestamp" {
		return connector.TypeTime
	}
	seen := false
	for _, p := range col {
		if p == nil {
			continue
		}
		if _, err := strconv.ParseFloat(*p, 64); err != nil {
			return connector.TypeString
		}
		seen = true
	}
	if seen {
		return connector.TypeNumber
	}
	return connector.TypeString
}
