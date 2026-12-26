//go:build wasip1

// Package guest is the guest-side SDK for Nebula server extensions written in Go. Build with
//
//	GOOS=wasip1 GOARCH=wasm go build -buildmode=c-shared -o ext.wasm .
//
// and export the ABI from package main (wasmexport is only allowed there):
//
//	//go:wasmexport alloc
//	func alloc(n uint32) uint32 { return guest.Alloc(n) }
//	//go:wasmexport handle
//	func handle(ptr *byte, n uint32) uint64 { return guest.Handle(ptr, n) }
//	func main() {}
//
// See the ABI description in the wasmhost package documentation.
package guest

import (
	"encoding/json"
	"errors"
	"fmt"
	"unsafe"
)

//go:wasmimport nebula host_call
func hostCall(ptr unsafe.Pointer, n uint32) int32

//go:wasmimport nebula host_read
func hostRead(ptr unsafe.Pointer, c uint32) int32

// Request is the envelope the host passes to the handler.
type Request struct {
	V              int                 `json:"v"`
	Method         string              `json:"method"`
	Path           string              `json:"path"`
	Query          map[string][]string `json:"query"`
	Body           json.RawMessage     `json:"body"`
	Tenant         string              `json:"tenant"`
	DryRun         bool                `json:"dryRun"`
	IdempotencyKey string              `json:"idempotencyKey"`
}

type Error struct {
	Code    string `json:"code"`
	Message string `json:"message"`
	Hint    string `json:"hint,omitempty"`
}

func (e *Error) Error() string { return e.Code + ": " + e.Message }

// Response is what a handler returns. Status 0 means 200.
type Response struct {
	Status int             `json:"status"`
	Body   json.RawMessage `json:"body,omitempty"`
	Error  *Error          `json:"error,omitempty"`
}

// JSON builds a 200 response from any value.
func JSON(v any) Response {
	b, err := json.Marshal(v)
	if err != nil {
		return Fail(500, "encode_failed", err.Error())
	}
	return Response{Status: 200, Body: b}
}

func Fail(status int, code, msg string) Response {
	return Response{Status: status, Error: &Error{Code: code, Message: msg}}
}

var (
	handler func(Request) Response
	keep    []byte // request buffer, alive until the next call
	out     []byte // response buffer, alive until the next call
)

// Register sets the request handler. Call it from main or init.
func Register(h func(Request) Response) { handler = h }

// Alloc backs the exported "alloc".
func Alloc(n uint32) uint32 {
	keep = make([]byte, max(n, 1))
	return uint32(uintptr(unsafe.Pointer(&keep[0])))
}

// Handle backs the exported "handle". A panic in the handler becomes a 500, not a crash.
func Handle(ptr *byte, n uint32) (packed uint64) {
	in := unsafe.Slice(ptr, n)
	var resp Response
	func() {
		defer func() {
			if r := recover(); r != nil {
				resp = Fail(500, "guest_panic", fmt.Sprint(r))
			}
		}()
		var req Request
		if err := json.Unmarshal(in, &req); err != nil {
			resp = Fail(400, "bad_request", err.Error())
			return
		}
		if handler == nil {
			resp = Fail(500, "no_handler", "extension registered no handler")
			return
		}
		resp = handler(req)
	}()
	return Respond(resp)
}

// Respond serializes a response and returns the packed ptr/len for "handle".
func Respond(resp Response) uint64 {
	b, _ := json.Marshal(resp)
	return RespondRaw(b)
}

// RespondRaw returns raw bytes as the handle result (used by hostile test guests).
func RespondRaw(b []byte) uint64 {
	if len(b) == 0 {
		b = []byte{' '}
	}
	out = b
	return uint64(uint32(uintptr(unsafe.Pointer(&out[0]))))<<32 | uint64(len(out))
}

// Call performs a host operation and returns its result JSON. A host-side refusal is returned as *Error.
func Call(op string, args any) (json.RawMessage, error) {
	a, err := json.Marshal(args)
	if err != nil {
		return nil, err
	}
	req, _ := json.Marshal(struct {
		Op   string          `json:"op"`
		Args json.RawMessage `json:"args"`
	}{op, a})
	n := hostCall(unsafe.Pointer(&req[0]), uint32(len(req)))
	if n < 0 {
		return nil, errors.New("host_call failed")
	}
	buf := make([]byte, max(n, 1))
	if hostRead(unsafe.Pointer(&buf[0]), uint32(len(buf))) != n {
		return nil, errors.New("host_read failed")
	}
	var resp struct {
		OK     bool            `json:"ok"`
		Result json.RawMessage `json:"result"`
		Error  *Error          `json:"error"`
	}
	if err := json.Unmarshal(buf[:n], &resp); err != nil {
		return nil, err
	}
	if !resp.OK {
		if resp.Error == nil {
			return nil, errors.New("host error")
		}
		return nil, resp.Error
	}
	return resp.Result, nil
}

func KVGet(key string) (value string, found bool, err error) {
	r, err := Call("kv.get", map[string]string{"key": key})
	if err != nil {
		return "", false, err
	}
	var v struct {
		Found bool   `json:"found"`
		Value string `json:"value"`
	}
	err = json.Unmarshal(r, &v)
	return v.Value, v.Found, err
}

func KVSet(key, value string) error {
	_, err := Call("kv.set", map[string]string{"key": key, "value": value})
	return err
}

// Fetch performs an outbound HTTP request through the host (allowlisted by manifest http:<host>).
func Fetch(method, url, body string) (status int, respBody string, err error) {
	r, err := Call("http.fetch", map[string]any{"method": method, "url": url, "body": body})
	if err != nil {
		return 0, "", err
	}
	var v struct {
		Status int    `json:"status"`
		Body   string `json:"body"`
	}
	err = json.Unmarshal(r, &v)
	return v.Status, v.Body, err
}

func Log(level, msg string) { Call("log", map[string]string{"level": level, "msg": msg}) }
