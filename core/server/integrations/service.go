// Package integrations is the outbound side of a workspace (M6.3): OAuth integrations (authorization code with PKCE, client credentials)
// whose tokens live in the vault, and signed outbound webhooks with a delivery log. Everything leaves through the netguard client.
package integrations

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"log/slog"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"nebula.dev/nebula/core/server/apierr"
	"nebula.dev/nebula/core/server/audit"
	"nebula.dev/nebula/core/server/connector/netguard"
	"nebula.dev/nebula/core/server/store"
	"nebula.dev/nebula/core/server/tenant"
)

// Secrets is the credential vault (tenant from the context).
type Secrets interface {
	Put(ctx context.Context, name string, values map[string]string) error
	Get(ctx context.Context, name string) (map[string]string, error)
	Delete(ctx context.Context, name string) error
}

// Auditor records audit entries.
type Auditor interface {
	Record(ctx context.Context, e audit.Entry) error
}

// Options configure the service. Zero values select the defaults.
type Options struct {
	Vault func() Secrets // looked up at call time (the vault is wired late)
	Audit Auditor
	Log   *slog.Logger
	// HTTP returns the outbound client. Nil: netguard.NewClient (no private, loopback or link-local address, no redirects). Tests inject one with AllowLoopback.
	HTTP func() *http.Client
	// RedirectBase returns the public base URL of this server (operator setting). Empty: authorization code flows cannot start.
	RedirectBase func() string
	BasePath     string
	NoEffects    func() bool // true: no webhook is sent and the delivery worker does not run (server.no_effects)
	Now          func() time.Time
	// AllowHTTP lets URLs use http (tests only; never from configuration).
	AllowHTTP   bool
	StateTTL    time.Duration   // default 10 minutes
	MaxAttempts int             // webhook attempts, default 5
	Backoff     []time.Duration // waits before attempt 2, 3, ...; the last repeats. Default 10 s, 1 min, 5 min, 30 min
	MaxBody     int             // webhook body cap, default 64 KiB
	NewID       func() string   // the delivery id source (tests force digit-only ids); default a random hex id
}

// Service holds both features.
type Service struct {
	o   Options
	db  *db
	log *slog.Logger

	stop  context.CancelFunc
	mu    sync.Mutex
	locks map[string]*lockEnt // per integration, only while held or awaited (R114-03)
}

func (o *Options) defaults() {
	if o.Now == nil {
		o.Now = time.Now
	}
	if o.Log == nil {
		o.Log = slog.Default()
	}
	if o.StateTTL <= 0 {
		o.StateTTL = 10 * time.Minute
	}
	if o.MaxAttempts <= 0 {
		o.MaxAttempts = 5
	}
	if len(o.Backoff) == 0 {
		o.Backoff = []time.Duration{10 * time.Second, time.Minute, 5 * time.Minute, 30 * time.Minute}
	}
	if o.MaxBody <= 0 {
		o.MaxBody = 64 << 10
	}
}

// Open opens the module database in dir (empty: in memory).
func Open(dir string, o Options) (*Service, error) {
	o.defaults()
	sdb, err := store.OpenModuleDB(dir, "integrations", migrations)
	if err != nil {
		return nil, err
	}
	return &Service{o: o, db: &db{sql: sdb}, log: o.Log, locks: map[string]*lockEnt{}}, nil
}

// Close closes the database.
func (s *Service) Close() error {
	if s.stop != nil {
		s.stop()
	}
	return s.db.sql.Close()
}

var nameRe = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,30}$`)

func (s *Service) client() *http.Client {
	if s.o.HTTP != nil {
		return s.o.HTTP()
	}
	return netguard.NewClient(netguard.Options{Timeout: 15 * time.Second})
}

func (s *Service) vault() (Secrets, error) {
	if s.o.Vault != nil {
		if v := s.o.Vault(); v != nil {
			return v, nil
		}
	}
	return nil, apierr.New(http.StatusNotImplemented, "vault_unavailable", "the credential vault is not available", "Start Nebula with the datasource module (vault) enabled.")
}

// checkURL validates an outbound URL: absolute, https (http only when AllowHTTP), no credentials, no fragment. Where it points is decided at dial time.
func (s *Service) checkURL(raw string) error {
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" || len(raw) > 2048 {
		return errors.New("must be an absolute URL")
	}
	if u.User != nil {
		return errors.New("must not contain credentials")
	}
	if u.Fragment != "" {
		return errors.New("must not contain a fragment")
	}
	if u.Scheme != "https" && !(u.Scheme == "http" && s.o.AllowHTTP) {
		return errors.New("must use https")
	}
	return nil
}

func principal(ctx context.Context) (tenant.Principal, error) {
	p, ok := tenant.PrincipalFrom(ctx)
	if !ok {
		return p, apierr.Unauthorized("missing credentials")
	}
	return p, nil
}

// audit writes one row. Tenant and actor are explicit (the callback has no principal).
func (s *Service) audit(ctx context.Context, tenantID, actor, action, target, outcome string, detail map[string]any) {
	if s.o.Audit == nil {
		return
	}
	e := audit.Entry{Action: action, Target: target, Outcome: outcome, Detail: detail, Tenant: tenantID, Actor: actor}
	if err := s.o.Audit.Record(context.WithoutCancel(ctx), e); err != nil {
		s.log.Warn("integrations: audit failed", "err", err)
	}
}

type lockEnt struct {
	mu sync.Mutex
	n  int
}

// lock takes the lock of one integration and returns the function that releases it. The entry is dropped when nobody holds or awaits it, so the
// map holds only integrations in use at this moment.
func (s *Service) lock(key string) func() {
	s.mu.Lock()
	e := s.locks[key]
	if e == nil {
		e = &lockEnt{}
		s.locks[key] = e
	}
	e.n++
	s.mu.Unlock()
	e.mu.Lock()
	return func() {
		e.mu.Unlock()
		s.mu.Lock()
		if e.n--; e.n == 0 {
			delete(s.locks, key)
		}
		s.mu.Unlock()
	}
}

// Sign returns the signature header value for a webhook body: "v1=" + hex(HMAC-SHA256(secret, timestamp + "." + body)).
func Sign(secret string, timestamp int64, body []byte) string {
	m := hmac.New(sha256.New, []byte(secret))
	m.Write([]byte(strconv.FormatInt(timestamp, 10) + "."))
	m.Write(body)
	return "v1=" + hex.EncodeToString(m.Sum(nil))
}

// Verify is what a receiver does: the signature matches and the timestamp is within tolerance of now (replay window).
func Verify(secret, timestampHeader, signatureHeader string, body []byte, now time.Time, tolerance time.Duration) bool {
	ts, err := strconv.ParseInt(strings.TrimSpace(timestampHeader), 10, 64)
	if err != nil {
		return false
	}
	d := now.Sub(time.Unix(ts, 0))
	if d < 0 {
		d = -d
	}
	if d > tolerance {
		return false
	}
	return hmac.Equal([]byte(Sign(secret, ts, body)), []byte(strings.TrimSpace(signatureHeader)))
}
