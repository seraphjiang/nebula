package datasource

import (
	"context"
	"encoding/json"
	"errors"

	"nebula.dev/nebula/core/server/apierr"
	"nebula.dev/nebula/core/server/tenant"
)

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

// ErrAmbiguousRef is returned by ResolveRef when a reference is the id of one data source and the name of another.
var ErrAmbiguousRef = errors.New("datasource: the reference is the id of one data source and the name of another")

// ResolveRef turns a reference (an id, or a name the way the Alerting page saves it) into the id of a data source of the caller's workspace, with one lookup on
// the two unique indexes (tenant, id) and (tenant, name). It returns "" with a nil error when nothing matches, ErrAmbiguousRef when the reference is
// the id of one data source and the name of another (neither is chosen), and any other error for a failed lookup, so "not found" is never confused with
// "could not look". It does not apply the caller's allowlist: the caller decides access on the id it gets back (R116-02, R116-03).
func (s *Service) ResolveRef(ctx context.Context, ref string) (string, error) {
	tn, err := tenant.ID(ctx)
	if err != nil {
		return "", apierr.Unauthorized("missing or invalid credentials")
	}
	rows, err := s.db.QueryContext(ctx, `SELECT id FROM datasources WHERE tenant = ? AND (id = ? OR name = ?) LIMIT 3`, tn, ref, ref)
	if err != nil {
		return "", err
	}
	defer rows.Close()
	var ids []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return "", err
		}
		ids = append(ids, id)
	}
	if err := rows.Err(); err != nil {
		return "", err
	}
	switch len(ids) {
	case 0:
		return "", nil
	case 1:
		return ids[0], nil
	}
	return "", ErrAmbiguousRef
}
