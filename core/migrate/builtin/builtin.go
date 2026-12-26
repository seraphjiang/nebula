// Package builtin registers the reference sources and sinks of the nebula.migrate extension that ship in the
// binary. Each one lives in its own package and could be shipped as a separate extension that depends on
// nebula.migrate and contributes to the migration.source / migration.sink points.
package builtin

import (
	"nebula.dev/nebula/core/migrate"
	chsink "nebula.dev/nebula/core/migrate/sinks/clickhouse"
	ossink "nebula.dev/nebula/core/migrate/sinks/opensearch"
	chsrc "nebula.dev/nebula/core/migrate/sources/clickhouse"
	ossrc "nebula.dev/nebula/core/migrate/sources/opensearch"
	promsrc "nebula.dev/nebula/core/migrate/sources/prometheus"
	splsrc "nebula.dev/nebula/core/migrate/sources/splunk"
)

// Owner is the owner id of the built in contributions.
const Owner = "builtin"

// Register adds the reference sources and sinks to r.
func Register(r *migrate.Registry) error {
	for _, t := range []migrate.SourceType{chsrc.Type(Owner), promsrc.Type(Owner), ossrc.Type(Owner), splsrc.Type(Owner)} {
		if err := r.RegisterSource(t); err != nil {
			return err
		}
	}
	for _, t := range []migrate.SinkType{chsink.Type(Owner), ossink.Type(Owner)} {
		if err := r.RegisterSink(t); err != nil {
			return err
		}
	}
	return nil
}
