package vault

import (
	"testing"

	"nebula.dev/nebula/core/server/store/migtest"
)

// frozenMigrations are the sha256 of the migrations as deployed. A shipped migration must never change: a database that ran it would not run
// the edited text again, and the next migration may then fail on it. Append new migrations and add their hashes here.
var frozenMigrations = []string{
	"60a61c401be07e1b5297f719e94879f9895bd420c62dc4e5fd3dc7f9ca5f2ae6",
	"b7bddff4f1bbc45f4b84d1a0151a56f7428758b13e2a5ce7ebf37376c20c7dc5",
	"6e327ff4ad5b7a0756a1893518a44da8b5d4e4eaa4e78aa68033962ed34cc3f9",
	"59082bf592f81b6c9d51018ebd9c9013705333c80c545e53fa7ccc8601329cc4",
}

func TestShippedMigrationsAreNeverEdited(t *testing.T) {
	migtest.Frozen(t, migrations, frozenMigrations)
}

func TestADatabaseFromAnyEarlierSchemaUpgrades(t *testing.T) {
	migtest.Upgrades(t, "vault", migrations)
}
