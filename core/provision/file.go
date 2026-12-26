// Package provision is the client side of `nebula provision`: it reads a declarative file and makes a running server
// match it using only the public /v1 API (so the server's authentication, scopes, validation and audit apply unchanged).
// It never sends or prints a literal secret that came from the file: credentials are references to environment
// variables or files that are resolved at apply time.
package provision

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"slices"
	"strings"

	"gopkg.in/yaml.v3"
)

// Policies an extension can be provisioned with.
var Policies = []string{"blocked", "opt-in", "default-on", "required"}

const allRequested = "all-requested"

// File is the provisioning document.
type File struct {
	Version     int          `yaml:"version"`
	Extensions  []Extension  `yaml:"extensions"`
	Datasources []Datasource `yaml:"datasources"`
}

// Extension asks for one extension to be installed, approved and given a policy.
type Extension struct {
	ID               string `yaml:"id"`
	Version          string `yaml:"version"`
	Policy           string `yaml:"policy"`
	GrantPermissions Grants `yaml:"grantPermissions"`
	AllowUnsigned    bool   `yaml:"allowUnsigned"`
}

// Grants is either an explicit list or the word all-requested (which also needs --allow-all-requested on the command line).
type Grants struct {
	All  bool
	List []string
}

func (g *Grants) UnmarshalYAML(n *yaml.Node) error {
	switch n.Kind {
	case yaml.ScalarNode:
		if n.Value == allRequested {
			g.All = true
			return nil
		}
		return fmt.Errorf("line %d: grantPermissions must be a list of permissions or %q", n.Line, allRequested)
	case yaml.SequenceNode:
		return n.Decode(&g.List)
	}
	return fmt.Errorf("line %d: grantPermissions must be a list of permissions or %q", n.Line, allRequested)
}

// Datasource is a data source identified by its name.
type Datasource struct {
	Name      string         `yaml:"name"`
	Type      string         `yaml:"type"`
	Config    map[string]any `yaml:"config"`
	SecretRef map[string]Ref `yaml:"secretRef"`
	Default   bool           `yaml:"default"`
}

// Ref points at a secret value without containing it.
type Ref struct {
	Env  string `yaml:"env"`
	File string `yaml:"file"`
}

func (r *Ref) UnmarshalYAML(n *yaml.Node) error {
	if n.Kind != yaml.MappingNode {
		return fmt.Errorf("line %d: a secretRef value must be {env: NAME} or {file: /path}; literal secrets are not allowed in provisioning files", n.Line)
	}
	type plain Ref
	var p plain
	if err := n.Decode(&p); err != nil {
		return err
	}
	if (p.Env == "") == (p.File == "") {
		return fmt.Errorf("line %d: a secretRef needs exactly one of env or file", n.Line)
	}
	*r = Ref(p)
	return nil
}

// Resolve reads the referenced secret. The value is never part of an error message.
func (r Ref) Resolve() (string, error) {
	if r.Env != "" {
		v, ok := os.LookupEnv(r.Env)
		if !ok || v == "" {
			return "", fmt.Errorf("environment variable %s is not set", r.Env)
		}
		return v, nil
	}
	b, err := os.ReadFile(r.File)
	if err != nil {
		var pe *os.PathError
		if errors.As(err, &pe) {
			err = pe.Err
		}
		return "", fmt.Errorf("cannot read secret file %s: %v", r.File, err)
	}
	v := strings.TrimRight(string(b), "\r\n")
	if v == "" {
		return "", fmt.Errorf("secret file %s is empty", r.File)
	}
	return v, nil
}

func (r Ref) String() string {
	if r.Env != "" {
		return "env:" + r.Env
	}
	return "file:" + r.File
}

// Load parses and validates a provisioning file.
func Load(path string) (*File, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	return Parse(b)
}

// Parse parses and validates provisioning YAML (or JSON). Unknown fields are errors so typos do not silently do nothing.
func Parse(b []byte) (*File, error) {
	dec := yaml.NewDecoder(bytes.NewReader(b))
	dec.KnownFields(true)
	var f File
	if err := dec.Decode(&f); err != nil {
		if errors.Is(err, io.EOF) {
			return nil, errors.New("the provisioning file is empty")
		}
		return nil, err
	}
	if f.Version != 1 {
		return nil, fmt.Errorf("version must be 1 (got %d)", f.Version)
	}
	seen := map[string]bool{}
	for i := range f.Extensions {
		e := &f.Extensions[i]
		if e.ID == "" {
			return nil, fmt.Errorf("extensions[%d]: id is required", i)
		}
		if seen[e.ID] {
			return nil, fmt.Errorf("extensions: %s is listed twice", e.ID)
		}
		seen[e.ID] = true
		if e.Policy == "" {
			e.Policy = "opt-in"
		}
		if !slices.Contains(Policies, e.Policy) {
			return nil, fmt.Errorf("extension %s: policy %q is not one of %s", e.ID, e.Policy, strings.Join(Policies, ", "))
		}
	}
	names := map[string]bool{}
	for i, d := range f.Datasources {
		if d.Name == "" || d.Type == "" {
			return nil, fmt.Errorf("datasources[%d]: name and type are required", i)
		}
		if names[d.Name] {
			return nil, fmt.Errorf("datasources: %s is listed twice", d.Name)
		}
		names[d.Name] = true
	}
	return &f, nil
}
