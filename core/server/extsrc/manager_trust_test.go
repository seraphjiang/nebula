package extsrc_test

import (
	"context"
	"errors"
	"testing"

	"nebula.dev/nebula/core/server/extsrc"
)

type fakeConfigs struct{ names map[string]bool }

func (f fakeConfigs) ListTenantSources(context.Context, string) ([]extsrc.Config, error) {
	return nil, nil
}
func (f fakeConfigs) TenantSourceNameUsed(_ context.Context, n string) (bool, error) {
	return f.names[n], nil
}

// R45-03: an operator (platform) source must not take the name of an existing tenant source, or installs recorded from the tenant
// source would be read as operator trusted.
func TestAddPlatformRefusesNameOfTenantSource(t *testing.T) {
	m := extsrc.NewManager(testEnv(), fakeConfigs{names: map[string]bool{"x": true}})
	st, err := extsrc.NewLocalStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	err = m.AddPlatform(extsrc.NewUploads("x", st))
	if err == nil || !errors.Is(err, extsrc.ErrConflict) {
		t.Fatalf("want ErrConflict for a name a tenant already uses, got %v", err)
	}
	if len(m.Platform()) != 0 {
		t.Fatal("the source must not be registered")
	}
	if err := m.AddPlatform(extsrc.NewUploads("y", st)); err != nil {
		t.Fatalf("a free name is fine: %v", err)
	}
}
