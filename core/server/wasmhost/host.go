package wasmhost

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/tetratelabs/wazero"
	"github.com/tetratelabs/wazero/api"
	"github.com/tetratelabs/wazero/imports/wasi_snapshot_preview1"
	"github.com/tetratelabs/wazero/sys"
	"nebula.dev/nebula/core/server/apierr"
	"nebula.dev/nebula/core/server/manifest"
	"nebula.dev/nebula/core/server/tenant"
)

// Limits bound one extension. Zero fields take the defaults in DefaultLimits.
type Limits struct {
	MemoryPages      uint32        // 64 KiB wasm pages the guest may own (hard cap, enforced by the runtime)
	Timeout          time.Duration // wall-clock per call, covering guest code and host calls; kills the guest
	MaxRequestBytes  int
	MaxResponseBytes int
	MaxHTTPBytes     int // per http.fetch request and response body
	MaxHostCalls     int // per call
	MaxConcurrent    int // concurrent calls into this extension, across tenants; extra calls get 429
	MaxInstances     int // live per-tenant instances; the least recently used idle one is evicted
	MaxKVKeys        int // keys one extension may hold per tenant (kv.set beyond it fails with quota_exceeded)
}

func DefaultLimits() Limits {
	return Limits{MemoryPages: 512, Timeout: 5 * time.Second, MaxRequestBytes: 1 << 20, MaxResponseBytes: 1 << 20,
		MaxHTTPBytes: 1 << 20, MaxHostCalls: 64, MaxConcurrent: 8, MaxInstances: 64, MaxKVKeys: 1000}
}

func (l Limits) withDefaults() Limits {
	d := DefaultLimits()
	if l.MaxKVKeys == 0 {
		l.MaxKVKeys = d.MaxKVKeys
	}
	if l.MemoryPages == 0 {
		l.MemoryPages = d.MemoryPages
	}
	if l.Timeout == 0 {
		l.Timeout = d.Timeout
	}
	if l.MaxRequestBytes == 0 {
		l.MaxRequestBytes = d.MaxRequestBytes
	}
	if l.MaxResponseBytes == 0 {
		l.MaxResponseBytes = d.MaxResponseBytes
	}
	if l.MaxHTTPBytes == 0 {
		l.MaxHTTPBytes = d.MaxHTTPBytes
	}
	if l.MaxHostCalls == 0 {
		l.MaxHostCalls = d.MaxHostCalls
	}
	if l.MaxConcurrent == 0 {
		l.MaxConcurrent = d.MaxConcurrent
	}
	if l.MaxInstances == 0 {
		l.MaxInstances = d.MaxInstances
	}
	return l
}

// Options configure a Host. Nil services make the matching host operations return "unavailable".
type Options struct {
	KV          KV
	Datasources DatasourceQuerier
	Events      EventSink
	Logger      *slog.Logger
	CacheDir    string // persistent compile cache directory; empty keeps the cache in memory
	// Enabled, when set, is asked on every /v1/x route call whether the extension is installed and enabled for
	// the calling tenant and user; a "no" answers 404 exactly like an unknown extension.
	Enabled         func(ctx context.Context, extID string) (bool, error)
	AllowPrivateNet bool // tests only: allow http.fetch to loopback/private addresses
	// Ceilings are the operator's upper bounds for server.limits of a manifest (wasm.max_*). The zero value means the defaults (256 MB,
	// 30 s, 32 calls, 4096 KB). LoadManifest refuses a manifest above them with a plain message (R143-04).
	Ceilings manifest.ServerCeilings
}

// Host owns the compile cache and the loaded extensions.
type Host struct {
	opt    Options
	log    *slog.Logger
	client *http.Client
	cache  wazero.CompilationCache

	mu   sync.RWMutex
	exts map[string]*Extension
}

func New(opt Options) (*Host, error) {
	log := opt.Logger
	if log == nil {
		log = slog.New(slog.NewTextHandler(io.Discard, nil))
	}
	var cache wazero.CompilationCache
	if opt.CacheDir != "" {
		if err := os.MkdirAll(opt.CacheDir, 0o700); err != nil {
			return nil, err
		}
		var err error
		if cache, err = wazero.NewCompilationCacheWithDir(opt.CacheDir); err != nil {
			return nil, err
		}
	} else {
		cache = wazero.NewCompilationCache()
	}
	return &Host{opt: opt, log: log, client: newHTTPClient(opt.AllowPrivateNet), cache: cache, exts: map[string]*Extension{}}, nil
}

func (h *Host) Close(ctx context.Context) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	for _, e := range h.exts {
		e.close(ctx)
	}
	h.exts = map[string]*Extension{}
	return h.cache.Close(ctx)
}

// Get returns a loaded extension.
func (h *Host) Get(id string) (*Extension, bool) {
	h.mu.RLock()
	defer h.mu.RUnlock()
	e, ok := h.exts[id]
	return e, ok
}

