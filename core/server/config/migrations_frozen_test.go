package config

import (
	"testing"

	"nebula.dev/nebula/core/server/store/migtest"
)

// frozenMigrations are the sha256 of the migrations as deployed. A shipped migration must never change: a database that ran it would not run
// the edited text again, and the next migration may then fail on it. Append new migrations and add their hashes here.
var frozenMigrations = []string{
	"e53fb9ed715c302e9bd7586edab9c5d07319ba08b12d3210513c90503d800bac",
}

func TestShippedMigrationsAreNeverEdited(t *testing.T) {
	migtest.Frozen(t, tenantMigrations, frozenMigrations)
}

func TestADatabaseFromAnyEarlierSchemaUpgrades(t *testing.T) {
	migtest.Upgrades(t, "config", tenantMigrations)
}
