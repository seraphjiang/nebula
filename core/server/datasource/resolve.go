package datasource

import "encoding/json"

import "context"

// Resolved is a datasource with its decrypted credentials, for in-process features that must write to a
// datasource (sample data). It never leaves the process: callers must not log it or return it from an API, and
// they must reach the target only through the SSRF guarded network client.
type Resolved struct {
	ID, Name, Type string
	Config         json.RawMessage
	Secrets        map[string]string
}

// Resolve loads a datasource of the caller's tenant (honouring a token's datasource allowlist and the type gate)
// together with its secrets from the vault.
func (s *Service) Resolve(ctx context.Context, id string) (*Resolved, error) {
	_, in, d, err := s.instance(ctx, id)
	if err != nil {
		return nil, err
	}
	return &Resolved{ID: d.ID, Name: d.Name, Type: d.Type, Config: in.Config, Secrets: in.Secrets}, nil
}
