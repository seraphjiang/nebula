package report

import (
	"testing"

	"nebula.dev/nebula/core/server/store/migtest"
)

// frozenMigrations are the sha256 of the migrations as deployed. A shipped migration must never change: a database that ran it would not run
// the edited text again, and the next migration may then fail on it. Append new migrations and add their hashes here.
var frozenMigrations = []string{
	"5dd1a9307b2c90e675bccfd46dc57e059e0122cca4c563b23e125869022c6b9a",
	"5e3a9d428cb2b57cd9c53f3aacdceef71e86127e1faa1c5a4a0b772329538b03",
	"2b397222759c29f4d76ca62d29b0561edb1ded06576b0288e980196789f477bc",
	"379c3f9b7459ba7e8d467234bf22614b06018c542044a2468fb793ffe1d7cb6a",
	"d62b9c2111709247bc3544ea4467573578fb4c1a38eac89f07c92d52df40260d",
	"9325d2bb0c019a9af98a01631e1db220bbf7ce03aba662b503ecf7fcc9bbbc61",
	"32ef3ffb18f654939be3abc9daa945e017f81e0c4137e55f7c7cc071daf4d576",
	"b2e601e95fe24efa0f786854009aba0271d9c490b453d1b938260a007a019305",
	"703ae3364509f358cefd1902082c1acc14266172386df504b4ae2ae1ab495b32",
}

func TestShippedMigrationsAreNeverEdited(t *testing.T) {
	migtest.Frozen(t, migrations, frozenMigrations)
}

func TestADatabaseFromAnyEarlierSchemaUpgrades(t *testing.T) {
	migtest.Upgrades(t, "reports", migrations)
}
