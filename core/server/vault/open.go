package vault

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
)

// Options say where the master key (KEK) comes from. They map one to one to the vault.* configuration keys.
type Options struct {
	// Provider names the key provider: "local" (default) or one registered with RegisterProvider (a KMS).
	Provider string
	// MasterKey is a base64 32 byte key from configuration or the environment. It wins over KeyFile.
	MasterKey string
	// PreviousMasterKeys are older base64 keys that may still wrap data keys until `nebula keys rotate` ran.
	PreviousMasterKeys []string
	// KeyFile is the JSON keyring (mode 0600). Used when MasterKey is empty.
	KeyFile string
	// KMSKeyID is the key id or ARN for a KMS provider.
	KMSKeyID string
	// CreateKeyFile lets OpenProvider generate KeyFile when it does not exist. `nebula keys init` sets it, and so
	// does `nebula serve` on a fresh install; serve refuses to do it when the vault already holds secrets.
	CreateKeyFile bool
}

// ProviderFactory builds a KeyProvider for a named provider, for example a KMS adapter registered by a build that
// links the cloud SDK. See docs/CREDENTIALS.md.
type ProviderFactory func(Options) (KeyProvider, error)

var (
	factoryMu sync.RWMutex
	factories = map[string]ProviderFactory{}
)

// RegisterProvider makes a provider available under name for Options.Provider and vault.provider.
func RegisterProvider(name string, f ProviderFactory) {
	factoryMu.Lock()
	defer factoryMu.Unlock()
	factories[name] = f
}

// ErrNoKeyFile means the key file does not exist and Options did not allow creating it.
var ErrNoKeyFile = errors.New("vault: master key file does not exist")

// OpenProvider resolves Options to a KeyProvider. Order: a registered named provider, else a static master key
// from configuration, else the key file.
func OpenProvider(o Options) (KeyProvider, error) {
	switch o.Provider {
	case "", "local":
	default:
		factoryMu.RLock()
		f := factories[o.Provider]
		factoryMu.RUnlock()
		if f == nil {
			factoryMu.RLock()
			names := make([]string, 0, len(factories))
			for n := range factories {
				names = append(names, n)
			}
			factoryMu.RUnlock()
			sort.Strings(names)
			return nil, fmt.Errorf("vault.provider %q is not available in this build (available: local%s). A KMS provider is a documented seam, see docs/CREDENTIALS.md",
				o.Provider, prefixed(names))
		}
		return f(o)
	}
	if strings.TrimSpace(o.MasterKey) != "" {
		return NewStaticProvider(o.MasterKey, o.PreviousMasterKeys)
	}
	if o.KeyFile == "" {
		return nil, errors.New("vault: set vault.master_key (or NEBULA_VAULT_MASTER_KEY) or vault.key_file")
	}
	if _, err := os.Stat(o.KeyFile); errors.Is(err, os.ErrNotExist) && !o.CreateKeyFile {
		return nil, fmt.Errorf("%w: %s (run `nebula keys init`)", ErrNoKeyFile, o.KeyFile)
	}
	return OpenLocalProvider(o.KeyFile)
}

func prefixed(names []string) string {
	if len(names) == 0 {
		return ""
	}
	return ", " + strings.Join(names, ", ")
}

// DefaultKeyFile is where `nebula keys init` puts the keyring when vault.key_file is not set: under the user's
// configuration directory, never inside a repository or the data directory that backups copy next to the database.
func DefaultKeyFile() (string, error) {
	d, err := os.UserConfigDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(d, "nebula", "vault.key"), nil
}

// HasSecrets reports whether the vault database in dir already holds secrets. serve uses it to refuse creating a
// new master key over data the old one protected (a lost key file must be an error, not a silent new key).
func HasSecrets(dir string) (bool, error) {
	if dir == "" {
		return false, nil
	}
	if _, err := os.Stat(filepath.Join(dir, "vault.db")); err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return false, nil
		}
		return false, err
	}
	v, err := Open(dir, nil)
	if err != nil {
		return false, err
	}
	defer v.Close()
	var n int
	if err := v.db.QueryRow(`SELECT (SELECT COUNT(*) FROM secrets)`).Scan(&n); err != nil {
		return false, err
	}
	return n > 0, nil
}