// LoadManifest loads <dir>/<server.wasm> for a manifest that declares a server entry, with its limits and
// permissions. Manifests without a server entry are skipped (returns nil, nil).
func (h *Host) LoadManifest(ctx context.Context, m *manifest.Manifest, dir string) (*Extension, error) {
	if m.Server == nil || m.Server.Wasm == "" {
		return nil, nil
	}
	p := filepath.Join(dir, filepath.FromSlash(m.Server.Wasm))
	if rel, err := filepath.Rel(dir, p); err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return nil, fmt.Errorf("%s: server.wasm escapes the extension directory", m.ID)
	}
	ceil := h.opt.Ceilings.WithDefaults()
	if err := ceil.Check(m.ID, m.Server); err != nil {
		return nil, err
	}
	wasm, err := os.ReadFile(p)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", m.ID, err)
	}
	l := Limits{MaxConcurrent: m.Server.Limits.MaxConcurrent, MaxResponseBytes: m.Server.Limits.MaxResponseKb << 10,
		Timeout: time.Duration(m.Server.Limits.TimeoutMs) * time.Millisecond}
	if mb := m.Server.Limits.MemoryMb; mb > 0 {
		l.MemoryPages = uint32(min(mb, 4095)) * 16
	}
	// what a manifest leaves unset takes the default, but never more than the operator's ceiling
	d := DefaultLimits()
	if l.MemoryPages == 0 {
		l.MemoryPages = uint32(min(int(d.MemoryPages), ceil.MemoryMb*16))
	}
	if l.Timeout == 0 {
		l.Timeout = min(d.Timeout, time.Duration(ceil.TimeoutMs)*time.Millisecond)
	}
	if l.MaxConcurrent == 0 {
		l.MaxConcurrent = min(d.MaxConcurrent, ceil.MaxConcurrent)
	}
	if l.MaxResponseBytes == 0 {
		l.MaxResponseBytes = min(d.MaxResponseBytes, ceil.MaxResponseKb<<10)
	}
	return h.Load(ctx, m.ID, m.Permissions, wasm, l)
}

// Load compiles (through the shared cache) and registers an extension, replacing any previous version.
func (h *Host) Load(ctx context.Context, id string, permissions []string, wasm []byte, lim Limits) (*Extension, error) {
	lim = lim.withDefaults()
	cfg := wazero.NewRuntimeConfigCompiler().WithCompilationCache(h.cache).
		WithMemoryLimitPages(lim.MemoryPages).WithCloseOnContextDone(true)
	rt := wazero.NewRuntimeWithConfig(ctx, cfg)
	e := &Extension{id: id, h: h, perms: ParsePerms(permissions), lim: lim, rt: rt,
		sem: make(chan struct{}, lim.MaxConcurrent), inst: map[string]*instance{}}
	if _, err := wasi_snapshot_preview1.Instantiate(ctx, rt); err != nil {
		rt.Close(ctx)
		return nil, err
	}
	if _, err := rt.NewHostModuleBuilder("nebula").
		NewFunctionBuilder().WithGoModuleFunction(api.GoModuleFunc(e.hostCall), []api.ValueType{api.ValueTypeI32, api.ValueTypeI32}, []api.ValueType{api.ValueTypeI32}).Export("host_call").
		NewFunctionBuilder().WithGoModuleFunction(api.GoModuleFunc(e.hostRead), []api.ValueType{api.ValueTypeI32, api.ValueTypeI32}, []api.ValueType{api.ValueTypeI32}).Export("host_read").
		Instantiate(ctx); err != nil {
		rt.Close(ctx)
		return nil, err
	}
	compiled, err := rt.CompileModule(ctx, wasm)
	if err != nil {
		rt.Close(ctx)
		return nil, fmt.Errorf("%s: compile: %w", id, err)
	}
	for _, name := range []string{"alloc", "handle"} {
		if _, ok := compiled.ExportedFunctions()[name]; !ok {
			rt.Close(ctx)
			return nil, fmt.Errorf("%s: module does not export %q (see wasmhost ABI)", id, name)
		}
	}
	e.compiled = compiled
	h.mu.Lock()
	old := h.exts[id]
	h.exts[id] = e
	h.mu.Unlock()
	if old != nil {
		old.close(ctx)
	}
	return e, nil
}

// Extension is one loaded server extension: a compiled module plus per-tenant instances.
type Extension struct {
	id       string
	h        *Host
	perms    Perms
	lim      Limits
	rt       wazero.Runtime
	compiled wazero.CompiledModule
	sem      chan struct{}

	mu   sync.Mutex
	inst map[string]*instance // keyed by tenant id: tenants never share a wasm instance (or its memory)
}

