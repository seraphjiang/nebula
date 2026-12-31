package queryengine_test

import "nebula.dev/nebula/core/server/query/builtin"

// The tests run the router over query.Default, which holds no grammar until the process registers them (G2.1; cmd/nebula does it at start).
func init() { builtin.RegisterDefault() }
