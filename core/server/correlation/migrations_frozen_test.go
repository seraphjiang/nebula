package correlation

import (
	"testing"

	"nebula.dev/nebula/core/server/store/migtest"
)

// frozenMigrations are the sha256 of the migrations as deployed. A shipped migration must never change: append new ones and add their hashes here.
var frozenMigrations = []string{
	"b3cfbfcf39f04683f6d2c8fb395fd507ad8a504d18ba4bb084ec632638c19232",
}

func TestShippedMigrationsAreNeverEdited(t *testing.T) {
	migtest.Frozen(t, migrations, frozenMigrations)
}

func TestADatabaseFromAnyEarlierSchemaUpgrades(t *testing.T) {
	migtest.Upgrades(t, "correlation", migrations)
}