func (e *Extension) ID() string         { return e.id }
func (e *Extension) Limits() Limits     { return e.lim }
func (e *Extension) Permissions() Perms { return e.perms }

// Instances reports the number of live per-tenant instances (diagnostics, tests).
func (e *Extension) Instances() int {
	e.mu.Lock()
	defer e.mu.Unlock()
	return len(e.inst)
}

func (e *Extension) close(ctx context.Context) {
	e.mu.Lock()
	for t, in := range e.inst {
		in.mod.Close(ctx)
		delete(e.inst, t)
	}
	e.mu.Unlock()
	e.rt.Close(ctx)
}

type instance struct {
	tenant   string
	mod      api.Module
	alloc    api.Function
	handle   api.Function
	slot     chan struct{} // capacity 1: a wasm instance is single-threaded
	dead     bool
	lastUsed time.Time
}

type callState struct {
	ext       *Extension
	tenant    string
	hostCalls int
	pending   []byte
}

type stateKey struct{}

func (e *Extension) instanceFor(ctx context.Context, tenantID string) (*instance, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if in, ok := e.inst[tenantID]; ok && !in.dead {
		in.lastUsed = time.Now()
		return in, nil
	}
	for len(e.inst) >= e.lim.MaxInstances {
		var victim *instance
		for _, in := range e.inst {
			if len(in.slot) == 0 && (victim == nil || in.lastUsed.Before(victim.lastUsed)) {
				victim = in
			}
		}
		if victim == nil {
			return nil, apierr.New(http.StatusTooManyRequests, "extension_busy", "too many active tenants for this extension", "Retry shortly.")
		}
		victim.mod.Close(ctx)
		delete(e.inst, victim.tenant)
	}
	cfg := wazero.NewModuleConfig().WithName("").WithStartFunctions("_initialize").
		WithStdout(&logWriter{e: e, stream: "stdout", left: 64 << 10}).
		WithStderr(&logWriter{e: e, stream: "stderr", left: 64 << 10}).
		WithSysWalltime().WithSysNanotime()
	// _initialize runs guest init code (Go runtime, package init), so it is bounded like any call.
	ictx, cancel := context.WithTimeout(ctx, e.lim.Timeout)
	defer cancel()
	mod, err := e.rt.InstantiateModule(ictx, e.compiled, cfg)
	if err != nil {
		return nil, e.classify(ictx, err)
	}
	in := &instance{tenant: tenantID, mod: mod, alloc: mod.ExportedFunction("alloc"), handle: mod.ExportedFunction("handle"),
		slot: make(chan struct{}, 1), lastUsed: time.Now()}
	e.inst[tenantID] = in
	return in, nil
}

func (e *Extension) drop(in *instance) {
	e.mu.Lock()
	in.dead = true
	if e.inst[in.tenant] == in {
		delete(e.inst, in.tenant)
	}
	e.mu.Unlock()
	in.mod.Close(context.Background())
}

func (e *Extension) classify(ctx context.Context, err error) error {
	var ee *sys.ExitError
	switch {
	case errors.Is(ctx.Err(), context.DeadlineExceeded) || (errors.As(err, &ee) && ee.ExitCode() == sys.ExitCodeDeadlineExceeded):
		return apierr.New(http.StatusGatewayTimeout, "extension_timeout", "the extension exceeded its time limit and was stopped", "Reduce the work done per call.")
	case errors.Is(ctx.Err(), context.Canceled):
		return apierr.New(499, "canceled", "request canceled", "")
	}
	e.h.log.Warn("wasm extension crashed", "ext", e.id, "err", err)
	return apierr.New(http.StatusBadGateway, "extension_crashed", "the extension crashed and its instance was reset", "Retry; report the extension if it persists.")
}

