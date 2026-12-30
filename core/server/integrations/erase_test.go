package integrations

import (
	"context"
	"testing"
)

// R143-02: the open authorizations of a removed person go and their id leaves the allowed-users lists; others stay.
func TestEraseUser(t *testing.T) {
	e := newEnv(t)
	db := e.svc.db.sql
	if _, err := db.Exec(`INSERT INTO integrations(tenant,name,flow,auth_url,token_url,client_id,scopes,enabled,allowed_roles,allowed_users,connected,token_expires,updated_by,updated_at) VALUES('A','one','authorization_code','','','c','[]',1,'[]','["pat","quinn"]',0,'','adm','x'),('B','one','authorization_code','','','c','[]',1,'[]','["pat"]',0,'','adm','x')`); err != nil {
		t.Fatal(err)
	}
	for _, u := range []string{"pat", "quinn"} {
		if _, err := db.Exec(`INSERT INTO oauth_states(state_hash,tenant,user_id,name,verifier,redirect_uri,expires_at) VALUES(?,?,?,?,?,?,?)`, "h-"+u, "A", u, "one", "v", "r", "2999"); err != nil {
			t.Fatal(err)
		}
	}
	if err := e.svc.EraseUser(context.Background(), "A", "pat"); err != nil {
		t.Fatal(err)
	}
	var users string
	_ = db.QueryRow(`SELECT allowed_users FROM integrations WHERE tenant='A'`).Scan(&users)
	if users != `["quinn"]` {
		t.Errorf("allowed users: %s", users)
	}
	_ = db.QueryRow(`SELECT allowed_users FROM integrations WHERE tenant='B'`).Scan(&users)
	if users != `["pat"]` {
		t.Errorf("another tenant's list changed: %s", users)
	}
	var n int
	_ = db.QueryRow(`SELECT COUNT(*) FROM oauth_states WHERE user_id='pat'`).Scan(&n)
	if n != 0 {
		t.Error("an open authorization of the removed person remains")
	}
	_ = db.QueryRow(`SELECT COUNT(*) FROM oauth_states WHERE user_id='quinn'`).Scan(&n)
	if n != 1 {
		t.Error("another person's authorization was removed")
	}
}
