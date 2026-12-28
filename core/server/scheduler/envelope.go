package scheduler

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"sync"
	"sync/atomic"
	"time"
)

// Envelope is the signed trigger (SCHEDULER 5). It is not a credential: it cannot be exchanged for a token and authorizes only "start
// the run for this job at this time if everything else holds". There is no tenant field: the tenant is the tenant of the key.
type Envelope struct {
	V     int    `json:"v"`
	Kid   string `json:"kid"`
	Job   string `json:"job"`
	At    string `json:"at"`
	Key   string `json:"key"`
	Nonce string `json:"nonce"`
	Iat   int64  `json:"iat"`
	Exp   int64  `json:"exp"`
	Sig   string `json:"sig"`
}

// MaxEnvelopeBytes is the size cap of a trigger body.
const MaxEnvelopeBytes = 2048

// MaxEnvelopeTTL is the longest an envelope may be valid (exp - iat), and ClockSkew the allowance on either side.
const (
	MaxEnvelopeTTL = 300 * time.Second
	ClockSkew      = 60 * time.Second
)

// signingBytes is the canonical JSON without the signature: fixed field order, no spaces (golden vectors in the tests).
func (e Envelope) signingBytes() []byte {
	type body struct {
		V     int    `json:"v"`
		Kid   string `json:"kid"`
		Job   string `json:"job"`
		At    string `json:"at"`
		Key   string `json:"key"`
		Nonce string `json:"nonce"`
		Iat   int64  `json:"iat"`
		Exp   int64  `json:"exp"`
	}
	b, _ := json.Marshal(body{e.V, e.Kid, e.Job, e.At, e.Key, e.Nonce, e.Iat, e.Exp})
	return b
}

func mac(secret, msg []byte) []byte {
	h := hmac.New(sha256.New, secret)
	h.Write(msg)
	return h.Sum(nil)
}

// Sign sets Sig to the HMAC-SHA256 of the canonical body under the trigger key's secret.
func (e *Envelope) Sign(secret []byte) {
	e.Sig = base64.RawURLEncoding.EncodeToString(mac(secret, e.signingBytes()))
}

// Verify compares the signature in constant time.
func (e Envelope) Verify(secret []byte) bool {
	got, err := base64.RawURLEncoding.DecodeString(e.Sig)
	if err != nil {
		return false
	}
	return hmac.Equal(got, mac(secret, e.signingBytes()))
}

// NewEnvelope builds and signs the trigger a provider sends for one occurrence. Providers know their tenant, the job id and the time
// from Sync; nothing else.
func NewEnvelope(tenantID, kid string, secret []byte, jobID string, at, now time.Time, ttl time.Duration) Envelope {
	n := make([]byte, 16)
	_, _ = rand.Read(n)
	e := Envelope{V: 1, Kid: kid, Job: jobID, At: at.UTC().Format(time.RFC3339Nano), Key: SchedKey(tenantID, jobID, at), Nonce: base64.RawURLEncoding.EncodeToString(n),
		Iat: now.Unix(), Exp: now.Add(ttl).Unix()}
	e.Sign(secret)
	return e
}

// ---- limits before and around the signature check (SCHEDULER 5, R72-03, R73-01) ----

// addrLimiter counts FAILED verifications per source key (never valid requests): after max failures inside a minute the key is refused
// for the block time. The table is bounded; when it is full expired entries go first, then the oldest unblocked ones.
type addrLimiter struct {
	mu sync.Mutex
	m  map[string]*addrState
}

type addrState struct {
	start   time.Time
	fails   int
	blocked time.Time
}

const maxAddrEntries = 100000

func newAddrLimiter() *addrLimiter { return &addrLimiter{m: map[string]*addrState{}} }

// blockedFor returns how long the key stays refused.
func (l *addrLimiter) blockedFor(key string, now time.Time) time.Duration {
	l.mu.Lock()
	defer l.mu.Unlock()
	if s := l.m[key]; s != nil && s.blocked.After(now) {
		return s.blocked.Sub(now)
	}
	return 0
}

// fail records one failed verification and reports whether the key just became refused.
func (l *addrLimiter) fail(key string, now time.Time, max int, block time.Duration) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	s := l.m[key]
	if s == nil {
		if len(l.m) >= maxAddrEntries {
			l.evict(now)
		}
		s = &addrState{start: now}
		l.m[key] = s
	}
	if now.Sub(s.start) >= time.Minute {
		s.start, s.fails = now, 0
	}
	s.fails++
	if s.fails > max && !s.blocked.After(now) {
		s.blocked = now.Add(block)
		return true
	}
	return false
}

func (l *addrLimiter) evict(now time.Time) {
	for k, s := range l.m {
		if now.Sub(s.start) >= time.Minute && !s.blocked.After(now) {
			delete(l.m, k)
		}
	}
	for k, s := range l.m { // still full: drop unblocked entries until there is room
		if len(l.m) < maxAddrEntries*9/10 {
			break
		}
		if !s.blocked.After(now) {
			delete(l.m, k)
		}
	}
}

// keyLimiter counts requests whose signature VERIFIED, per key and per minute.
type keyLimiter struct {
	mu sync.Mutex
	m  map[string]*keyWindow
}

type keyWindow struct {
	minute int64
	n      int
}

func newKeyLimiter() *keyLimiter { return &keyLimiter{m: map[string]*keyWindow{}} }

// allow counts one request and reports whether it is within limit; retry is the time to the next window.
func (l *keyLimiter) allow(kid string, limit int, now time.Time) (ok bool, retry time.Duration) {
	l.mu.Lock()
	defer l.mu.Unlock()
	min := now.Unix() / 60
	w := l.m[kid]
	if w == nil {
		if len(l.m) > 10000 {
			for k, v := range l.m {
				if v.minute != min {
					delete(l.m, k)
				}
			}
		}
		w = &keyWindow{minute: min}
		l.m[kid] = w
	}
	if w.minute != min {
		w.minute, w.n = min, 0
	}
	if w.n >= limit {
		return false, time.Duration(60-now.Unix()%60) * time.Second
	}
	w.n++
	return true, 0
}

// inflight is the global bound on trigger requests being handled at once, the only limit a valid request can meet before it is verified.
type inflight struct{ n atomic.Int64 }

func (f *inflight) enter(max int64) bool {
	if f.n.Add(1) > max {
		f.n.Add(-1)
		return false
	}
	return true
}
func (f *inflight) leave() { f.n.Add(-1) }
