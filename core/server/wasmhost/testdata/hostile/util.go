//go:build wasip1

package main

import (
	"encoding/json"
	"os"
	"unsafe"
)

var mark string

func marker() string     { return mark }
func setMarker(s string) { mark = s }

func unsafeBytes(ptr *byte, n uint32) []byte {
	return unsafe.Slice(ptr, n)
}

func openFile() string {
	_, err := os.ReadFile("/etc/passwd")
	if err != nil {
		return err.Error()
	}
	return ""
}

func bodyString(b json.RawMessage) string {
	var s string
	_ = json.Unmarshal(b, &s)
	return s
}
