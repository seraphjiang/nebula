package accessapi

import (
	"context"
	"sort"

	"nebula.dev/nebula/core/server/authz"
	"nebula.dev/nebula/core/server/httpapi"
)

// typesHandler serves listAccessTypes: the registered resource types with their actions and sharing limits. Catalog data about the
// server's own configuration, nothing about any object; any credential with the read scope may ask (the groups, roles and bindings
// handlers are in core/server/auth, next to the stores they change).
func typesHandler(eng *authz.Engine) httpapi.Handler {
	type out struct {
		Name    string   `json:"name"`
		Title   string   `json:"title"`
		Actions []string `json:"actions"`
		Sharing struct {
			Everyone string `json:"everyone"`
			Groups   bool   `json:"groups"`
			Users    bool   `json:"users"`
		} `json:"sharing"`
	}
	return func(context.Context, *httpapi.Request) (any, error) {
		res := []out{}
		names := eng.Types().Types()
		sort.Strings(names)
		for _, n := range names {
			td, _ := eng.Types().Get(n)
			o := out{Name: td.Name, Title: td.Title, Actions: td.AllActions()}
			o.Sharing.Everyone, o.Sharing.Groups, o.Sharing.Users = td.Sharing.Everyone, td.Sharing.Groups, td.Sharing.Users
			res = append(res, o)
		}
		return map[string]any{"items": res}, nil
	}
}
