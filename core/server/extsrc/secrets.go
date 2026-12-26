package extsrc

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
)

// SecretStore is the part of the credential vault registries need (the datasource vault implements it).
type SecretStore interface {
	Put(ctx context.Context, name string, values map[string]string) error
	Get(ctx context.Context, name string) (map[string]string, error)
	Delete(ctx context.Context, name string) error
}

// VaultPrefix is the vault namespace of registry credentials. Tenant registries may only reference names below it,
// so a registry can never be pointed at a datasource's credentials (which are bound to their own target).
const VaultPrefix = "extsrc/"

// VaultName is the vault entry holding the credentials of tenant registry name.
func VaultName(registryName string) string { return VaultPrefix + registryName }

// ResolveSecret resolves a secretRef:
//
//	vault:extsrc/<name>   tenant registries: the calling tenant's vault, extsrc/ namespace only
//	env:<VAR>             platform sources: an environment variable holding JSON {"accessKeyId":...}
//	file:<path>           platform sources: a JSON file not readable by group or others
//
// Values are never logged and errors never contain them.
func ResolveSecret(ctx context.Context, vault func() SecretStore, scope Scope, ref string) (map[string]string, error) {
	scheme, rest, ok := strings.Cut(ref, ":")
	if !ok || rest == "" {
		return nil, fmt.Errorf("%w: secretRef must look like vault:extsrc/<name>, env:<VAR> or file:<path>", ErrInvalid)
	}
	var raw []byte
	switch {
	case scheme == "vault" && scope == ScopeTenant:
		if !strings.HasPrefix(rest, VaultPrefix) {
			return nil, fmt.Errorf("%w: tenant registries may only use vault names below %s", ErrInvalid, VaultPrefix)
		}
		if vault == nil || vault() == nil {
			return nil, errors.New("the credential vault is not available")
		}
		m, err := vault().Get(ctx, rest)
		if err != nil {
			return nil, errors.New("credentials not found: set them with setRegistryCredentials")
		}
		return m, nil
	case scheme == "env" && scope == ScopePlatform:
		v, ok := os.LookupEnv(rest)
		if !ok {
			return nil, fmt.Errorf("environment variable %s is not set", rest)
		}
		raw = []byte(v)
	case scheme == "file" && scope == ScopePlatform:
		f, err := os.Open(rest)
		if err != nil {
			return nil, fmt.Errorf("credential file is not readable")
		}
		defer f.Close()
		fi, err := f.Stat()
		if err != nil || !fi.Mode().IsRegular() || fi.Mode().Perm()&0o077 != 0 {
			return nil, errors.New("credential file must be a regular file with mode 0600")
		}
		raw, err = io.ReadAll(io.LimitReader(f, 64<<10))
		if err != nil {
			return nil, err
		}
	default:
		return nil, fmt.Errorf("%w: %s: is not allowed for %s sources", ErrInvalid, scheme, scope)
	}
	var m map[string]string
	if err := json.Unmarshal(raw, &m); err != nil {
		return nil, errors.New("credentials must be a JSON object of strings")
	}
	return m, nil
}
