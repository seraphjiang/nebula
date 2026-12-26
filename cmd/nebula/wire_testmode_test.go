package main

import (
	"flag"
	"io"
	"log/slog"
	"strings"
	"testing"

	"nebula.dev/nebula/core/server/config"
)

func testmodeEnv(t *testing.T, env map[string]string, flags map[string]string) ServeEnv {
	t.Helper()
	cfg, err := config.Load(config.Options{Env: func(k string) string { return env[k] }, Flags: flags,
		ReadFile: func(string) ([]byte, error) { return nil, nil }})
	if err != nil {
		t.Fatal(err)
	}
	return ServeEnv{Config: cfg, Log: slog.New(slog.NewTextHandler(io.Discard, nil))}
}

func buildTestmode(env ServeEnv) error {
	for _, m := range serveModules {
		if m.Name == "testmode" {
			fs := flag.NewFlagSet("t", flag.ContinueOnError)
			_, _, err := m.Flags(fs)(env)
			return err
		}
	}
	panic("testmode module not registered")
}

func TestTestModeNeedsTheEnvVarAndALoopbackListener(t *testing.T) {
	// no env var: inert even on a public address
	if err := buildTestmode(testmodeEnv(t, nil, map[string]string{"addr": "0.0.0.0:8210"})); err != nil {
		t.Fatalf("off: %v", err)
	}
	// env var on a non-loopback address: the server must refuse to start
	err := buildTestmode(testmodeEnv(t, map[string]string{"NEBULA_TEST_MODE": "1"}, map[string]string{"addr": "0.0.0.0:8210"}))
	if err == nil || !strings.Contains(err.Error(), "loopback") {
		t.Fatalf("want a loopback refusal, got %v", err)
	}
	// default address is loopback: allowed
	if err := buildTestmode(testmodeEnv(t, map[string]string{"NEBULA_TEST_MODE": "1"}, nil)); err != nil {
		t.Fatalf("on, loopback: %v", err)
	}
}

func TestTestModeCannotBeSetFromTheConfigFile(t *testing.T) {
	_, err := config.Load(config.Options{Env: func(k string) string {
		if k == "NEBULA_CONFIG" {
			return "/x.yaml"
		}
		return ""
	}, ReadFile: func(string) ([]byte, error) { return []byte("testmode:\n  enabled: true\n"), nil }})
	if err == nil {
		t.Fatal("testmode.enabled in the config file must be rejected")
	}
}
