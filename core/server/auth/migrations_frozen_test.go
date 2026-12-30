package auth

import (
	"testing"

	"nebula.dev/nebula/core/server/store/migtest"
)

// frozenMigrations are the sha256 of the migrations as deployed. A shipped migration must never change: a database that ran it would not run
// the edited text again, and the next migration may then fail on it. Append new migrations and add their hashes here.
var frozenMigrations = []string{
	"4df311e2960734bb40116a281e5a070ca875014c48eae9544d473e8b2050b9e0",
	"87a36ff1181246d2c21a984b680d3d701b1c064f15cc3b49d0307326b14b5cdd",
	"c87d216b1143e00a26ed0be6f9a5b05dfcedb3c517fde10cc5c9a87980a3cad4",
	"58ecbf52102eccf7e6563c4b758b0beb7645de04edceb2673713525355b353a4",
	"42f97cb13dc6e8a812ce3ce749ad055ea3b19e2198255817631ea8cca556eefd",
	"97e0224242e1cad8aa81bdbc683ea55e0395660a1fa68488b845c6b72576d1c6", // p22-1: stepup_failures
}

func TestShippedMigrationsAreNeverEdited(t *testing.T) {
	migtest.Frozen(t, migrations, frozenMigrations)
}

func TestADatabaseFromAnyEarlierSchemaUpgrades(t *testing.T) { migtest.Upgrades(t, "auth", migrations) }
