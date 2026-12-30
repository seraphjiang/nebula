package manifest

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestServerCeilingsCheck(t *testing.T) {
	srv := func(mem, to, conc, resp int) *Server {
		s := &Server{Wasm: "a.wasm"}
		s.Limits.MemoryMb, s.Limits.TimeoutMs, s.Limits.MaxConcurrent, s.Limits.MaxResponseKb = mem, to, conc, resp
		return s
	}
	var c ServerCeilings // zero value: the defaults
	if err := c.Check("a.b", srv(256, 30000, 32, 4096)); err != nil {
		t.Fatalf("at the ceiling: %v", err)
	}
	if err := c.Check("a.b", srv(0, 0, 0, 0)); err != nil {
		t.Fatalf("unset limits take the host default: %v", err)
	}
	if err := c.Check("a.b", nil); err != nil {
		t.Fatal(err)
	}
	err := c.Check("a.b", srv(257, 30001, 33, 4097))
	if err == nil {
		t.Fatal("above the ceiling")
	}
	for _, k := range []string{"wasm.max_memory_mb", "wasm.max_timeout", "wasm.max_concurrent", "wasm.max_response_kb", "a.b", "at most 256 MB"} {
		if !strings.Contains(err.Error(), k) {
			t.Errorf("message lacks %q: %v", k, err)
		}
	}
	if err := (ServerCeilings{MemoryMb: 1024}).Check("a.b", srv(1024, 1000, 1, 1)); err != nil {
		t.Errorf("a raised ceiling: %v", err)
	}
}

// The schema bounds every ceiling: a manifest cannot ask for more than these however the operator configures the host.
func TestSchemaServerLimitMaximums(t *testing.T) {
	base := `{"id":"a.b","name":"A","version":"1.0.0","engines":{"nebula":"^0.1.0","sdk":"^0.1.0"},"server":{"wasm":"a.wasm","limits":%s}}`
	for _, c := range []struct {
		lim string
		ok  bool
	}{
		{`{"memoryMb":4095,"timeoutMs":600000,"maxResponseKb":65536,"maxConcurrent":256}`, true},
		{`{"memoryMb":4096}`, false}, {`{"timeoutMs":600001}`, false}, {`{"maxResponseKb":65537}`, false}, {`{"maxConcurrent":257}`, false},
	} {
		raw := strings.Replace(base, "%s", c.lim, 1)
		var m map[string]any
		if err := json.Unmarshal([]byte(raw), &m); err != nil {
			t.Fatal(err)
		}
		_, err := Parse([]byte(raw))
		if (err == nil) != c.ok {
			t.Errorf("%s: ok=%v err=%v", c.lim, c.ok, err)
		}
	}
}
