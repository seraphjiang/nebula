package center

import (
	"testing"

	"nebula.dev/nebula/core/server/store"
)

// shippedMigrationHashes marks the first shipped schema (migrations 1 to 8, X45.2a) for the upgrade test below; all 30 are frozen in
// migrations_frozen_test.go.
var shippedMigrationHashes = []string{
	"928190fb81fc5ad6b017e2a1010c5289e60ce56c68b104b5b5beb0ce377d21ae",
	"01972dbf8122902028ba6dc7ad4ef9bb08c72e434ae304597eb68fb03221e5f5",
	"750bcc7042c88369365136f4300e02172b4ccecbe9dd983958c09a455528c6ed",
	"40597531f73dc45e21d1404f1578af0216730365e1c7deb154a89a8cfe287e25",
	"e18f50917be4cd146c59252e907b2c35ca6e2b6d525c0043f95190a099842e33",
	"80a0291e861b20ead005b62c435e852635673cc2605403c711f857a1840e40d3",
	"2aebb1aeaca0dfe0a2fb9edc46a837045f86d28c6242a367a75eacfa45a0574a",
	"ec662b5f18f44a3a1c4c4ef3864f1a24be45b5a726b002ea214e342522b0452b",
}

func TestADatabaseFromTheFirstShippedSchemaUpgrades(t *testing.T) {
	dir := t.TempDir()
	db, err := store.OpenModuleDB(dir, "center", migrations[:len(shippedMigrationHashes)])
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO submissions (tenant,id,publisher_id,ext_id,version,digest,key_id,size,state,created_at,updated_at) VALUES ('t','s1','p','acme.x','1.0.0','d','k',1,'approved',1,2)`); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO published (tenant,ext_id,version,digest,approval_id,publisher_id,attestation,published_at) VALUES ('t','acme.x','1.0.0','d','a','p','x',3)`); err != nil {
		t.Fatal(err)
	}
	db.Close()
	db, err = store.OpenModuleDB(dir, "center", migrations)
	if err != nil {
		t.Fatalf("upgrade from the first shipped schema: %v", err)
	}
	defer db.Close()
	var state, scan string
	if err := db.QueryRow(`SELECT state, scan FROM submissions WHERE id='s1'`).Scan(&state, &scan); err != nil || state != "approved" {
		t.Fatalf("submission kept: %v %q", err, state)
	}
	if _, err := db.Exec(`UPDATE submissions SET state='changes_requested' WHERE id='s1'`); err != nil {
		t.Fatalf("new state allowed: %v", err)
	}
	var yanked int
	if err := db.QueryRow(`SELECT yanked_at FROM published WHERE ext_id='acme.x'`).Scan(&yanked); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO comments (tenant,id,submission_id,author,role,kind,text,at) VALUES ('t','c','s1','u','reviewer','note','x',1)`); err != nil {
		t.Fatal(err)
	}
}
