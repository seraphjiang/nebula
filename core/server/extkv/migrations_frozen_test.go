package extkv

import (
	"testing"

	"nebula.dev/nebula/core/server/store/migtest"
)

// frozenMigrations are the sha256 of the migrations as deployed. A shipped migration must never change: a database that ran it would not run
// the edited text again, and the next migration may then fail on it. Append new migrations and add their hashes here.
var frozenMigrations = []string{
	"a67c09b154b349b8a4e7ed3be06fdfa12e4e03b662125e48d0ec8d1874c684e3",
	"fb02acccd9807ad57a131b5395592c2a7f816ee3c72d0252b486189ab2706f5e",
	"6290dcebcbb55b9e9ebd1291dc5a83709302f238fd216b2638826b473378aa9f",
	"8c6be621d5a7ae7e0402e14f33293a1d2f91674a1c923fbed190c662cbcc920e",
	"6de861367a7bff814d6f783914e64e0194035d1235f785b2d82d8983d82bb34f",
	"9aae1115fd8a0c91c88fbbc0dbc265e76051628cf6f16e025547a19958cf1198",
	"9435dc6884adf2eda6a7c13f159e84fbeeaf454ddc3d620d6e2b826b6a619ec3", // G7.2 provisioned
	"06a918e0a9bea6465fa1291601e0bd5720677510f821f1c515aa97e874d5ee87", // G10.1 kind_version
}

func TestShippedMigrationsAreNeverEdited(t *testing.T) {
	migtest.Frozen(t, migrations, frozenMigrations)
}

func TestADatabaseFromAnyEarlierSchemaUpgrades(t *testing.T) {
	migtest.Upgrades(t, "extkv", migrations)
}