// Call runs one request in the caller's tenant instance. Errors are *apierr.Error. A trap, timeout or exit
// discards the instance, so a poisoned guest never serves another request with leftover state.
func (e *Extension) Call(ctx context.Context, req GuestRequest) (resp *GuestResponse, err error) {
	defer func() {
		if r := recover(); r != nil {
			e.h.log.Error("panic in wasm host", "ext", e.id, "panic", r)
			resp, err = nil, apierr.Internal()
		}
	}()
	p, ok := tenant.PrincipalFrom(ctx)
	if !ok {
		return nil, apierr.Unauthorized("missing or invalid credentials")
	}
	req.V, req.Tenant = ABIVersion, p.TenantID
	if req.Body == nil {
		req.Body = json.RawMessage("null")
	}
	payload, err := json.Marshal(req)
	if err != nil {
		return nil, apierr.Validation("request is not encodable", "")
	}
	if len(payload) > e.lim.MaxRequestBytes {
		return nil, apierr.New(http.StatusRequestEntityTooLarge, "payload_too_large", "request exceeds the extension's limit", "Send a smaller body.")
	}
	select {
	case e.sem <- struct{}{}:
		defer func() { <-e.sem }()
	default:
		return nil, apierr.New(http.StatusTooManyRequests, "extension_busy", "the extension is at its concurrency limit", "Retry shortly.")
	}
	cctx, cancel := context.WithTimeout(ctx, e.lim.Timeout)
	defer cancel()

	var in *instance
	for attempt := 0; ; attempt++ {
		if in, err = e.instanceFor(cctx, p.TenantID); err != nil {
			return nil, err
		}
		select {
		case in.slot <- struct{}{}:
		case <-cctx.Done():
			return nil, e.classify(cctx, cctx.Err())
		}
		if !in.dead {
			break
		}
		<-in.slot
		if attempt >= 2 {
			return nil, apierr.Internal()
		}
	}
	defer func() { <-in.slot }()

	st := &callState{ext: e, tenant: p.TenantID}
	cctx = context.WithValue(cctx, stateKey{}, st)
	raw, err := e.invoke(cctx, in, payload)
	if errors.Is(err, errTooLarge) {
		return nil, apierr.New(http.StatusBadGateway, "extension_response_too_large", "the extension response exceeded its size limit", "")
	}
	if err != nil {
		e.drop(in)
		return nil, e.classify(cctx, err)
	}
	if len(raw) > e.lim.MaxResponseBytes {
		return nil, apierr.New(http.StatusBadGateway, "extension_response_too_large", "the extension response exceeded its size limit", "")
	}
	var gr GuestResponse
	dec := json.NewDecoder(bytes.NewReader(raw))
	if err := dec.Decode(&gr); err != nil || gr.Status < 100 || gr.Status > 599 {
		return nil, apierr.New(http.StatusBadGateway, "extension_bad_response", "the extension returned a malformed response", "")
	}
	return &gr, nil
}

func (e *Extension) invoke(ctx context.Context, in *instance, payload []byte) ([]byte, error) {
	r, err := in.alloc.Call(ctx, uint64(len(payload)))
	if err != nil {
		return nil, err
	}
	mem := in.mod.Memory()
	if mem == nil || !mem.Write(uint32(r[0]), payload) {
		return nil, errors.New("guest alloc returned an invalid pointer")
	}
	r, err = in.handle.Call(ctx, r[0], uint64(len(payload)))
	if err != nil {
		return nil, err
	}
	ptr, n := uint32(r[0]>>32), uint32(r[0])
	if int64(n) > int64(e.lim.MaxResponseBytes) {
		return nil, errTooLarge
	}
	b, ok := mem.Read(ptr, n)
	if !ok {
		return nil, errors.New("guest returned an out-of-range response")
	}
	return append([]byte(nil), b...), nil
}

var errTooLarge = errors.New("response too large")

func (e *Extension) state(ctx context.Context) *callState {
	st, _ := ctx.Value(stateKey{}).(*callState)
	return st
}

func (e *Extension) hostCall(ctx context.Context, mod api.Module, stack []uint64) {
	st := e.state(ctx)
	ptr, n := api.DecodeU32(stack[0]), api.DecodeU32(stack[1])
	var resp []byte
	switch {
	case st == nil || st.ext != e:
		resp = errResp("internal", "no call in progress")
	case n > maxHostReq:
		resp = errResp("invalid_argument", "host request too large")
	default:
		raw, ok := mod.Memory().Read(ptr, n)
		if !ok {
			resp = errResp("invalid_argument", "bad pointer")
		} else {
			resp = e.h.dispatch(ctx, st, append([]byte(nil), raw...))
		}
	}
	if st != nil {
		st.pending = resp
	}
	stack[0] = api.EncodeI32(int32(len(resp)))
}

func (e *Extension) hostRead(ctx context.Context, mod api.Module, stack []uint64) {
	st := e.state(ctx)
	ptr, c := api.DecodeU32(stack[0]), api.DecodeU32(stack[1])
	if st == nil || int64(c) < int64(len(st.pending)) || !mod.Memory().Write(ptr, st.pending) {
		stack[0] = api.EncodeI32(-1)
		return
	}
	stack[0] = api.EncodeI32(int32(len(st.pending)))
	st.pending = nil
}

func errResp(code, msg string) []byte {
	b, _ := json.Marshal(HostResponse{Error: &GuestError{Code: code, Message: msg}})
	return b
}

// logWriter forwards guest stdout/stderr to the host log, up to a per-instance byte budget.
type logWriter struct {
	e      *Extension
	stream string
	left   int
}

func (w *logWriter) Write(p []byte) (int, error) {
	if w.left > 0 {
		q := p
		if len(q) > w.left {
			q = q[:w.left]
		}
		w.left -= len(q)
		w.e.h.log.Info("extension output", "ext", w.e.id, "stream", w.stream, "text", string(q))
	}
	return len(p), nil
}
