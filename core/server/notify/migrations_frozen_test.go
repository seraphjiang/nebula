package notify

import (
	"testing"

	"nebula.dev/nebula/core/server/store/migtest"
)

// frozenMigrations are the sha256 of the migrations as deployed. A shipped migration must never change: a database that ran it would not run
// the edited text again, and the next migration may then fail on it. Append new migrations and add their hashes here.
var frozenMigrations = []string{
	"d22be51c0c43ac56101c91c7b99a22564e239e71aa1997d23ca0717107345cfa",
	"7cf52f472cc0195c5b31437a0dfa00726c879ab361dc802d8a21cf4ebe166a05",
	"8e2abd02e7f33bf9fe401e303be290171b6c9d6de3548e512dd446ec118aff1f",
	"64ad272488c5e8d5f69e1ac5cd4dbbcce92dee4df394467ef34592c9e0ce64e1", // p22-5: nt_inbox
}

func TestShippedMigrationsAreNeverEdited(t *testing.T) {
	migtest.Frozen(t, migrations, frozenMigrations)
}

func TestADatabaseFromAnyEarlierSchemaUpgrades(t *testing.T) {
	migtest.Upgrades(t, "notify", migrations)
}
