package httpapi

import (
	"fmt"
	"net/http"
)

// Module is how a feature area plugs into the server without editing server.go or handlers.go.
// A module supplies handlers for spec operations it owns (by operationId), extra non-spec routes
// (login pages, OAuth callbacks, webhooks) and authenticators. Modules live in their own files and packages,
// so areas can be built in parallel without merge conflicts.
type Module struct {
	Name           string
	Handlers       map[string]Handler                    // operationId -> handler; must exist in api/openapi.yaml
	Routes         func(mux *http.ServeMux, base string) // optional routes outside the spec; base is the base path
	Authenticators []Authenticator                       // appended after the built-in ones
}

// applyModules merges module handlers into the server's handler table and mounts extra routes.
// Duplicate operation ids are a startup error: two areas must never own the same operation.
func (s *Server) applyModules() error {
	for _, m := range s.cfg.Modules {
		for id, h := range m.Handlers {
			if _, dup := s.handlers[id]; dup {
				return fmt.Errorf("module %q: operation %q already has a handler", m.Name, id)
			}
			s.handlers[id] = h
		}
		s.cfg.Auth = append(s.cfg.Auth, m.Authenticators...)
	}
	return nil
}

func (s *Server) mountModuleRoutes() {
	for _, m := range s.cfg.Modules {
		if m.Routes != nil {
			m.Routes(s.mux, s.cfg.BasePath)
		}
	}
}
