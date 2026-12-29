package extdeps

import (
	"context"
	"sort"
)

// AddSource registers a place extensions can be installed from. Offers of every source are always collected: the
// resolver reports ambiguous_source instead of letting registration order decide.
func (s *Service) AddSource(src Source) {
	s.mu.Lock()
	s.sources = append(s.sources, src)
	s.mu.Unlock()
}

// SetSourceProvider adds sources that depend on the caller (per tenant: their own registries and uploads).
func (s *Service) SetSourceProvider(f func(ctx context.Context) []Source) {
	s.mu.Lock()
	s.provider = f
	s.mu.Unlock()
}

// Offers asks the local catalog and every registered source. The result is ordered by trust (highest first),
// then source name, so output is deterministic; it is never "the first hit".
func (s *Service) Offers(ctx context.Context, id string) []Offer {
	out := s.LocalOffers(ctx, id)
	s.mu.RLock()
	src := append([]Source(nil), s.sources...)
	prov := s.provider
	s.mu.RUnlock()
	if prov != nil {
		src = append(src, prov(ctx)...)
	}
	for _, x := range src {
		if ctx.Err() != nil {
			break
		}
		for _, o := range x.Offers(ctx, id) {
			o.Source, o.Trust, o.Center = x.Name, x.Trust, x.Center // a source cannot claim a higher trust than it was registered with
			out = append(out, o)
		}
	}
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].Trust != out[j].Trust {
			return out[i].Trust > out[j].Trust
		}
		return out[i].Source < out[j].Source
	})
	return out
}
