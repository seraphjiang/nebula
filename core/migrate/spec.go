package migrate

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"sort"
	"strings"
	"time"

	"github.com/santhosh-tekuri/jsonschema/v6"
	"gopkg.in/yaml.v3"
	"nebula.dev/nebula/core/schemasafe"
)

// Job is a migration job file (docs/MIGRATION.md, section 5).
type Job struct {
	Version   int           `yaml:"version" json:"version"`
	Name      string        `yaml:"name" json:"name"`
	Source    Endpoint      `yaml:"source" json:"source"`
	Sink      Endpoint      `yaml:"sink" json:"sink"`
	Selection SelectionSpec `yaml:"selection" json:"selection"`
	Mapping   Mapping       `yaml:"mapping" json:"mapping"`
	Run       RunSpec       `yaml:"run" json:"run"`
	// Origin says who wrote the job. The zero value is the restrictive one: only the operator CLI (ParseJob,
	// LoadJob) produces OperatorOrigin. A job built by the server from a tenant or an API call keeps OriginTenant.
	Origin Origin `yaml:"-" json:"-"`
}

// Origin of a job.
type Origin int

const (
	// OriginTenant is a job that came from a tenant or the API (R21-01): no env or file secret references, no checkpoint
	// path of its own. Credentials come only from the host (Endpoint.Resolved, taken from the vault).
	OriginTenant Origin = iota
	// OriginOperator is a job file read by the operator's CLI.
	OriginOperator
)

// CheckOrigin enforces R21-01: an env or file SecretRef is an arbitrary read primitive (any environment variable or
// readable file becomes a credential sent to a host the job names), and a checkpoint path is an arbitrary write
// location. Both are refused unless the job comes from the operator CLI.
func (j *Job) CheckOrigin() error {
	if j.Origin == OriginOperator {
		return nil
	}
	for _, ep := range []struct {
		name string
		e    Endpoint
	}{{"source", j.Source}, {"sink", j.Sink}} {
		if len(ep.e.Secrets) > 0 {
			return fmt.Errorf("job: %s.secrets (env or file references) are only allowed in operator job files; use a datasource or a stored credential", ep.name)
		}
	}
	if j.Run.Checkpoint != "" {
		return fmt.Errorf("job: run.checkpoint is only allowed in operator job files; the server owns checkpoint files")
	}
	return nil
}

// Endpoint is the source or the sink of a job.
type Endpoint struct {
	Type   string         `yaml:"type" json:"type"`
	Config map[string]any `yaml:"config" json:"config"`
	// Secrets maps a credential name to where its value comes from. Literal values are not possible.
	Secrets              map[string]SecretRef `yaml:"secrets" json:"secrets,omitempty"`
	AllowedAddressRanges []string             `yaml:"allowedAddressRanges" json:"allowedAddressRanges,omitempty"`
	// Mapping is source specific mapping configuration (tables, indices, fields), passed in Selection.Options["mapping"].
	Mapping map[string]any `yaml:"mapping" json:"mapping,omitempty"`
	// Resolved holds credentials the host looked up itself (the vault of a datasource). Never read from a file or
	// the API request, never serialised.
	Resolved map[string]string `yaml:"-" json:"-"`
}

// SecretRef names an environment variable or a file holding a secret.
type SecretRef struct {
	Env  string `yaml:"env" json:"env,omitempty"`
	File string `yaml:"file" json:"file,omitempty"`
}

// SelectionSpec is the selection part of a job file.
type SelectionSpec struct {
	Names          []string       `yaml:"names" json:"names,omitempty"`
	Exclude        []string       `yaml:"exclude" json:"exclude,omitempty"`
	From           string         `yaml:"from" json:"from,omitempty"`
	To             string         `yaml:"to" json:"to,omitempty"`
	Filter         string         `yaml:"filter" json:"filter,omitempty"`
	FilterLanguage string         `yaml:"filterLanguage" json:"filterLanguage,omitempty"` // translated to the source's language when different
	Options        map[string]any `yaml:"options" json:"options,omitempty"`
}

// Mapping holds the engine level overrides applied to every record.
type Mapping struct {
	Resource        map[string]string `yaml:"resource" json:"resource,omitempty"`
	AttributeRename map[string]string `yaml:"attributeRename" json:"attributeRename,omitempty"`
	DropAttributes  []string          `yaml:"dropAttributes" json:"dropAttributes,omitempty"`
}

// RunSpec controls execution.
type RunSpec struct {
	Window           Duration `yaml:"window" json:"window"`
	Concurrency      int      `yaml:"concurrency" json:"concurrency"`
	BatchSize        int      `yaml:"batchSize" json:"batchSize"`
	RecordsPerSecond int      `yaml:"recordsPerSecond" json:"recordsPerSecond"`
	Retries          int      `yaml:"retries" json:"retries"`
	Checkpoint       string   `yaml:"checkpoint" json:"checkpoint"`
	Step             Duration `yaml:"step" json:"step,omitempty"` // metric sources: sampling step, passed as option "step"
}

// Duration is a time.Duration that parses from "90s", "1h".
type Duration time.Duration

// UnmarshalYAML parses a duration string.
func (d *Duration) UnmarshalYAML(n *yaml.Node) error {
	var s string
	if err := n.Decode(&s); err != nil {
		return err
	}
	if s == "" {
		return nil
	}
	v, err := time.ParseDuration(s)
	if err != nil {
		return fmt.Errorf("invalid duration %q", s)
	}
	*d = Duration(v)
	return nil
}

// MarshalJSON writes the duration as a string.
func (d Duration) MarshalJSON() ([]byte, error) { return json.Marshal(time.Duration(d).String()) }

// D returns the time.Duration.
func (d Duration) D() time.Duration { return time.Duration(d) }

