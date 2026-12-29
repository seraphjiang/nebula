package scheduler

import (
	"testing"

	"nebula.dev/nebula/core/server/store/migtest"
)

// frozenMigrations are the sha256 of the migrations as deployed. A shipped migration must never change: a database that ran it would not run
// the edited text again, and the next migration may then fail on it. Append new migrations and add their hashes here.
var frozenMigrations = []string{
	"2633d6c55ec429b0e2363c7c191e916cf2968fd512e80d33bfbda890435a3989",
	"471f7012140b596041654f0a3c6d67cfa74dd8e01d88e5d9ee2c99f8cf5bc6ac",
	"9ed45569fb59d4bb72478debc396526e01be3475152f3e2c58c8ec460c2064ff",
	"5485bff725092165b30222c74470e500cac57eda24644952b75ed8ec8eebe55d",
	"12ac404b56c694420ced8815434c11e21948af2937ca1f40156961a6f11f23f1",
	"ed2a6713033134b7fc8f4fafcaa9b351f5e8ba94968e5e9fb24eea7e85fba200",
	"d6934a3456eafb56a44f9ec81e2711b72b4c2e3431d673e10381687d5a9f3fbe",
}

func TestShippedMigrationsAreNeverEdited(t *testing.T) {
	migtest.Frozen(t, migrations, frozenMigrations)
}

func TestADatabaseFromAnyEarlierSchemaUpgrades(t *testing.T) {
	migtest.Upgrades(t, "scheduler", migrations)
}
