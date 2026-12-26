// Package wasmhost runs sandboxed server-side extensions (WebAssembly, WASI preview1) on wazero.
//
// # Guest ABI (version 1)
//
// A guest is a WASI reactor (Go: GOOS=wasip1 GOARCH=wasm go build -buildmode=c-shared). The host calls the
// reactor's "_initialize" once per instance. Guests export:
//
//	memory                                    linear memory
//	alloc(size i32) i32                       returns a pointer to size bytes the host may write into;
//	                                          the guest keeps them alive until the next handle call returns
//	handle(ptr i32, len i32) i64              request JSON at ptr/len; returns (respPtr<<32 | respLen)
//
// Guests import module "nebula":
//
//	host_call(ptr i32, len i32) i32           run a capability-gated host operation (HostRequest JSON);
//	                                          returns the length of the HostResponse JSON, now pending
//	host_read(ptr i32, cap i32) i32           copy the pending response into guest memory (cap must be
//	                                          >= the length); returns bytes copied, or -1
//
// WASI preview1 gives stdio only: stdout and stderr go to the host log (size capped), stdin is empty,
// there is no filesystem, no environment, no arguments and no sockets. All other effects go through host_call.
//
// # Envelopes
//
// Request (host to guest handle):
//
//	{"v":1,"method":"GET","path":"echo","query":{"a":["1"]},"body":<json|null>,"tenant":"t1",
//	 "dryRun":false,"idempotencyKey":""}
//
// Response (guest to host):
//
//	{"status":200,"body":<json>}                         status < 400
//	{"status":404,"error":{"code":"not_found","message":"...","hint":"..."}}
//
// Host call request: {"op":"kv.get","args":{...}}. Response: {"ok":true,"result":<json>} or
// {"ok":false,"error":{"code":"permission_denied","message":"..."}}.
//
// Operations and the manifest permission each needs (permission checks are done by the host from the
// manifest, never from guest input; the tenant is the caller's tenant, never an argument):
//
//	log                {"level":"info","msg":"..."}                       none
//	kv.get             {"key"}            -> {"found":bool,"value":str}   kv
//	kv.set             {"key","value"}                                    kv
//	kv.delete          {"key"}                                            kv
//	kv.list            {"prefix"}         -> {"keys":[...]}               kv
//	http.fetch         {"method","url","headers","body"} -> {"status","headers","body"}   http:<host>[:port]
//	datasource.query   {"id","query","maxRows"} -> {"frames":[...]}       datasource:<id>
//	events.publish     {"topic","payload"}                                events:<topic>
package wasmhost

import "encoding/json"

// ABIVersion is the value of "v" in the request envelope.
const ABIVersion = 1

// GuestRequest is the envelope passed to the guest's handle export.
type GuestRequest struct {
	V              int                 `json:"v"`
	Method         string              `json:"method"`
	Path           string              `json:"path"`
	Query          map[string][]string `json:"query,omitempty"`
	Body           json.RawMessage     `json:"body"`
	Tenant         string              `json:"tenant"`
	DryRun         bool                `json:"dryRun,omitempty"`
	IdempotencyKey string              `json:"idempotencyKey,omitempty"`
}

// GuestError is a guest-reported error, mapped to the public error shape.
type GuestError struct {
	Code    string `json:"code"`
	Message string `json:"message"`
	Hint    string `json:"hint,omitempty"`
}

// GuestResponse is what the guest's handle returns.
type GuestResponse struct {
	Status int             `json:"status"`
	Body   json.RawMessage `json:"body,omitempty"`
	Error  *GuestError     `json:"error,omitempty"`
}

// HostRequest is a guest-initiated capability call.
type HostRequest struct {
	Op   string          `json:"op"`
	Args json.RawMessage `json:"args,omitempty"`
}

// HostResponse is the result of a HostRequest.
type HostResponse struct {
	OK     bool            `json:"ok"`
	Result json.RawMessage `json:"result,omitempty"`
	Error  *GuestError     `json:"error,omitempty"`
}
