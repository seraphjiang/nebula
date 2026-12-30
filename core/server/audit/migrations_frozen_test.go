package audit

import (
	"testing"

	"nebula.dev/nebula/core/server/store/migtest"
)

// frozenMigrations are the sha256 of the migrations as deployed. A shipped migration must never change: a database that ran it would not run
// the edited text again, and the next migration may then fail on it. Append new migrations and add their hashes here.
var frozenMigrations = []string{
	"c68fe25e21e87b4199aff5bd37a4aff7f49b837f89127011331e63b53a99f1f6",
	"747ea5c1a0a44496acf86c69ae950052758f3e78631c0a2d9149debe2b27ac0b", // R154-02: cp_ref
	"f67a9ec740a71dbe1377115eb31b1c0360ac6e9a34da40459b584d05bb776d90", // R155-01: hv, kid
}

func TestShippedMigrationsAreNeverEdited(t *testing.T) {
	migtest.Frozen(t, migrations, frozenMigrations)
}

func TestADatabaseFromAnyEarlierSchemaUpgrades(t *testing.T) {
	migtest.Upgrades(t, "audit", migrations)
}
