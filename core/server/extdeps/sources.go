package extdeps

import (
	"context"

	"nebula.dev/nebula/core/server/manifest"
)

// AddSource registers another place installable manifests come from (the extension store adds its registries).
// Sources are asked in order after the local catalog.
func (s *Service) AddSource(f CandidateFunc) {
	s.mu.Lock()
	s.sources = append(s.sources, f)
	s.mu.Unlock()
}

// Candidate looks an installable manifest up in the local catalog, then in every registered source.
func (s *Service) Candidate(ctx context.Context, id string) (*manifest.Manifest, bool) {
	if m, ok := s.LocalCandidate(ctx, id); ok {
		return m, true
	}
	s.mu.RLock()
	src := append([]CandidateFunc(nil), s.sources...)
	s.mu.RUnlock()
	for _, f := range src {
		if m, ok := f(ctx, id); ok {
			return m, true
		}
	}
	return nil, false
}