// ParseJob decodes an operator job file strictly (unknown keys are errors), applies defaults and validates it.
func ParseJob(b []byte) (*Job, error) {
	var j Job
	dec := yaml.NewDecoder(bytes.NewReader(b))
	dec.KnownFields(true)
	if err := dec.Decode(&j); err != nil {
		return nil, fmt.Errorf("job file: %w", err)
	}
	if j.Version == 0 {
		j.Version = 1
	}
	if j.Run.Window == 0 {
		j.Run.Window = Duration(time.Hour)
	}
	if j.Run.Concurrency <= 0 {
		j.Run.Concurrency = 4
	}
	if j.Run.BatchSize <= 0 {
		j.Run.BatchSize = 2000
	}
	if j.Run.Retries < 0 {
		j.Run.Retries = 0
	} else if j.Run.Retries == 0 {
		j.Run.Retries = 3
	}
	j.Origin = OriginOperator // a file given to the CLI is the operator's
	if err := j.Validate(); err != nil {
		return nil, err
	}
	return &j, nil
}

// LoadJob reads and parses an operator job file.
func LoadJob(path string) (*Job, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	return ParseJob(b)
}

var secretKeys = []string{"password", "passwd", "token", "secret", "apikey", "api_key", "authorization", "privatekey"}

// Validate checks the job without touching the network.
func (j *Job) Validate() error {
	if j.Version != 1 {
		return fmt.Errorf("job file: version %d is not supported (use 1)", j.Version)
	}
	if j.Source.Type == "" || j.Sink.Type == "" {
		return fmt.Errorf("job file: source.type and sink.type are required")
	}
	for _, ep := range []struct {
		name string
		e    Endpoint
	}{{"source", j.Source}, {"sink", j.Sink}} {
		if k := literalSecret(ep.e.Config); k != "" {
			return fmt.Errorf("job file: %s.config.%s looks like a literal secret; use %s.secrets with env or file", ep.name, k, ep.name)
		}
		for n, r := range ep.e.Secrets {
			if (r.Env == "") == (r.File == "") {
				return fmt.Errorf("job file: %s.secrets.%s needs exactly one of env or file", ep.name, n)
			}
		}
	}
	if _, _, err := j.Range(time.Now()); err != nil {
		return err
	}
	if j.Run.Window.D() < time.Second {
		return fmt.Errorf("job file: run.window must be at least 1s")
	}
	if j.Run.Concurrency > 64 {
		return fmt.Errorf("job file: run.concurrency is limited to 64")
	}
	return nil
}

func literalSecret(m map[string]any) string {
	for k, v := range m {
		lk := strings.ToLower(strings.ReplaceAll(k, "-", ""))
		for _, s := range secretKeys {
			if lk == s || strings.HasSuffix(lk, s) {
				if str, ok := v.(string); ok && str != "" {
					return k
				}
			}
		}
		if sub, ok := v.(map[string]any); ok {
			if r := literalSecret(sub); r != "" {
				return k + "." + r
			}
		}
	}
	return ""
}

// Range resolves selection.from and to against now; both are optional (zero time).
func (j *Job) Range(now time.Time) (from, to time.Time, err error) {
	p := func(s string) (time.Time, error) {
		s = strings.TrimSpace(s)
		switch {
		case s == "":
			return time.Time{}, nil
		case s == "now":
			return now.UTC(), nil
		case strings.HasPrefix(s, "-"):
			d, err := time.ParseDuration(s)
			if err != nil {
				return time.Time{}, fmt.Errorf("selection time %q: %w", s, err)
			}
			return now.Add(d).UTC(), nil
		}
		return ParseTime(s)
	}
	if from, err = p(j.Selection.From); err != nil {
		return
	}
	if to, err = p(j.Selection.To); err != nil {
		return
	}
	if !from.IsZero() && !to.IsZero() && !from.Before(to) {
		err = fmt.Errorf("selection.from must be before selection.to")
	}
	return
}

// Fingerprint identifies the job for checkpoints: a hash of everything that changes what is moved. Secret
// references are included by name only, never values; run settings that do not change the data (concurrency, rate)
// are not.
func (j *Job) Fingerprint(from, to time.Time) string {
	type fp struct {
		Source, Sink Endpoint
		Sel          SelectionSpec
		Map          Mapping
		Window, Step Duration
		From, To     time.Time
	}
	b, _ := json.Marshal(fp{j.Source, j.Sink, j.Selection, j.Mapping, j.Run.Window, j.Run.Step, from, to})
	h := sha256.Sum256(b)
	return hex.EncodeToString(h[:])[:16]
}

// ValidateConfig checks config against a JSON Schema (an empty schema accepts anything).
func ValidateConfig(schema json.RawMessage, cfg map[string]any) error {
	if len(bytes.TrimSpace(schema)) == 0 {
		return nil
	}
	doc, err := jsonschema.UnmarshalJSON(bytes.NewReader(schema))
	if err != nil {
		return fmt.Errorf("config schema: %w", err)
	}
	c := schemasafe.NewCompiler()
	if err := c.AddResource("mem://cfg", doc); err != nil {
		return err
	}
	s, err := c.Compile("mem://cfg")
	if err != nil {
		return fmt.Errorf("config schema: %w", err)
	}
	b, _ := json.Marshal(cfg)
	inst, err := jsonschema.UnmarshalJSON(bytes.NewReader(b))
	if err != nil {
		return err
	}
	if err := s.Validate(inst); err != nil {
		return fmt.Errorf("config: %w", err)
	}
	return nil
}

func sortedKeys[V any](m map[string]V) []string {
	k := make([]string, 0, len(m))
	for x := range m {
		k = append(k, x)
	}
	sort.Strings(k)
	return k
}
