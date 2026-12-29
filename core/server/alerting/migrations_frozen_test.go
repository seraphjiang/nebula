package alerting

import (
	"testing"

	"nebula.dev/nebula/core/server/store/migtest"
)

// frozenMigrations are the sha256 of the migrations as deployed. A shipped migration must never change: a database that ran it would not run
// the edited text again, and the next migration may then fail on it. Append new migrations and add their hashes here.
var frozenMigrations = []string{
	"c24145f99aab5694b45729f100f58eb51a68532077aa2a0dc43d97cc908078ad",
	"81b378be53d888b2d30c0258ee1ff5e3f4dd6e7255ad2cffaee7ad6b22fcf171",
	"2793e11b3f3bcdd9a354110e2384582cd8d5ef9220a1bdbecbc81431c204e5b1", // al_outbox (X34.2e-2)
	"7efea935c133add95e32a17b744e9e7b2055d732dc7925d6bc16735b72e67af5", // al_group_job (X25.p13-1)
}

func TestShippedMigrationsAreNeverEdited(t *testing.T) {
	migtest.Frozen(t, migrations, frozenMigrations)
}

func TestADatabaseFromAnyEarlierSchemaUpgrades(t *testing.T) {
	migtest.Upgrades(t, "alerting", migrations)
}
