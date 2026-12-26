package httpapi

import (
	"context"

	"nebula.dev/nebula/core/server/apierr"
)

// stubDatasources stands in for the datasource module (which imports this package, so tests here cannot use it).
// Every handler answers 501 so these tests do not depend on the real service.
func stubDatasources(except ...string) Module {
	h := map[string]Handler{}
	for _, id := range []string{"listDatasources", "createDatasource", "getDatasource", "deleteDatasource", "testDatasource", "getDatasourceType", "queryDatasource"} {
		skip := false
		for _, e := range except {
			skip = skip || e == id
		}
		if !skip {
			h[id] = func(ctx context.Context, r *Request) (any, error) { return nil, apierr.NotImplemented("stub", "test") }
		}
	}
	return Module{Name: "datasource-stub", Handlers: h}
}
