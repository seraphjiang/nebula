package datasource

import (
	"context"
	"time"

	"nebula.dev/nebula/core/server/connector"
)

// HostQuerier adapts the service to the wasm host's DatasourceQuerier. A query made on behalf of an extension
// goes through Service.Query with the caller's principal, so the 'query' scope, the token's datasource
// allowlist, the tenant boundary, row cap, timeout, cost guard and audit all apply exactly as for a direct call.
// The extension's own manifest allowlist (datasource:<id>) is checked by the host before this is reached.
type HostQuerier struct{ S *Service }

func (h HostQuerier) Query(ctx context.Context, id string, req connector.Request) ([]connector.Frame, error) {
	qr := QueryRequest{Query: req.Query, MaxRows: req.MaxRows}
	if !req.From.IsZero() || !req.To.IsZero() {
		qr.TimeRange = &struct {
			From string `json:"from"`
			To   string `json:"to"`
		}{req.From.UTC().Format(time.RFC3339), req.To.UTC().Format(time.RFC3339)}
	}
	res, err := h.S.Query(ctx, id, qr)
	if err != nil {
		return nil, err
	}
	return res.Frames, nil
}
