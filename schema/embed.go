// Package schema embeds the extension manifest JSON Schema.
package schema

import _ "embed"

//go:embed extension.manifest.schema.json
var Manifest []byte
