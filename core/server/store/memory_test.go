package store_test

import (
	"testing"

	"nebula.dev/nebula/core/server/store"
	"nebula.dev/nebula/core/server/store/storetest"
)

func TestMemoryStore(t *testing.T) {
	storetest.Run(t, func(t *testing.T) store.Store { return store.NewMemory() })
}
