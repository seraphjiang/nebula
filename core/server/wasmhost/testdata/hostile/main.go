//go:build wasip1

// Hostile test guest: every route misbehaves in a different way. Only used by wasmhost tests.
package main

import (
	"encoding/json"
	"strings"

	"nebula.dev/nebula/core/server/wasmhost/guest"
)

//go:wasmexport alloc
func alloc(n uint32) uint32 { return guest.Alloc(n) }

var sink [][]byte

//go:wasmexport handle
func handle(ptr *byte, n uint32) uint64 {
	// Raw handle: no SDK recover, so panics and traps reach the host.
	var req guest.Request
	_ = json.Unmarshal(unsafeBytes(ptr, n), &req)
	switch req.Path {
	case "loop":
		x := 0
		for {
			x++
		}
	case "membomb":
		for {
			sink = append(sink, make([]byte, 8<<20))
			for i := range sink[len(sink)-1] {
				sink[len(sink)-1][i] = 1
			}
		}
	case "panic":
		panic("boom from guest")
	case "huge":
		return guest.RespondRaw([]byte(`{"status":200,"body":"` + strings.Repeat("a", 3<<20) + `"}`))
	case "garbage":
		return guest.RespondRaw([]byte("not json"))
	case "badptr":
		return uint64(0xfffffff0)<<32 | 100
	case "fetch":
		var a struct{ URL string }
		_ = json.Unmarshal(req.Body, &a)
		_, body, err := guest.Fetch("GET", a.URL, "")
		e := ""
		if err != nil {
			e = err.Error()
		}
		return guest.Respond(guest.JSON(map[string]string{"body": body, "err": e}))
	case "hostcall":
		var a struct {
			Op   string
			Args json.RawMessage
		}
		_ = json.Unmarshal(req.Body, &a)
		var args any
		_ = json.Unmarshal(a.Args, &args)
		r, err := guest.Call(a.Op, args)
		e := ""
		if err != nil {
			e = err.Error()
		}
		return guest.Respond(guest.JSON(map[string]any{"result": r, "err": e}))
	case "kvget":
		v, found, err := guest.KVGet(bodyString(req.Body))
		e := ""
		if err != nil {
			e = err.Error()
		}
		return guest.Respond(guest.JSON(map[string]any{"v": v, "found": found, "err": e}))
	case "kvset":
		var a struct{ K, V string }
		_ = json.Unmarshal(req.Body, &a)
		err := guest.KVSet(a.K, a.V)
		e := ""
		if err != nil {
			e = err.Error()
		}
		return guest.Respond(guest.JSON(map[string]any{"err": e}))
	case "burst":
		var n int
		_ = json.Unmarshal(req.Body, &n)
		e := ""
		for i := 0; i < n; i++ {
			if _, err := guest.Call("kv.list", map[string]string{}); err != nil {
				e = err.Error()
			}
		}
		return guest.Respond(guest.JSON(map[string]any{"err": e}))
	case "fs":
		// WASI gives stdio only: opening a file must fail.
		return guest.Respond(guest.JSON(map[string]any{"err": openFile()}))
	case "ok":
		return guest.Respond(guest.JSON(map[string]any{"tenant": req.Tenant, "mark": marker()}))
	case "mark":
		setMarker(bodyString(req.Body))
		return guest.Respond(guest.JSON(map[string]any{"set": true}))
	}
	return guest.Respond(guest.Fail(404, "not_found", "no route"))
}

func main() {}
