package extsettings

import (
	"testing"

	"nebula.dev/nebula/core/server/store/migtest"
)

// frozenMigrations are the sha256 of the migrations as deployed. A shipped migration must never change: append new ones and add their hashes here.
var frozenMigrations = []string{
	"f75ed3878b05ad28f6fa94153b0ccfe173e076e0d7d54c2b08584de5102e2771",
}

func TestShippedMigrationsAreNeverEdited(t *testing.T) {
	migtest.Frozen(t, migrations, frozenMigrations)
}

func TestADatabaseFromAnyEarlierSchemaUpgrades(t *testing.T) {
	migtest.Upgrades(t, "extsettings", migrations)
}
