package main

import (
	"flag"
	"fmt"
	"io"
	"net"
	"net/http"
	"strings"
	"time"
)

// runHealthcheck implements `nebula healthcheck`, used as the container HEALTHCHECK (the distroless image has
// no shell, curl or wget). It GETs /healthz on the local listener and returns an error unless it answers 200.
// It only ever talks to the address it is given; the default is the container listen port on loopback.
func runHealthcheck(args []string) error {
	fs := flag.NewFlagSet("healthcheck", flag.ContinueOnError)
	addr := fs.String("addr", envOr("NEBULA_ADDR", "127.0.0.1:8210"), "address of the running server")
	base := fs.String("base-path", envOr("NEBULA_BASE_PATH", ""), "base path prefix of the running server")
	timeout := fs.Duration("timeout", 3*time.Second, "request timeout")
	if err := fs.Parse(args); err != nil {
		return err
	}
	host, port, err := net.SplitHostPort(*addr)
	if err != nil {
		return fmt.Errorf("bad --addr: %w", err)
	}
	// A wildcard listen address is not dialable; probe loopback instead.
	if ip := net.ParseIP(host); host == "" || (ip != nil && ip.IsUnspecified()) {
		host = "127.0.0.1"
	}
	url := "http://" + net.JoinHostPort(host, port) + strings.TrimRight(*base, "/") + "/healthz"
	c := &http.Client{Timeout: *timeout}
	resp, err := c.Get(url)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 1<<16))
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("healthz returned %d", resp.StatusCode)
	}
	return nil
}
