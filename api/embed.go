// Package api embeds the public OpenAPI contract so the server is generated from the same file the docs ship.
package api

import _ "embed"

//go:embed openapi.yaml
var Spec []byte
