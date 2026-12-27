package journey

import "testing"

func TestBannedNames(t *testing.T) {
	for _, n := range []string{"token", "Access_Token", "id_token", "code", "STATE", "secret", "password", "pass", "key", "apiKey", "auth", "session", "cookie", "sig", "signature", "jwt", "bearer", "authorization", "user_token", "x-api-key", "sessionId"} {
		if !bannedName(n) {
			t.Errorf("%q must be banned", n)
		}
	}
	for _, n := range []string{"range", "limit", "template", "id", "groupBy"} {
		if bannedName(n) {
			t.Errorf("%q must not be banned", n)
		}
	}
}

func TestRegistryRefusesBannedNames(t *testing.T) {
	r := NewRegistry()
	r.Add("/x", "token", Field{Class: ClassPublic})
	if _, ok := r.Lookup("/x", "token"); ok {
		t.Error("a banned name was registered")
	}
}

func TestLooksSecret(t *testing.T) {
	yes := []string{"Bearer abcdefghijkl", "eyJhbGciOiJIUzI1NiJ9.eyJzdWIiOiJ4In0.sig", "AKIAIOSFODNN7EXAMPLE", "0af7651916cd43dd8448eb211c80319c", "a@b.io", "4111 1111 1111 1111", "nbl_abcdefgh12345", "-----BEGIN PRIVATE KEY-----", "ghp_abcdefghijklmnopqrstuv"}
	no := []string{"1h", "/traces/:id", "api.403", "span-12", "1234 5678", "search.results"}
	for _, s := range yes {
		if !looksSecret(s) {
			t.Errorf("%q must look secret", s)
		}
	}
	for _, s := range no {
		if looksSecret(s) {
			t.Errorf("%q must not look secret", s)
		}
	}
}

func TestExpectValuesAreCodesOnly(t *testing.T) {
	z := &sanitizer{fields: NewRegistry()}
	for _, v := range []string{"Free Text", "hello world", "UPPER", "a@b.io", "<script>"} {
		if e := z.expect(&Expect{Kind: "state", Value: v}); e.Value != nil {
			t.Errorf("%q kept", v)
		}
	}
	if e := z.expect(&Expect{Kind: "route", Value: "/traces/:id"}); e.Value != "/traces/:id" {
		t.Errorf("route template dropped")
	}
}
