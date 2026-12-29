package feedback

import (
	"testing"

	"nebula.dev/nebula/core/server/store/migtest"
)

// frozenMigrations are the sha256 of the migrations as deployed. A shipped migration must never change: a database that ran it would not run
// the edited text again, and the next migration may then fail on it. Append new migrations and add their hashes here.
var frozenMigrations = []string{
	"f661bb5652b2ada1cb3d792cdbafa26784f3a9242f705dbfc4578e576180fee8",
	"5925572807dcc4c74c43ff1f644d93889a7df1aedd5b8312cc88da960a8622cf",
	"0b06a8c68579797a7253356a86ce2c4657871e5f27315e7925c52021c2e816e9",
}

func TestShippedMigrationsAreNeverEdited(t *testing.T) {
	migtest.Frozen(t, migrations, frozenMigrations)
}

func TestADatabaseFromAnyEarlierSchemaUpgrades(t *testing.T) {
	migtest.Upgrades(t, "feedback", migrations)
}
