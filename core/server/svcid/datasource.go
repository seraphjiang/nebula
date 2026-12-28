package svcid

import (
	"encoding/json"
	"errors"
	"fmt"
	"slices"
)

// ErrNilDatasources is returned wherever a data source list is missing instead of explicitly empty (R72-08, S-098).
var ErrNilDatasources = errors.New("svcid: datasources must be given explicitly (an empty list means no data source, never all)")

// DatasourceSet is the typed data source list of a service identity and of every principal built from it. tenant.Principal says that a nil
// Datasources slice means every data source, so an intersection that came back as a nil slice would turn "no data sources" into
// "all". This type cannot be nil: its zero value is the empty set, every operation returns a set, and Slice (the one conversion, used
// where the Principal is built) returns a non nil slice, `[]string{}` for the empty set and `["*"]` for all.
type DatasourceSet struct {
	all bool
	ids []string // sorted, unique, never contains "*"
}

// NoDatasources is the empty set.
func NoDatasources() DatasourceSet { return DatasourceSet{} }

// AllDatasources is the wildcard set ("*"): allowed at open and standard only (checked where an identity is created or edited).
func AllDatasources() DatasourceSet { return DatasourceSet{all: true} }

// NewDatasourceSet builds a set from ids. "*" anywhere makes it the wildcard; a bad id is an error.
func NewDatasourceSet(ids ...string) (DatasourceSet, error) {
	d := DatasourceSet{}
	for _, id := range ids {
		switch {
		case id == "*":
			d.all = true
		case !datasrcRe.MatchString(id):
			return DatasourceSet{}, fmt.Errorf("bad data source id %q", id)
		case !slices.Contains(d.ids, id):
			d.ids = append(d.ids, id)
		}
	}
	slices.Sort(d.ids)
	if d.all {
		d.ids = nil
	}
	return d, nil
}

// ParseDatasources is the API and database entry: a missing or null list is ErrNilDatasources, an empty list is the empty set.
func ParseDatasources(ids *[]string) (DatasourceSet, error) {
	if ids == nil {
		return DatasourceSet{}, ErrNilDatasources
	}
	return NewDatasourceSet(*ids...)
}

// parseStored reads the database column: "null" or invalid JSON is an error (the record rejects null).
func parseStored(raw string) (DatasourceSet, error) {
	var ids *[]string
	if err := json.Unmarshal([]byte(raw), &ids); err != nil {
		return DatasourceSet{}, err
	}
	return ParseDatasources(ids)
}

// IsAll reports the wildcard.
func (d DatasourceSet) IsAll() bool { return d.all }

// IsEmpty reports the empty set.
func (d DatasourceSet) IsEmpty() bool { return !d.all && len(d.ids) == 0 }

// Slice converts to the form tenant.Principal.Datasources takes. It never returns nil.
func (d DatasourceSet) Slice() []string {
	if d.all {
		return []string{"*"}
	}
	return append([]string{}, d.ids...)
}

// Has reports whether the set allows the id.
func (d DatasourceSet) Has(id string) bool { return d.all || slices.Contains(d.ids, id) }

// Intersect returns what both sets allow. The result is never wider than either input; an empty result is the empty set.
func (d DatasourceSet) Intersect(o DatasourceSet) DatasourceSet {
	switch {
	case d.all:
		return o.clone()
	case o.all:
		return d.clone()
	}
	r := DatasourceSet{}
	for _, id := range d.ids {
		if slices.Contains(o.ids, id) {
			r.ids = append(r.ids, id)
		}
	}
	return r
}

// SubsetOf reports whether everything d allows, o allows too.
func (d DatasourceSet) SubsetOf(o DatasourceSet) bool {
	switch {
	case o.all, d.IsEmpty():
		return true
	case d.all:
		return false
	}
	for _, id := range d.ids {
		if !slices.Contains(o.ids, id) {
			return false
		}
	}
	return true
}

func (d DatasourceSet) clone() DatasourceSet {
	return DatasourceSet{all: d.all, ids: slices.Clone(d.ids)}
}

// MarshalJSON writes the list form (`[]` for the empty set, never null).
func (d DatasourceSet) MarshalJSON() ([]byte, error) { return json.Marshal(d.Slice()) }
