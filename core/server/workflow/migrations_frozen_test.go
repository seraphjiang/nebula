package workflow

import (
	"testing"

	"nebula.dev/nebula/core/server/store/migtest"
)

// frozenMigrations are the sha256 of the migrations as deployed. A shipped migration must never change: a database that ran it would not run
// the edited text again, and the next migration may then fail on it. Append new migrations and add their hashes here.
var frozenMigrations = []string{
	"507008dd701f1ba3412c268710146ab3bf55783caa98dd2ef5f32449d9b6e81b",
	"019a4abda2a684ccc34bae4939175237c31d79340d149e7d2aa6e85aebcfa93b",
	"d55f1cd7c6a28aacb97a6e98a06737de83fc1fd9e47b2ea646f00a7f93380f3e",
	"ce3addbfbfef1ccfb9a390893349de523b8e72dd9a1fc74ecc8563eca66500c8",
	"625fbdde55ea7a0edba6ee5d9b16de11e9d8fa075759d295f9ecca5bbfbb7bf8",
	"2082b239bd760cb150f8e846b848183aa5ea8cba44ce59c8043b7b4d6b2f1f0a",
	"4d35549d73e27a13eea341a712af1bb117d9437ea390e79a3cca7e924140c5b6",
	"13c966ea1392d28356c1b67de2a48c66e7644642e6b0fdd6c700a5d694856952",
	"467c0fdced2cc1c069aa5eaf0cf2af392056cdd209efe77b7f4b4fddfb4d2a51",
	"071991958443db515c08302783dcad1cc23bf1a75c5e4ff1f52450edd45044ba",
	"f520370c3c6e025fad6eea4b0580b8c1de89110cc54eb90847e3fa85f33b2c92",
	"f261a03a18a7f3917bfd4b7ff98883166caa4f3646623e944b114668172d5dbe",
}

func TestShippedMigrationsAreNeverEdited(t *testing.T) {
	migtest.Frozen(t, migrations, frozenMigrations)
}

func TestADatabaseFromAnyEarlierSchemaUpgrades(t *testing.T) {
	migtest.Upgrades(t, "workflow", migrations)
}
