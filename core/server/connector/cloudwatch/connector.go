// Package cloudwatch implements the connector for AWS CloudWatch: Metrics (GetMetricData, ListMetrics,
// Query protocol over HTTPS) and Logs Insights (StartQuery/GetQueryResults, JSON 1.1). Requests are
// signed with a stdlib SigV4 implementation (sigv4.go). Read-only.
package cloudwatch

import (
	"bytes"
	"context"
	"encoding/json"

	"nebula.dev/nebula/core/server/connector"
)

func init() { connector.Register(&Connector{}) }

type Connector struct{}

func (*Connector) Type() string  { return "cloudwatch" }
func (*Connector) Title() string { return "AWS CloudWatch" }

// Capabilities describes the type to GET /v1/datasource-types. It accepts native queries only (no shared language).
func (*Connector) Capabilities() []string   { return []string{"logs", "metrics"} }
func (*Connector) QueryLanguages() []string { return nil }

func (*Connector) ConfigSchema() json.RawMessage {
	return json.RawMessage(`{
 "$schema":"https://json-schema.org/draft/2020-12/schema","type":"object","additionalProperties":false,
 "required":["region"],
 "properties":{
  "region":{"type":"string","pattern":"^[a-z]{2}(-[a-z0-9]+)+-[0-9]{1,2}$","description":"AWS region, e.g. us-east-1"},
  "timeoutSeconds":{"type":"integer","minimum":1,"maximum":300,"default":60,"description":"Overall timeout for one query including Logs Insights polling"}
 }}`)
}

func (*Connector) SecretsSchema() json.RawMessage {
	return json.RawMessage(`{
 "$schema":"https://json-schema.org/draft/2020-12/schema","type":"object","additionalProperties":false,
 "required":["accessKeyId","secretAccessKey"],
 "properties":{
  "accessKeyId":{"type":"string","minLength":1},
  "secretAccessKey":{"type":"string","minLength":1},
  "sessionToken":{"type":"string","description":"Optional, for temporary credentials"}
 }}`)
}

func (*Connector) QuerySchema() json.RawMessage {
	return json.RawMessage(`{
 "$schema":"https://json-schema.org/draft/2020-12/schema","type":"object","required":["kind"],
 "oneOf":[
  {"properties":{"kind":{"const":"metrics"},"queries":{"type":"array","minItems":1,"maxItems":500,"items":{
     "type":"object","required":["id"],"additionalProperties":false,"properties":{
      "id":{"type":"string","pattern":"^[a-z][a-zA-Z0-9_]*$"},
      "namespace":{"type":"string"},"metricName":{"type":"string"},
      "dimensions":{"type":"object","additionalProperties":{"type":"string"},"maxProperties":30},
      "stat":{"type":"string","description":"Average, Sum, Maximum, p99, ..."},
      "periodSeconds":{"type":"integer","minimum":1,"description":"Default derived from the time range"},
      "unit":{"type":"string"},"label":{"type":"string"},
      "expression":{"type":"string","description":"Metric math; excludes namespace/metricName"}}}}},
   "required":["queries"]},
  {"properties":{"kind":{"const":"listMetrics"},"namespace":{"type":"string"},"metricName":{"type":"string"}}},
  {"properties":{"kind":{"const":"logs"},"logGroups":{"type":"array","minItems":1,"maxItems":50,"items":{"type":"string"}},
   "queryString":{"type":"string","description":"Logs Insights query"}},"required":["logGroups","queryString"]}
 ]}`)
}

type queryDoc struct {
	Kind        string        `json:"kind"`
	Queries     []metricQuery `json:"queries"`
	Namespace   string        `json:"namespace"`
	MetricName  string        `json:"metricName"`
	LogGroups   []string      `json:"logGroups"`
	QueryString string        `json:"queryString"`
}

// MeteredBackend: every call is billed or throttled by the vendor, so the health probe skips this type unless opted in.
func (*Connector) MeteredBackend() bool { return true }

// Test lists metrics, which proves signing, region and cloudwatch:ListMetrics permission.
func (*Connector) Test(ctx context.Context, in connector.Instance) error {
	s, err := newSession(in.Config, in.Secrets)
	if err != nil {
		return err
	}
	parent := ctx
	ctx, cancel := contextWithTimeout(ctx, s)
	defer cancel()
	_, err = s.listMetrics(ctx, "", "", 1)
	return timeoutErr(parent, err, "connectivity test")
}

func (*Connector) Query(ctx context.Context, in connector.Instance, req connector.Request) ([]connector.Frame, error) {
	s, err := newSession(in.Config, in.Secrets)
	if err != nil {
		return nil, err
	}
	var q queryDoc
	dec := json.NewDecoder(bytes.NewReader(req.Query))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&q); err != nil {
		return nil, vErr("invalid query: "+err.Error(), "See the connector query schema.")
	}
	parent := ctx
	var warns []string
	var frames []connector.Frame
	switch q.Kind {
	case "metrics":
		ctx, cancel := contextWithTimeout(ctx, s)
		defer cancel()
		frames, err = s.getMetricData(ctx, q.Queries, req.From, req.To, capRows(req.MaxRows, defaultMetricRows, hardMetricRows, &warns))
	case "listMetrics":
		ctx, cancel := contextWithTimeout(ctx, s)
		defer cancel()
		frames, err = s.listMetrics(ctx, q.Namespace, q.MetricName, capRows(req.MaxRows, defaultMetricRows, listMetricsMaxRows, &warns))
	case "logs":
		frames, err = s.logsInsights(ctx, q.LogGroups, q.QueryString, req.From, req.To, capRows(req.MaxRows, defaultLogRows, hardLogRows, &warns))
	default:
		return nil, vErr(`query.kind must be "metrics", "listMetrics" or "logs"`, "")
	}
	if err != nil {
		return nil, timeoutErr(parent, err, "query")
	}
	for i := range frames {
		frames[i].Meta.Warnings = append(frames[i].Meta.Warnings, warns...)
	}
	return frames, nil
}

func contextWithTimeout(ctx context.Context, s *session) (context.Context, context.CancelFunc) {
	return context.WithTimeout(ctx, s.timeout)
}
