// Package schema embeds the extension manifest and workflow definition JSON Schemas.
package schema

import _ "embed"

//go:embed extension.manifest.schema.json
var Manifest []byte

// Workflow is the structural half of the workflow definition rules (docs/WORKFLOWS.md 3, X41.2a).
//
//go:embed workflow.schema.json
var Workflow []byte
