package migrate

import (
	"fmt"
	"regexp"
	"sort"
	"sync"
)

var idRe = regexp.MustCompile(`^[a-z][a-z0-9-]{0,62}$`)

// Registry holds the contributions to the four migration extension points. Built in reference implementations
// register from init() in their own package; extensions contribute through the generic extension point mechanism
// (owner = extension id). Owners may replace their own entries (reload) but never another owner's.
type Registry struct {
	mu          sync.RWMutex
	sources     map[string]SourceType
	sinks       map[string]SinkType
	translators map[string]entry[Translator]
	importers   map[string]entry[DashboardImporter]
}

type entry[T any] struct {
	owner string
	v     T
}

// Default is the process wide registry.
var Default = NewRegistry()

// NewRegistry returns an empty registry.
func NewRegistry() *Registry {
	return &Registry{sources: map[string]SourceType{}, sinks: map[string]SinkType{},
		translators: map[string]entry[Translator]{}, importers: map[string]entry[DashboardImporter]{}}
}

func checkOwner(kind, id, existing, owner string) error {
	if existing != "" && existing != owner {
		return fmt.Errorf("migration %s %q is already provided by %s", kind, id, existing)
	}
	return nil
}

// RegisterSource adds or (for the same owner) replaces a source type.
func (r *Registry) RegisterSource(t SourceType) error {
	d := t.Descriptor
	if !idRe.MatchString(d.ID) || d.Label == "" || t.New == nil || d.Owner == "" || len(d.Signals) == 0 {
		return fmt.Errorf("invalid source type %q: needs id (a-z0-9-), label, owner, signals and a factory", d.ID)
	}
	for _, s := range d.Signals {
		if !s.Valid() {
			return fmt.Errorf("source type %q: unknown signal %q", d.ID, s)
		}
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if old, ok := r.sources[d.ID]; ok {
		if err := checkOwner("source", d.ID, old.Descriptor.Owner, d.Owner); err != nil {
			return err
		}
	}
	r.sources[d.ID] = t
	return nil
}

// RegisterSink adds or (for the same owner) replaces a sink type.
func (r *Registry) RegisterSink(t SinkType) error {
	d := t.Descriptor
	if !idRe.MatchString(d.ID) || d.Label == "" || t.New == nil || d.Owner == "" || len(d.Signals) == 0 {
		return fmt.Errorf("invalid sink type %q: needs id (a-z0-9-), label, owner, signals and a factory", d.ID)
	}
	for _, s := range d.Signals {
		if !s.Valid() {
			return fmt.Errorf("sink type %q: unknown signal %q", d.ID, s)
		}
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if old, ok := r.sinks[d.ID]; ok {
		if err := checkOwner("sink", d.ID, old.Descriptor.Owner, d.Owner); err != nil {
			return err
		}
	}
	r.sinks[d.ID] = t
	return nil
}

// RegisterTranslator adds or (for the same owner) replaces a translator, keyed by its Info().ID.
func (r *Registry) RegisterTranslator(owner string, t Translator) error {
	i := t.Info()
	if !idRe.MatchString(i.ID) || i.From == "" || i.To == "" || owner == "" {
		return fmt.Errorf("invalid translator %q: needs id, from, to and owner", i.ID)
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if old, ok := r.translators[i.ID]; ok {
		if err := checkOwner("translator", i.ID, old.owner, owner); err != nil {
			return err
		}
	}
	r.translators[i.ID] = entry[Translator]{owner, t}
	return nil
}

// RegisterImporter adds or (for the same owner) replaces a dashboard importer, keyed by its Info().ID.
func (r *Registry) RegisterImporter(owner string, im DashboardImporter) error {
	i := im.Info()
	if !idRe.MatchString(i.ID) || i.Format == "" || owner == "" {
		return fmt.Errorf("invalid dashboard importer %q: needs id, format and owner", i.ID)
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if old, ok := r.importers[i.ID]; ok {
		if err := checkOwner("dashboard importer", i.ID, old.owner, owner); err != nil {
			return err
		}
	}
	r.importers[i.ID] = entry[DashboardImporter]{owner, im}
	return nil
}

// Allow filters lookups by owner (per tenant enablement). A nil Allow allows every owner.
type Allow func(owner string) bool

func (a Allow) ok(owner string) bool { return a == nil || a(owner) }

// Source looks up a source type.
func (r *Registry) Source(id string, a Allow) (SourceType, bool) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	t, ok := r.sources[id]
	return t, ok && a.ok(t.Descriptor.Owner)
}

// Sink looks up a sink type.
func (r *Registry) Sink(id string, a Allow) (SinkType, bool) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	t, ok := r.sinks[id]
	return t, ok && a.ok(t.Descriptor.Owner)
}

// Sources lists the source descriptors sorted by id.
func (r *Registry) Sources(a Allow) []Descriptor {
	r.mu.RLock()
	defer r.mu.RUnlock()
	var out []Descriptor
	for _, t := range r.sources {
		if a.ok(t.Descriptor.Owner) {
			out = append(out, t.Descriptor)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out
}

// Sinks lists the sink descriptors sorted by id.
func (r *Registry) Sinks(a Allow) []Descriptor {
	r.mu.RLock()
	defer r.mu.RUnlock()
	var out []Descriptor
	for _, t := range r.sinks {
		if a.ok(t.Descriptor.Owner) {
			out = append(out, t.Descriptor)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out
}

// Translator finds a translator for a language pair (the first by id when several exist).
func (r *Registry) Translator(from, to string, a Allow) (Translator, bool) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	ids := make([]string, 0, len(r.translators))
	for id := range r.translators {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	for _, id := range ids {
		e := r.translators[id]
		if i := e.v.Info(); i.From == from && i.To == to && a.ok(e.owner) {
			return e.v, true
		}
	}
	return nil, false
}

// Importer finds a dashboard importer by id.
func (r *Registry) Importer(id string, a Allow) (DashboardImporter, bool) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	e, ok := r.importers[id]
	return e.v, ok && a.ok(e.owner)
}

// Importers lists the importers' info sorted by id.
func (r *Registry) Importers(a Allow) []ImporterInfo {
	r.mu.RLock()
	defer r.mu.RUnlock()
	var out []ImporterInfo
	for _, e := range r.importers {
		if a.ok(e.owner) {
			out = append(out, e.v.Info())
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out
}

// Translators lists the translators' info sorted by id.
func (r *Registry) Translators(a Allow) []TranslatorInfo {
	r.mu.RLock()
	defer r.mu.RUnlock()
	var out []TranslatorInfo
	for _, e := range r.translators {
		if a.ok(e.owner) {
			out = append(out, e.v.Info())
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out
}
