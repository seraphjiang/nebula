package datasource

import (
	"testing"

	"nebula.dev/nebula/core/server/store/migtest"
)

// frozenMigrations are the sha256 of the migrations as deployed. A shipped migration must never change: a database that ran it would not run
// the edited text again, and the next migration may then fail on it. Append new migrations and add their hashes here.
var frozenMigrations = []string{
	"c55dd0fce2530394c80b8e8b3c2c52d2a7785072b8619fbb9a9d2137395d3a8c",
	"867e5bf3204b51f1628bbb81520c87183320cd3d32280fb215c2a0a5a58c3878",
	"399e0405510bce51701fad7cb1ea92a3772416eb1bd4c06fa7837062626a3fef",
	"c860a91c328867a5b4377e1ca128aa2566b59d2d41b50b8dd6a22d48bca555c2",
	"45bedf77bbd62b3f85a56b44ed240fade5208fdd6164fd0bfa3fb87af305573b", // G7.2 provisioned
}

func TestShippedMigrationsAreNeverEdited(t *testing.T) {
	migtest.Frozen(t, migrations, frozenMigrations)
}

func TestADatabaseFromAnyEarlierSchemaUpgrades(t *testing.T) {
	migtest.Upgrades(t, "datasource", migrations)
}
