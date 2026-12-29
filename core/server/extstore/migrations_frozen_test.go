package extstore

import (
	"testing"

	"nebula.dev/nebula/core/server/store/migtest"
)

// frozenMigrations are the sha256 of the migrations as deployed. A shipped migration must never change: a database that ran it would not run
// the edited text again, and the next migration may then fail on it. Append new migrations and add their hashes here.
var frozenMigrations = []string{
	"39bb3979e195d75482eb27b7566c1a807849cf318b627116b80be092d07de6e4",
	"7b0df78dfbf8feab2bf66c08143488c49d777f9a2ffd9472a5ffd750883897b2",
	"c3ad831689348f551ef0532c18e86714f52e896ce5717800dd57c840e0f2b683",
	"a66450f39e4cd2b019ac5ef55defdc4feb915d30e9e25733c4df6e13131df28f",
	"1330087cffd8d268ca4a0c74533a346aea343fd276f869d8d0515ee93cbc2cfa",
	"49b23398fb44c544c0aeaf86390dcbcc2f668640df62a23f2785b59c17fe3c1a",
	"99c9d98208c49a598adbcfb8af7cc54e7a2e7e6e638b7358f8241561d557d140",
	"6d7937b00b16088cbd491c5c79a68d8d21683a70ecc8619c92741479dff5bfe0",
}

func TestShippedMigrationsAreNeverEdited(t *testing.T) {
	migtest.Frozen(t, migrations, frozenMigrations)
}

func TestADatabaseFromAnyEarlierSchemaUpgrades(t *testing.T) {
	migtest.Upgrades(t, "extstore", migrations)
}
