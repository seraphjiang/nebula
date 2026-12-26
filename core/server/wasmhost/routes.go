package wasmhost

import (
	"context"
	"encoding/json"
	"net/http"

	"nebula.dev/nebula/core/server/apierr"
	"nebula.dev/nebula/core/server/httpapi"
)

// Module returns the httpapi module serving /v1/x/{extId}/{path}. Scopes come from the spec: GET needs read,
// everything else admin. The extension runs in the caller's tenant instance with only its manifest permissions.
// Extensions are exposed to MCP only through manifest contributes.mcpTools (not wired here yet), never by this
// generic route.
func (h *Host) Module() httpapi.Module {
	handlers := map[string]httpapi.Handler{}
	for op, method := range map[string]string{
		"callExtensionGet": http.MethodGet, "callExtensionPost": http.MethodPost,
		"callExtensionPut": http.MethodPut, "callExtensionDelete": http.MethodDelete,
	} {
		handlers[op] = h.handler(method)
	}
	return httpapi.Module{Name: "wasmhost", Handlers: handlers}
}

func (h *Host) handler(method string) httpapi.Handler {
	return func(ctx context.Context, r *httpapi.Request) (any, error) {
		ext, ok := h.Get(r.Path["extId"])
		if !ok {
			return nil, apierr.NotFound("no server extension "+r.Path["extId"], "Only extensions with a manifest 'server' entry have routes.")
		}
		if h.opt.Enabled != nil {
			on, err := h.opt.Enabled(ctx, ext.id)
			if err != nil {
				return nil, err
			}
			if !on {
				return nil, apierr.NotFound("no server extension "+r.Path["extId"], "Only extensions with a manifest 'server' entry have routes.")
			}
		}
		gr, err := ext.Call(ctx, GuestRequest{Method: method, Path: r.Path["path"], Query: r.Query, Body: r.Body,
			DryRun: r.DryRun, IdempotencyKey: r.IdempotencyKey})
		if err != nil {
			return nil, err
		}
		if gr.Status >= 400 {
			ge := gr.Error
			if ge == nil {
				ge = &GuestError{Code: "extension_error", Message: "the extension reported an error"}
			}
			if gr.Status < 400 || gr.Status > 599 || gr.Status >= 500 && gr.Status != 503 {
				// guest 5xx is the extension's fault, not ours: report it as a bad gateway
				return nil, apierr.New(http.StatusBadGateway, "extension_error", trunc(ge.Message), trunc(ge.Hint))
			}
			return nil, apierr.New(gr.Status, trunc(ge.Code), trunc(ge.Message), trunc(ge.Hint))
		}
		if len(gr.Body) == 0 {
			return map[string]any{}, nil
		}
		return json.RawMessage(gr.Body), nil
	}
}

func trunc(s string) string {
	if len(s) > 512 {
		return s[:512]
	}
	return s
}
