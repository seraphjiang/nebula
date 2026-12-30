package datasource

import (
	"context"
	"time"

	"nebula.dev/nebula/core/server/httpapi"
	"nebula.dev/nebula/core/server/query"
)

// execAdapter lets the query router run native queries through the datasource service, so a language query gets
// exactly the checks of POST /v1/datasources/{id}/query: query scope, token allowlist, schema, row cap, timeout,
// cost guard, redaction and audit.
type execAdapter struct{ s *Service }

func (a execAdapter) Datasource(ctx context.Context, id string) (query.DatasourceInfo, error) {
	d, err := a.s.Get(ctx, id)
	if err != nil {
		if id != "" && !a.s.allowed(ctx, id) { // hidden by the allowlist: a plain 404 for the caller, a denied row for the administrator (R146-01)
			a.s.auditHidden(ctx, id)
		}
		return query.DatasourceInfo{}, err
	}
	return query.DatasourceInfo{ID: d.ID, Type: d.Type, Languages: d.QueryLanguages}, nil
}

func (a execAdapter) DefaultFor(ctx context.Context, language string) (string, error) {
	for _, d := range a.s.cfg.Registry.Descriptors() {
		has := false
		for _, l := range d.QueryLanguages {
			has = has || l == language
		}
		if !has {
			continue
		}
		if c, ok := a.s.cfg.Registry.Get(d.ID); !ok || !a.s.gated(ctx, c) {
			continue
		}
		id, err := a.s.DefaultFor(ctx, d.ID)
		if err != nil {
			return "", err
		}
		if id != "" {
			return id, nil
		}
	}
	return "", nil
}

func (a execAdapter) Run(ctx context.Context, id string, n query.Native) (*query.NativeResult, error) {
	qr := QueryRequest{Query: n.Query, MaxRows: n.MaxRows}
	if !n.From.IsZero() || !n.To.IsZero() {
		qr.TimeRange = &struct {
			From string `json:"from"`
			To   string `json:"to"`
		}{n.From.UTC().Format(time.RFC3339Nano), n.To.UTC().Format(time.RFC3339Nano)}
	}
	res, err := a.s.Query(ctx, id, qr)
	if err != nil {
		return nil, err
	}
	return &query.NativeResult{Frames: res.Frames, Warnings: res.Warnings}, nil
}

// Router returns the language router bound to this service.
func (s *Service) Router() *query.Router {
	s.routerOnce.Do(func() {
		s.router = query.NewRouter(execAdapter{s})
		if s.cfg.Languages != nil {
			s.router.Langs = s.cfg.Languages
		}
	})
	return s.router
}

// RunQuery is the server path of POST /v1/query for in process callers (scheduled reports, X35.6a): the query engine (or the legacy router) as
// the principal in ctx, with every check of that path. There is no other way to reach a connector from outside this package.
func (s *Service) RunQuery(ctx context.Context, req query.Request) (*query.Result, error) {
	req, err := s.bindVars(ctx, req)
	if err != nil {
		return nil, err
	}
	if f := s.runQuery.Load(); f != nil {
		return (*f)(ctx, req)
	}
	return s.Router().Run(ctx, req)
}

// queryModule holds the handlers of the language layer: runQuery, analyzeQuery, listQueryLanguages.
func (s *Service) queryHandlers() map[string]httpapi.Handler {
	return map[string]httpapi.Handler{
		"runQuery": func(ctx context.Context, r *httpapi.Request) (any, error) {
			req, err := decode[query.Request](r.Body)
			if err != nil {
				return nil, err
			}
			return s.RunQuery(ctx, req)
		},
		"analyzeQuery": func(ctx context.Context, r *httpapi.Request) (any, error) {
			req, err := decode[query.AnalyzeRequest](r.Body)
			if err != nil {
				return nil, err
			}
			return s.Router().Analyze(req)
		},
		"explainQuery": func(ctx context.Context, r *httpapi.Request) (any, error) {
			req, err := decode[query.ExplainRequest](r.Body)
			if err != nil {
				return nil, err
			}
			return s.Router().Explain(ctx, req)
		},
		"listQueryLanguages": func(ctx context.Context, r *httpapi.Request) (any, error) {
			return map[string]any{"items": s.Router().Languages()}, nil
		},
	}
}

// bindVars puts the variable values of a request into its text before any runner sees it (M8.10): the router's binding, with the
// router's datasource checks, so the query engine path and the legacy path get the same bound text and parameters.
func (s *Service) bindVars(ctx context.Context, req query.Request) (query.Request, error) {
	if len(req.Vars) == 0 {
		return req, nil
	}
	return s.Router().BindRequest(ctx, req)
}
