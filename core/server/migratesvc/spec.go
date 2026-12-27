package migratesvc

import (
	"bytes"
	"encoding/json"
	"fmt"
	"regexp"
	"strings"
	"time"

	"nebula.dev/nebula/core/migrate"
	"nebula.dev/nebula/core/server/apierr"
)

// Endpoint is the source or the sink of an API job. Exactly one of two forms:
//   - DatasourceID: an existing datasource of the tenant. Its config and its vault credential are resolved by the
//     server; the request never carries them.
//   - Type (+ Config, Credentials): a new connection. Credentials are written to the tenant vault at once and the
//     job keeps only the vault name. They are never returned, logged or audited.
//
// There is deliberately no field for env or file secret references and none for a checkpoint path (R21-01).
type Endpoint struct {
	DatasourceID string            `json:"datasourceId,omitempty"`
	Type         string            `json:"type,omitempty"`
	Config       map[string]any    `json:"config,omitempty"`
	Credentials  map[string]string `json:"credentials,omitempty"` // request only
	Mapping      map[string]any    `json:"mapping,omitempty"`
	// CredentialRef is the vault name of the stored credentials (response only, set by the server).
	CredentialRef string `json:"credentialRef,omitempty"`
	// DatasourceName and Label are display values filled by the server.
	DatasourceName string `json:"datasourceName,omitempty"`
}

// Scope selects what a job moves.
type Scope struct {
	Data       bool `json:"data"`
	Queries    bool `json:"queries"`
	Dashboards bool `json:"dashboards"`
}

// RunSettings are the tunables of a data run a tenant may set.
type RunSettings struct {
	Window           string `json:"window,omitempty"`
	Concurrency      int    `json:"concurrency,omitempty"`
	BatchSize        int    `json:"batchSize,omitempty"`
	RecordsPerSecond int    `json:"recordsPerSecond,omitempty"`
	Retries          int    `json:"retries,omitempty"`
	Step             string `json:"step,omitempty"`
}

// JobRequest is the body of create. Unknown fields (checkpoint, secrets, env) are refused by the strict decoder.
type JobRequest struct {
	Name      string                `json:"name"`
	Scope     Scope                 `json:"scope"`
	Source    Endpoint              `json:"source"`
	Sink      Endpoint              `json:"sink"`
	Selection migrate.SelectionSpec `json:"selection"`
	Mapping   migrate.Mapping       `json:"mapping"`
	Run       RunSettings           `json:"run"`
}

const (
	maxNameLen    = 120
	maxConcurrent = 8
	maxBatch      = 10000
	maxBodyBytes  = 8 << 20
)

var nameRe = regexp.MustCompile(`^[^\x00-\x1f]{1,120}$`)

// decodeStrict decodes JSON refusing unknown fields.
func decodeStrict[T any](b json.RawMessage) (T, error) {
	var v T
	if len(b) == 0 {
		return v, apierr.Validation("a JSON body is required", "")
	}
	dec := json.NewDecoder(bytes.NewReader(b))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&v); err != nil {
		return v, apierr.Validation("the request body does not match the schema: "+err.Error(), "Jobs reference datasources or stored credentials; env and file secret references and checkpoint paths are not accepted.")
	}
	return v, nil
}

// validate checks a request without touching anything.
func (r *JobRequest) validate() error {
	r.Name = strings.TrimSpace(r.Name)
	if !nameRe.MatchString(r.Name) {
		return apierr.Validation("name is required (1 to 120 characters)", "Give the migration a name people recognise, for example the system it comes from.")
	}
	if !r.Scope.Data && !r.Scope.Queries && !r.Scope.Dashboards {
		return apierr.Validation("scope selects nothing", "Choose data, queries, dashboards or a combination.")
	}
	if r.Scope.Data {
		for _, e := range []struct {
			n string
			e Endpoint
		}{{"source", r.Source}, {"sink", r.Sink}} {
			if (e.e.DatasourceID == "") == (e.e.Type == "") {
				return apierr.Validation(e.n+" needs either datasourceId or a new connection (type and config)", "Pick an existing data source or enter a new connection.")
			}
			if e.e.DatasourceID != "" && (len(e.e.Config) > 0 || len(e.e.Credentials) > 0) {
				return apierr.Validation(e.n+": datasourceId cannot be combined with config or credentials", "")
			}
			if e.e.CredentialRef != "" || e.e.DatasourceName != "" {
				return apierr.Validation(e.n+": credentialRef and datasourceName are set by the server", "")
			}
		}
		if r.Run.Concurrency < 0 || r.Run.Concurrency > maxConcurrent {
			return apierr.Validation(fmt.Sprintf("run.concurrency must be between 1 and %d", maxConcurrent), "")
		}
		if r.Run.BatchSize < 0 || r.Run.BatchSize > maxBatch {
			return apierr.Validation(fmt.Sprintf("run.batchSize must be at most %d", maxBatch), "")
		}
		if r.Run.RecordsPerSecond < 0 || r.Run.Retries < 0 || r.Run.Retries > 10 {
			return apierr.Validation("run.recordsPerSecond must not be negative and run.retries must be 0 to 10", "")
		}
		for _, d := range []string{r.Run.Window, r.Run.Step} {
			if d == "" {
				continue
			}
			if _, err := time.ParseDuration(d); err != nil {
				return apierr.Validation("invalid duration "+d, "Use a value like 30m or 1h.")
			}
		}
	} else if r.Source.DatasourceID != "" || r.Source.Type != "" || r.Sink.DatasourceID != "" || r.Sink.Type != "" {
		return apierr.Validation("source and sink are only used when the scope includes data", "")
	}
	return nil
}
