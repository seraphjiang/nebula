package provision

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestParseRejectsBadFiles(t *testing.T) {
	cases := map[string]string{
		"literal secret":    "version: 1\ndatasources:\n  - {name: a, type: t, secretRef: {password: hunter2}}\n",
		"both env and file": "version: 1\ndatasources:\n  - {name: a, type: t, secretRef: {password: {env: A, file: /x}}}\n",
		"unknown field":     "version: 1\nfoo: 1\n",
		"wrong version":     "version: 2\n",
		"dup extension":     "version: 1\nextensions: [{id: a}, {id: a}]\n",
		"bad grants word":   "version: 1\nextensions: [{id: a, grantPermissions: everything}]\n",
		"empty":             "",
	}
	for name, y := range cases {
		if _, err := Parse([]byte(y)); err == nil {
			t.Errorf("%s: accepted", name)
		} else if strings.Contains(err.Error(), "hunter2") {
			t.Errorf("%s: echoed the secret: %v", name, err)
		}
	}
}

func TestParseSampleAndDefaults(t *testing.T) {
	f, err := Load(filepath.Join("testdata", "provision.sample.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	if !f.Extensions[1].GrantPermissions.All || f.Extensions[0].GrantPermissions.List[0] != "kv" || f.Datasources[0].SecretRef["bearerToken"].Env == "" {
		t.Fatalf("%+v", f)
	}
	g, err := Parse([]byte("version: 1\nextensions: [{id: a}]\n"))
	if err != nil || g.Extensions[0].Policy != "opt-in" {
		t.Fatalf("default policy: %+v %v", g, err)
	}
}

func TestRefResolveNeverEchoesValue(t *testing.T) {
	t.Setenv("PROV_T_SECRET", "s3cr3t")
	if v, err := (Ref{Env: "PROV_T_SECRET"}).Resolve(); err != nil || v != "s3cr3t" {
		t.Fatal(v, err)
	}
	p := filepath.Join(t.TempDir(), "s")
	_ = os.WriteFile(p, []byte("fromfile\n"), 0o600)
	if v, err := (Ref{File: p}).Resolve(); err != nil || v != "fromfile" {
		t.Fatal(v, err)
	}
	if _, err := (Ref{Env: "PROV_T_UNSET"}).Resolve(); err == nil {
		t.Fatal("unset env accepted")
	}
	if _, err := (Ref{File: filepath.Join(t.TempDir(), "nope")}).Resolve(); err == nil {
		t.Fatal("missing file accepted")
	}
}

func TestSubsetIgnoresServerDefaults(t *testing.T) {
	have := map[string]any{"baseUrl": "x", "timeoutSeconds": float64(30), "n": map[string]any{"a": float64(1), "b": 2.0}}
	if !subset(map[string]any{"baseUrl": "x", "n": map[string]any{"a": 1}}, have) {
		t.Fatal("equal subset reported different")
	}
	if subset(map[string]any{"baseUrl": "y"}, have) || subset(map[string]any{"missing": 1}, have) {
		t.Fatal("different config reported equal")
	}
}
