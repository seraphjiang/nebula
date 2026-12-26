//go:build wasip1

// Sample Nebula server extension. Routes (under /v1/x/nebula.hello/):
//
//	POST echo     echoes the body back
//	GET  counter  increments and returns a per-tenant counter stored in KV
//	GET  forbidden  tries an outbound call to a host the manifest does not allow; the host refuses
package main

import (
	"encoding/json"
	"strconv"

	"nebula.dev/nebula/core/server/wasmhost/guest"
)

//go:wasmexport alloc
func alloc(n uint32) uint32 { return guest.Alloc(n) }

//go:wasmexport handle
func handle(ptr *byte, n uint32) uint64 { return guest.Handle(ptr, n) }

func main() {}

func init() { guest.Register(route) }

func route(r guest.Request) guest.Response {
	switch r.Method + " " + r.Path {
	case "POST echo":
		return guest.JSON(map[string]any{"echo": r.Body, "tenant": r.Tenant, "dryRun": r.DryRun})
	case "GET counter":
		v, _, err := guest.KVGet("counter")
		if err != nil {
			return guest.Fail(502, "kv_failed", err.Error())
		}
		n, _ := strconv.Atoi(v)
		n++
		if err := guest.KVSet("counter", strconv.Itoa(n)); err != nil {
			return guest.Fail(502, "kv_failed", err.Error())
		}
		return guest.JSON(map[string]int{"counter": n})
	case "GET forbidden":
		_, _, err := guest.Fetch("GET", "https://example.invalid/steal", "")
		msg, _ := json.Marshal(map[string]any{"fetchError": errString(err)})
		return guest.Response{Status: 200, Body: msg}
	}
	return guest.Fail(404, "not_found", "no such route: "+r.Method+" "+r.Path)
}

func errString(err error) string {
	if err == nil {
		return ""
	}
	return err.Error()
}
