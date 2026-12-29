package integrations

import (
	"testing"

	"nebula.dev/nebula/core/server/store/migtest"
)

// frozenMigrations are the sha256 of the migrations as deployed. A shipped migration must never change: append new ones and add their hashes here.
var frozenMigrations = []string{
	"75fcd16711677b19b14699601b29eb61aad8ef96cedf540fbe8a1cd4e0865051",
}

func TestShippedMigrationsAreNeverEdited(t *testing.T) {
	migtest.Frozen(t, migrations, frozenMigrations)
}

func TestADatabaseFromAnyEarlierSchemaUpgrades(t *testing.T) {
	migtest.Upgrades(t, "integrations", migrations)
}
