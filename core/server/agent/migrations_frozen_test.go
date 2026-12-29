package agent

import (
	"testing"

	"nebula.dev/nebula/core/server/store/migtest"
)

// frozenMigrations are the sha256 of the migrations as deployed. A shipped migration must never change: a database that ran it would not run
// the edited text again, and the next migration may then fail on it. Append new migrations and add their hashes here.
var frozenMigrations = []string{
	"1bdc8a7ed9ecab65e5505d9c6b53c0c26bcf00be3c573b147da442606054de81",
	"07f7148c294bc06109fc3cf107b3912e41ea7dc1693f08aeb7be0a9bd8204116",
	"92fa249ba88385b93fc2e4adadd5411f19def0fd67b5735385cb6b413d075f64", // M6.2 mcp_servers.proxy_tools
	"01caef130edaaa520bcfaca6c8622c53f754927627cc7e8c1d883d083a699996", // R110-02 audit_keys
}

func TestShippedMigrationsAreNeverEdited(t *testing.T) {
	migtest.Frozen(t, migrations, frozenMigrations)
}

func TestADatabaseFromAnyEarlierSchemaUpgrades(t *testing.T) {
	migtest.Upgrades(t, "agent", migrations)
}
