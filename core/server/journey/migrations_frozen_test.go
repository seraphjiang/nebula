package journey

import (
	"testing"

	"nebula.dev/nebula/core/server/store/migtest"
)

// frozenMigrations are the sha256 of the migrations as deployed. A shipped migration must never change: a database that ran it would not run
// the edited text again, and the next migration may then fail on it. Append new migrations and add their hashes here.
var frozenMigrations = []string{
	"0d07e0c403965fc87b491257819d2acbcd220f0320f18acd0d1a54f5435126bf",
	"3eb1771fa4923b22b34426270eb1b30fc1e681dfa159b5cff7a62947c7eaf6e4",
	"c95f598a25815da32b44c832e5ad613b7ca3060febae59d6a71ed12f0d96c36d",
	"3717a458d81a6cfe4074f8d45aba13af7957bcdb301169f646f2126d870598da",
	"3eb96a34335bd326f5ba05ebe979c45331a367c0d6c6bed0b2b014c20c51258b",
}

func TestShippedMigrationsAreNeverEdited(t *testing.T) {
	migtest.Frozen(t, migrations, frozenMigrations)
}

func TestADatabaseFromAnyEarlierSchemaUpgrades(t *testing.T) {
	migtest.Upgrades(t, "journeys", migrations)
}
