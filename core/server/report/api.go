package report

import (
	"context"
	"encoding/json"
	"strings"

	"nebula.dev/nebula/core/server/apierr"
	"nebula.dev/nebula/core/server/httpapi"
)

// Module serves the report operations of api/openapi.yaml (REPORTING 7). None is open to a service credential (x-nebula-service is absent), and
// the download is not an MCP tool: an agent never receives artifact bytes.
func (s *Service) Module() httpapi.Module {
	return httpapi.Module{Name: "reports", Handlers: map[string]httpapi.Handler{
		"listReports": func(ctx context.Context, r *httpapi.Request) (any, error) {
			items, err := s.List(ctx)
			if err != nil {
				return nil, err
			}
			return map[string]any{"items": items}, nil
		},
		"createReport": func(ctx context.Context, r *httpapi.Request) (any, error) {
			var sp Spec
			if err := strictJSON(r.Body, &sp); err != nil {
				return nil, err
			}
			return s.Create(ctx, sp)
		},
		"getReport": func(ctx context.Context, r *httpapi.Request) (any, error) { return s.Get(ctx, r.Path["id"]) },
		"updateReport": func(ctx context.Context, r *httpapi.Request) (any, error) {
			var b struct {
				Version int64 `json:"version"`
				Report  Spec  `json:"report"`
			}
			if err := strictJSON(r.Body, &b); err != nil {
				return nil, err
			}
			return s.Update(ctx, r.Path["id"], b.Version, b.Report)
		},
		"deleteReport": func(ctx context.Context, r *httpapi.Request) (any, error) {
			return nil, s.Delete(ctx, r.Path["id"])
		},
		"listReportRuns": func(ctx context.Context, r *httpapi.Request) (any, error) {
			items, err := s.Runs(ctx, r.Path["id"])
			if err != nil {
				return nil, err
			}
			return map[string]any{"items": items}, nil
		},
		"getReportArtifact": func(ctx context.Context, r *httpapi.Request) (any, error) {
			a, data, err := s.Download(ctx, r.Path["runId"])
			if err != nil {
				return nil, err
			}
			ext := ".csv"
			if a.Format == FormatJSON {
				ext = ".json"
			}
			return map[string]any{"artifact": a, "contentType": ContentType(a.Format), "filename": strings.TrimPrefix(a.ID, "ra_") + ext, "text": string(data)}, nil
		},
	}}
}

func strictJSON(b []byte, v any) error {
	dec := json.NewDecoder(strings.NewReader(string(b)))
	dec.DisallowUnknownFields()
	if err := dec.Decode(v); err != nil {
		return apierr.Validation("the request body does not match the schema", "")
	}
	return nil
}
