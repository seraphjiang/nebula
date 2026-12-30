package datasource

import (
	"context"
	"encoding/json"

	"nebula.dev/nebula/core/server/apierr"
	"nebula.dev/nebula/core/server/httpapi"
)

func decode[T any](body json.RawMessage) (T, error) {
	var v T
	if len(body) == 0 {
		return v, nil
	}
	if err := json.Unmarshal(body, &v); err != nil {
		return v, apierr.Validation("the request body does not match the schema", err.Error())
	}
	return v, nil
}

// Module returns the httpapi module with the datasource operations.
// MCP exposure (tools, readOnly and approval annotations) comes from api/openapi.yaml, like every other operation.
func (s *Service) Module() httpapi.Module {
	h := map[string]httpapi.Handler{
		"listDatasources": func(ctx context.Context, r *httpapi.Request) (any, error) {
			n := 0
			if v := r.Query.Get("limit"); v != "" {
				_ = json.Unmarshal([]byte(v), &n)
			}
			return s.List(ctx, r.Query.Get("type"), r.Query.Get("cursor"), n)
		},
		"getDatasourceSchema": func(ctx context.Context, r *httpapi.Request) (any, error) {
			n := 0
			if v := r.Query.Get("limit"); v != "" {
				if err := json.Unmarshal([]byte(v), &n); err != nil {
					return nil, badSchemaArg("limit", "limit must be a whole number")
				}
			}
			return s.Schema(ctx, SchemaRequest{ID: r.Path["id"], Kind: r.Query.Get("kind"), Source: r.Query.Get("source"), Database: r.Query.Get("database"),
				Label: r.Query.Get("label"), Prefix: r.Query.Get("prefix"), Cursor: r.Query.Get("cursor"), Limit: n})
		},
		"createDatasource": func(ctx context.Context, r *httpapi.Request) (any, error) {
			req, err := decode[CreateRequest](r.Body)
			if err != nil {
				return nil, err
			}
			return s.Create(ctx, req, r.DryRun)
		},
		"getDatasource":    func(ctx context.Context, r *httpapi.Request) (any, error) { return s.Get(ctx, r.Path["id"]) },
		"deleteDatasource": func(ctx context.Context, r *httpapi.Request) (any, error) { return nil, s.Delete(ctx, r.Path["id"]) },
		"testDatasource":   func(ctx context.Context, r *httpapi.Request) (any, error) { return s.Test(ctx, r.Path["id"]) },
		"updateDatasource": func(ctx context.Context, r *httpapi.Request) (any, error) {
			req, err := decode[UpdateRequest](r.Body)
			if err != nil {
				return nil, err
			}
			return s.Update(ctx, r.Path["id"], req, r.DryRun)
		},
		"getDatasourceHealth":     func(ctx context.Context, r *httpapi.Request) (any, error) { return s.Health(ctx) },
		"refreshDatasourceHealth": func(ctx context.Context, r *httpapi.Request) (any, error) { return s.RefreshHealth(ctx, r.DryRun) },
		"listDatasourceTypes": func(ctx context.Context, r *httpapi.Request) (any, error) {
			items, err := s.Types(ctx)
			if err != nil {
				return nil, err
			}
			return map[string]any{"items": items}, nil
		},
		"getDatasourceType": func(ctx context.Context, r *httpapi.Request) (any, error) {
			return s.TypeInfo(ctx, r.Path["type"])
		},
		"queryDatasource": func(ctx context.Context, r *httpapi.Request) (any, error) {
			req, err := decode[QueryRequest](r.Body)
			if err != nil {
				return nil, err
			}
			return s.Query(ctx, r.Path["id"], req)
		},
	}
	for id, f := range s.queryHandlers() {
		h[id] = f
	}
	return httpapi.Module{Name: "datasource", Handlers: h}
}
