package migratesvc

import (
	"nebula.dev/nebula/core/migrate"
	"nebula.dev/nebula/core/migrate/builtin"
)

func registerBuiltin(r *migrate.Registry) error { return builtin.Register(r) }
