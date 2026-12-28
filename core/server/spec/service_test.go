package spec

import (
	"strings"
	"testing"
)

// x-nebula-service (X35.3b, S-087): the real spec opens only a few read operations, none of the closed kinds, and the check refuses the rest.
func TestRealSpecServiceOperations(t *testing.T) {
	s := load(t)
	if probs := s.CheckService(); len(probs) != 0 {
		t.Fatalf("service operations: %v", probs)
	}
	open := 0
	for _, op := range s.Ops {
		if !op.Service {
			continue
		}
		open++
		if op.Scope != "read" || op.SecretResponse || op.SessionOnly || strings.HasPrefix(op.Path, "/v1/auth") || strings.HasPrefix(op.Path, "/v1/service-identities") {
			t.Errorf("%s %s should not be open to services", op.Method, op.Path)
		}
	}
	if open == 0 {
		t.Fatal("no operation is open to a service credential, so nothing can be tested end to end")
	}
	// every identity administration operation is closed, and the default is closed
	for _, id := range []string{"listServiceIdentities", "createServiceIdentity", "getServiceIdentity", "updateServiceIdentity", "setServiceIdentityState", "issueServiceIdentityCredential", "listServiceIdentityCredentials"} {
		if op := s.ByID[id]; op == nil || op.Service {
			t.Errorf("%s missing or open to services", id)
		}
	}
	if !s.ByID["issueServiceIdentityCredential"].SecretResponse {
		t.Error("issuing a credential must be marked x-nebula-secret-response")
	}
	for _, id := range []string{"createToken", "getMe", "createWorkflowDelegation", "mcp", "planExtensionChange"} {
		if op := s.ByID[id]; op != nil && op.Service {
			t.Errorf("%s is open to services", id)
		}
	}
}

func TestCheckServiceRefusals(t *testing.T) {
	mk := func(path, extra string) *Spec {
		y := "openapi: 3.0.0\npaths:\n  " + path + ":\n    get:\n      operationId: probe\n      x-nebula-service: true\n" + extra + "      responses:\n        \"200\": { description: ok }\n"
		sp, err := Parse([]byte(y))
		if err != nil {
			t.Fatal(err)
		}
		return sp
	}
	for name, sp := range map[string]*Spec{
		"public":          mk("/v1/x", "      security: []\n"),
		"session only":    mk("/v1/x", "      x-nebula-scope: read\n      x-nebula-session-only: true\n"),
		"secret":          mk("/v1/x", "      x-nebula-scope: read\n      x-nebula-secret-response: true\n"),
		"admin scope":     mk("/v1/x", "      x-nebula-scope: admin\n"),
		"agent scope":     mk("/v1/x", "      x-nebula-scope: agent\n"),
		"mcp write":       mk("/v1/x", "      x-nebula-scope: read\n      x-nebula-mcp: { readOnly: false }\n"),
		"auth prefix":     mk("/v1/auth/me", "      x-nebula-scope: read\n"),
		"tokens prefix":   mk("/v1/tokens", "      x-nebula-scope: read\n"),
		"identity prefix": mk("/v1/service-identities/{id}", "      x-nebula-scope: read\n"),
		"mcp path":        mk("/mcp", "      x-nebula-scope: read\n"),
	} {
		if len(sp.CheckService()) == 0 {
			t.Errorf("%s: not refused", name)
		}
	}
	if probs := mk("/v1/ok", "      x-nebula-scope: read\n").CheckService(); len(probs) != 0 {
		t.Fatalf("a plain read operation was refused: %v", probs)
	}
	// without the flag nothing is checked and nothing is open
	sp, _ := Parse([]byte("openapi: 3.0.0\npaths:\n  /v1/auth/me:\n    get:\n      operationId: p\n      responses:\n        \"200\": { description: ok }\n"))
	if sp.ByID["p"].Service || len(sp.CheckService()) != 0 {
		t.Fatal("default must be closed and unchecked")
	}
}
