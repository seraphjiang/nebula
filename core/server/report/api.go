package report

import (
	"context"
	"encoding/json"
	"net/http"
	"strconv"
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
			name := "report-" + strings.TrimPrefix(a.ID, "ra_") + ext
			// the file is written as it is: the type is fixed by the format, it is never rendered by the browser, never cached, never sniffed
			return httpapi.Streamed(func(w http.ResponseWriter) {
				h := w.Header()
				h.Set("Content-Type", ContentType(a.Format))
				h.Set("Content-Disposition", `attachment; filename="`+name+`"`)
				h.Set("X-Content-Type-Options", "nosniff")
				h.Set("Cache-Control", "no-store")
				h.Set("Content-Security-Policy", "default-src 'none'; sandbox")
				h.Set("Content-Length", strconv.Itoa(len(data)))
				w.WriteHeader(http.StatusOK)
				_, _ = w.Write(data)
			}), nil
		},
		"getReportRun": func(ctx context.Context, r *httpapi.Request) (any, error) { return s.Run(ctx, r.Path["runId"]) },
		"listReportDeliveries": func(ctx context.Context, r *httpapi.Request) (any, error) {
			items, err := s.Deliveries(ctx, r.Path["runId"])
			if err != nil {
				return nil, err
			}
			return map[string]any{"items": items}, nil
		},
		"listReportRecipientApprovals": func(ctx context.Context, r *httpapi.Request) (any, error) {
			items, err := s.Approvals(ctx, r.Path["id"])
			if err != nil {
				return nil, err
			}
			return map[string]any{"items": items}, nil
		},
		"approveReportRecipient": func(ctx context.Context, r *httpapi.Request) (any, error) {
			var b struct {
				Address string `json:"address"`
				Days    int    `json:"days"`
			}
			if err := strictJSON(r.Body, &b); err != nil {
				return nil, err
			}
			return s.ApproveRecipient(ctx, r.Path["id"], b.Address, b.Days)
		},
		"revokeReportRecipientApproval": func(ctx context.Context, r *httpapi.Request) (any, error) {
			return nil, s.RevokeApproval(ctx, r.Path["id"], r.Path["approvalId"])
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
