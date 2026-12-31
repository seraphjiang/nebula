package main

import "nebula.dev/nebula/core/server/query/builtin"

// The built in query languages (PPL, PromQL, SQL) are registered into query.Default here, once, at process start (G2.1). The router, the
// query engine and the datasource service import no grammar; a hygiene test pins that cmd/nebula is the only non test importer of the
// builtin package. Extension languages are added on top of this registry by RegisterManifestTypes.
func init() { builtin.RegisterDefault() }
