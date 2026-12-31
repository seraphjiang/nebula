// Package schema embeds the extension manifest, workflow definition and dashboard JSON Schemas.
package schema

import _ "embed"

//go:embed extension.manifest.schema.json
var Manifest []byte

// Workflow is the structural half of the workflow definition rules (docs/WORKFLOWS.md 3, X41.2a).
//
//go:embed workflow.schema.json
var Workflow []byte

// Dashboard is the strict write-path schema of the dashboard document, schema version 2 (docs/adr/0012-dashboard-format.md, G11.2).
//
//go:embed dashboard.schema.json
var Dashboard []byte
