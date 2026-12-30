// Package feedback is the server side of the feedback extension (nebula.feedback): any signed-in user submits a note with an
// optional screenshot and an optional page context to the admins of their tenant; admins triage it (status, comments, export).
// Storage is one SQLite file per module, rows are keyed by the tenant taken from the credential. Images are stored as bytes
// after the server sniffed them (PNG, JPEG or WebP only, size and dimension caps), never as markup, and are returned only as data
// URLs the server built itself from the sniffed type. The server never fetches anything from text it stores (no outbound calls).
// See docs/FEEDBACK.md.
package feedback

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/base64"
	"encoding/binary"
	"encoding/csv"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	_ "image/jpeg" // registers the decoder: only the header is read (image.DecodeConfig), pixels are never decoded
	_ "image/png"
	"log/slog"
	"math/rand/v2"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"nebula.dev/nebula/core/server/apierr"
	"nebula.dev/nebula/core/server/audit"
	"nebula.dev/nebula/core/server/httpapi"
	"nebula.dev/nebula/core/server/store"
	"nebula.dev/nebula/core/server/tenant"
)

// Configuration keys.
const (
	KeyEnabled     = "feedback.enabled"
	KeyRatePerHour = "feedback.rate_per_hour"
	KeyImageMaxKB  = "feedback.image_max_kb"
	KeyQuotaMB     = "feedback.tenant_quota_mb"
	KeyMaxItems    = "feedback.max_items"
	// Per user caps inside the tenant quota (R36-04): one person cannot fill the workspace's feedback storage.
	KeyUserMaxItems = "feedback.user_max_items"
	KeyUserQuotaMB  = "feedback.user_quota_mb"
)

// Hard limits that are not configurable (the request body ceiling of the server is 1 MiB).
const (
	MaxTextRunes   = 4000
	MaxCommentRune = 2000
	MaxThumbBytes  = 24 << 10
	MaxContext     = 16 << 10
	MaxDimension   = 8192
	// MaxPixels caps width times height (R36-05): a small file can declare a huge canvas and the admin's browser would
	// decode it to width*height*4 bytes. The client scales to 1600 px, so 16 Mpx (4096x4096) is generous.
	MaxPixels = 16 << 20
	// MaxThumbSide caps the inbox thumbnail's sides (the client draws it at most 320 px).
	MaxThumbSide = 400
	maxRouteLen  = 512
)

var (
	Categories = []string{"bug", "idea", "question"}
	Statuses   = []string{"new", "triaged", "done", "wont-fix"}
)

var migrations = []string{
	`CREATE TABLE feedback (
		tenant TEXT NOT NULL, id TEXT NOT NULL, user_id TEXT NOT NULL, user_name TEXT NOT NULL,
		category TEXT NOT NULL, text TEXT NOT NULL, route TEXT NOT NULL, status TEXT NOT NULL DEFAULT 'new',
		image BLOB, image_mime TEXT NOT NULL DEFAULT '', image_w INTEGER NOT NULL DEFAULT 0, image_h INTEGER NOT NULL DEFAULT 0,
		thumb BLOB, thumb_mime TEXT NOT NULL DEFAULT '',
		context TEXT NOT NULL DEFAULT '', blob_bytes INTEGER NOT NULL DEFAULT 0,
		created_at TEXT NOT NULL, updated_at TEXT NOT NULL,
		PRIMARY KEY (tenant, id))`,
	`CREATE INDEX feedback_by_time ON feedback (tenant, created_at DESC, id)`,
	`CREATE TABLE feedback_comments (
		tenant TEXT NOT NULL, feedback_id TEXT NOT NULL, id TEXT NOT NULL, author_id TEXT NOT NULL, author_name TEXT NOT NULL,
		text TEXT NOT NULL, created_at TEXT NOT NULL, PRIMARY KEY (tenant, feedback_id, id))`,
}

// Auditor records audit entries (the audit log, or nil).
type Auditor interface {
	Record(ctx context.Context, e audit.Entry) error
}

// Limits are read per call (the configuration is hot).
type Limits struct {
	Enabled     bool
	RatePerHour int
	ImageMaxKB  int
	QuotaMB     int
	MaxItems    int
	// UserMaxItems and UserQuotaMB cap what one user keeps stored (0 = no per user cap).
	UserMaxItems int
	UserQuotaMB  int
}

// DefaultLimits are used when no configuration is wired (tests).
func DefaultLimits() Limits {
	return Limits{Enabled: true, RatePerHour: 20, ImageMaxKB: 512, QuotaMB: 200, MaxItems: 5000, UserMaxItems: 50, UserQuotaMB: 20}
}

// Options configure the service.
type Options struct {
	Audit  Auditor
	Log    *slog.Logger
	Limits func(ctx context.Context) Limits
	Now    func() time.Time
}

// Service stores feedback.
type Service struct {
	db  *sql.DB
	o   Options
	log *slog.Logger
	mu  sync.Mutex
	hit map[string][]time.Time // tenant/user -> submit times inside the last hour (in memory: a restart resets it, which is fine for a courtesy limit)
	// sub serialises the quota check and the insert (with the transaction, so the check and the insert are one step).
	sub       sync.Mutex
	lastPrune time.Time
}

// maxRateKeys bounds the in-memory rate map (R36-07): past it, the oldest windows are dropped.
const maxRateKeys = 10000

// Open opens <dir>/feedback.db (memory for an empty dir).
func Open(dir string, o Options) (*Service, error) {
	db, err := store.OpenModuleDB(dir, "feedback", migrations)
	if err != nil {
		return nil, err
	}
	if o.Now == nil {
		o.Now = time.Now
	}
	if o.Log == nil {
		o.Log = slog.Default()
	}
	return &Service{db: db, o: o, log: o.Log, hit: map[string][]time.Time{}}, nil
}

// Close closes the database.
func (s *Service) Close() error { return s.db.Close() }

func (s *Service) limits(ctx context.Context) Limits {
	if s.o.Limits != nil {
		return s.o.Limits(ctx)
	}
	return DefaultLimits()
}

// ---- model ----

// Image is an image in a request: base64 of the bytes and the type the client claims (the server sniffs and must agree).
type Image struct {
	Mime   string `json:"mime"`
	Data   string `json:"data"`
	Width  int    `json:"width"`
	Height int    `json:"height"`
}

// Thumb is the small preview the client made for the inbox list.
type Thumb struct {
	Mime string `json:"mime"`
	Data string `json:"data"`
}

// SubmitRequest is the body of POST /v1/feedback.
type SubmitRequest struct {
	Category  string          `json:"category"`
	Text      string          `json:"text"`
	Route     string          `json:"route"`
	Image     *Image          `json:"image"`
	Thumbnail *Thumb          `json:"thumbnail"`
	Context   json.RawMessage `json:"context"`
}

// Item is what the API returns. Thumbnail and Image are data URLs the server built from sniffed bytes.
type Item struct {
	ID          string    `json:"id"`
	SubmittedBy string    `json:"submittedBy"`
	Submitter   string    `json:"submitter"`
	Category    string    `json:"category"`
	Text        string    `json:"text"`
	Route       string    `json:"route"`
	Status      string    `json:"status"`
	HasImage    bool      `json:"hasImage"`
	HasContext  bool      `json:"hasContext"`
	ImageWidth  int       `json:"imageWidth,omitempty"`
	ImageHeight int       `json:"imageHeight,omitempty"`
	Thumbnail   string    `json:"thumbnail,omitempty"`
	Image       string    `json:"image,omitempty"`
	Context     any       `json:"context,omitempty"`
	Comments    []Comment `json:"comments,omitempty"`
	CreatedAt   string    `json:"createdAt"`
	UpdatedAt   string    `json:"updatedAt"`
}

// Comment is an admin note on a feedback item (never shown to the submitter).
type Comment struct {
	ID        string `json:"id"`
	Author    string `json:"author"`
	Text      string `json:"text"`
	CreatedAt string `json:"createdAt"`
}

// Counts per status for the inbox badge and the filter chips (over the whole tenant, not the page).
type Counts struct {
	New     int `json:"new"`
	Triaged int `json:"triaged"`
	Done    int `json:"done"`
	WontFix int `json:"wont-fix"`
	Total   int `json:"total"`
}

// Page is the list answer.
type Page struct {
	Items      []Item `json:"items"`
	Counts     Counts `json:"counts"`
	NextCursor string `json:"nextCursor,omitempty"`
}

// UpdateRequest changes the status and/or adds a comment (admin).
type UpdateRequest struct {
	Status  string `json:"status"`
	Comment string `json:"comment"`
}

func (s *Service) principal(ctx context.Context) (tenant.Principal, error) {
	p, ok := tenant.PrincipalFrom(ctx)
	if !ok || p.TenantID == "" {
		return p, apierr.Unauthorized("missing or invalid credentials")
	}
	return p, nil
}

func (s *Service) admin(ctx context.Context) (tenant.Principal, error) {
	p, err := s.principal(ctx)
	if err != nil {
		return p, err
	}
	if !p.HasScope("admin") {
		return p, apierr.Forbidden("insufficient_scope", "only admins can manage feedback", "Ask an admin to do this.")
	}
	return p, nil
}

func (s *Service) audit(ctx context.Context, action, target, outcome string, detail map[string]any) {
	if s.o.Audit == nil {
		return
	}
	if err := s.o.Audit.Record(ctx, audit.Entry{Action: action, Target: target, Outcome: outcome, Detail: detail}); err != nil {
		s.log.Warn("feedback audit failed", "err", err)
	}
}

func oneOf(v string, list []string) bool {
	for _, x := range list {
		if x == v {
			return true
		}
	}
	return false
}

func newID(prefix string) string {
	var b [8]byte
	binary.BigEndian.PutUint64(b[:], rand.Uint64())
	return prefix + hex.EncodeToString(b[:])
}

// ---- image sniffing ----

// SniffImage decides the real type of the bytes from their content (never from a name or a header the client sent), checks the
// declared dimensions are consistent and within caps. Only PNG, JPEG and WebP pass. Pixels are not decoded.
func SniffImage(b []byte) (mime string, w, h int, err error) {
	switch {
	case len(b) >= 8 && bytes.Equal(b[:8], []byte("\x89PNG\r\n\x1a\n")):
		mime = "image/png"
	case len(b) >= 3 && b[0] == 0xFF && b[1] == 0xD8 && b[2] == 0xFF:
		mime = "image/jpeg"
	case len(b) >= 16 && bytes.Equal(b[:4], []byte("RIFF")) && bytes.Equal(b[8:12], []byte("WEBP")):
		mime = "image/webp"
	default:
		return "", 0, 0, errors.New("not a PNG, JPEG or WebP image")
	}
	switch mime {
	case "image/webp":
		w, h, err = webpSize(b)
		if err != nil {
			return "", 0, 0, err
		}
	default:
		cfg, _, derr := image.DecodeConfig(bytes.NewReader(b))
		if derr != nil {
			return "", 0, 0, fmt.Errorf("the image header is damaged: %w", derr)
		}
		w, h = cfg.Width, cfg.Height
	}
	if w < 1 || h < 1 || w > MaxDimension || h > MaxDimension {
		return "", 0, 0, fmt.Errorf("the image is %dx%d; sides must be 1 to %d pixels", w, h, MaxDimension)
	}
	if int64(w)*int64(h) > MaxPixels {
		return "", 0, 0, fmt.Errorf("the image is %dx%d (%d megapixels); at most %d megapixels are accepted", w, h, int64(w)*int64(h)>>20, MaxPixels>>20)
	}
	return mime, w, h, nil
}

func webpSize(b []byte) (int, int, error) {
	bad := errors.New("the WebP header is damaged")
	if len(b) < 30 {
		return 0, 0, bad
	}
	switch string(b[12:16]) {
	case "VP8 ":
		if len(b) < 30 || b[23] != 0x9d || b[24] != 0x01 || b[25] != 0x2a {
			return 0, 0, bad
		}
		return int(binary.LittleEndian.Uint16(b[26:28]) & 0x3fff), int(binary.LittleEndian.Uint16(b[28:30]) & 0x3fff), nil
	case "VP8L":
		if b[20] != 0x2f {
			return 0, 0, bad
		}
		v := binary.LittleEndian.Uint32(b[21:25])
		return int(v&0x3fff) + 1, int((v>>14)&0x3fff) + 1, nil
	case "VP8X":
		w := int(b[24]) | int(b[25])<<8 | int(b[26])<<16
		h := int(b[27]) | int(b[28])<<8 | int(b[29])<<16
		return w + 1, h + 1, nil
	}
	return 0, 0, bad
}

func decodeImage(data, claimed string, maxBytes int) ([]byte, string, int, int, error) {
	if len(data) > base64.StdEncoding.EncodedLen(maxBytes) {
		return nil, "", 0, 0, apierr.New(http.StatusRequestEntityTooLarge, "image_too_large", fmt.Sprintf("the image is larger than %d KB", maxBytes>>10), "Capture a smaller area or lower the browser zoom.")
	}
	raw, err := base64.StdEncoding.Strict().DecodeString(data)
	if err != nil {
		return nil, "", 0, 0, apierr.Validation("image.data is not valid base64", "")
	}
	if len(raw) > maxBytes {
		return nil, "", 0, 0, apierr.New(http.StatusRequestEntityTooLarge, "image_too_large", fmt.Sprintf("the image is larger than %d KB", maxBytes>>10), "Capture a smaller area or lower the browser zoom.")
	}
	mime, w, h, err := SniffImage(raw)
	if err != nil {
		return nil, "", 0, 0, apierr.Validation("the attachment is not an accepted image: "+err.Error(), "Use a PNG, JPEG or WebP image.")
	}
	if claimed != mime {
		return nil, "", 0, 0, apierr.Validation("the image content is "+mime+" but it was declared as "+claimed, "")
	}
	return raw, mime, w, h, nil
}

// ---- context scrubbing ----

var secretKey = regexp.MustCompile(`(?i)secret|passw|token|credential|api.?key|private.?key|bearer|connection.?string|dsn|authorization|cookie|session`)
var secretValue = regexp.MustCompile(`(?i)(bearer\s+[a-z0-9._~+/=-]{8,}|eyJ[a-zA-Z0-9_-]{8,}\.[a-zA-Z0-9_-]{8,}\.[a-zA-Z0-9_-]*|nbl_[a-z0-9]{8,}|-----BEGIN [A-Z ]*PRIVATE KEY-----|\b(?:sk|pk|ghp|gho|xox[bap])[-_][A-Za-z0-9_-]{16,})`)

// Scrub is the server's second line of defence: the client already masks, the server blanks any value under a secret-like key and
// any string that looks like a token, at every depth, whatever the client sent.
func Scrub(v any, depth int) any {
	if depth > 10 {
		return "***"
	}
	switch t := v.(type) {
	case map[string]any:
		out := make(map[string]any, len(t))
		for k, x := range t {
			if secretKey.MatchString(k) && x != nil && x != "" {
				out[k] = "***"
				continue
			}
			out[k] = Scrub(x, depth+1)
		}
		return out
	case []any:
		out := make([]any, len(t))
		for i, x := range t {
			out[i] = Scrub(x, depth+1)
		}
		return out
	case string:
		return secretValue.ReplaceAllString(t, "***")
	}
	return v
}

// ---- submit ----

// Submit stores a feedback item of the caller. Any signed-in user may do it; the rate limit is per user.
func (s *Service) Submit(ctx context.Context, rq SubmitRequest) (*Item, error) {
	p, err := s.principal(ctx)
	if err != nil {
		return nil, err
	}
	// A person sends feedback from a signed-in session. An API token, an OAuth grant (an automation or an MCP client) and a static operator
	// token (AuthUnset: dev tokens, operator configured principals; R38-02) are refused whatever their scopes, so a leaked read or static
	// token cannot fill the inbox (X26.2). Test mode and the proxy authenticator build sessions (AuthSession), so they are unaffected.
	if p.AuthMethod != tenant.AuthSession {
		s.audit(ctx, "feedback.submit", "", "denied", map[string]any{"reason": "not_a_session"})
		return nil, apierr.Forbidden("session_required", "feedback can only be sent from a signed-in session, not with an API token", "Sign in to the web app and send it from there.")
	}
	lim := s.limits(ctx)
	if !lim.Enabled {
		return nil, apierr.Forbidden("feedback_disabled", "feedback is switched off by the operator", "Set "+KeyEnabled+" to true to allow it.")
	}
	if !oneOf(rq.Category, Categories) {
		return nil, apierr.Validation("category must be bug, idea or question", "")
	}
	text := strings.TrimSpace(rq.Text)
	if text == "" || utf8.RuneCountInString(text) > MaxTextRunes || !utf8.ValidString(text) {
		return nil, apierr.Validation(fmt.Sprintf("text must be 1 to %d characters", MaxTextRunes), "")
	}
	if len(rq.Route) > maxRouteLen || !strings.HasPrefix(rq.Route, "/") || strings.ContainsAny(rq.Route, "\r\n\x00") {
		return nil, apierr.Validation("route must be a path starting with /", "")
	}
	var img, thumb []byte
	var imime, tmime string
	var iw, ih int
	if rq.Image != nil {
		if img, imime, iw, ih, err = decodeImage(rq.Image.Data, rq.Image.Mime, lim.ImageMaxKB<<10); err != nil {
			return nil, err
		}
	}
	if rq.Thumbnail != nil {
		if rq.Image == nil {
			return nil, apierr.Validation("a thumbnail needs an image", "")
		}
		var tw, th int
		if thumb, tmime, tw, th, err = decodeImage(rq.Thumbnail.Data, rq.Thumbnail.Mime, MaxThumbBytes); err != nil {
			return nil, err
		}
		if tw > MaxThumbSide || th > MaxThumbSide {
			return nil, apierr.Validation(fmt.Sprintf("the thumbnail is %dx%d; at most %d pixels on a side", tw, th, MaxThumbSide), "Send a smaller preview.")
		}
	}
	var ctxJSON string
	if len(rq.Context) > 0 && string(rq.Context) != "null" {
		var v any
		if err := json.Unmarshal(rq.Context, &v); err != nil {
			return nil, apierr.Validation("context is not valid JSON", "")
		}
		if _, ok := v.(map[string]any); !ok {
			return nil, apierr.Validation("context must be an object", "")
		}
		b, _ := json.Marshal(Scrub(v, 0))
		if len(b) > MaxContext {
			return nil, apierr.New(http.StatusRequestEntityTooLarge, "context_too_large", fmt.Sprintf("the page context is larger than %d KB", MaxContext>>10), "Send less page data.")
		}
		ctxJSON = string(b)
	}
	add := int64(len(img) + len(thumb))
	id, now := newID("fb_"), s.o.Now().UTC().Format(time.RFC3339)
	name := p.Name
	if name == "" {
		name = p.UserID
	}
	if len(name) > 120 {
		name = name[:120]
	}
	// Quota check, rate token and insert are one step: the lock orders concurrent submits in this process and the
	// transaction keeps the check and the insert together. The rate token is spent only after the quota check passed (R36-04).
	s.sub.Lock()
	err = func() error {
		tx, err := s.db.BeginTx(ctx, nil)
		if err != nil {
			return err
		}
		defer tx.Rollback()
		var n, un int
		var used, uused int64
		if err := tx.QueryRowContext(ctx, `SELECT COUNT(*), COALESCE(SUM(blob_bytes),0), COALESCE(SUM(user_id = ?),0), COALESCE(SUM(CASE WHEN user_id = ? THEN blob_bytes ELSE 0 END),0) FROM feedback WHERE tenant = ?`,
			p.UserID, p.UserID, p.TenantID).Scan(&n, &used, &un, &uused); err != nil {
			return err
		}
		if n >= lim.MaxItems || used+add > int64(lim.QuotaMB)<<20 {
			s.audit(ctx, "feedback.submit", "", "denied", map[string]any{"reason": "quota"})
			return apierr.New(http.StatusUnprocessableEntity, "feedback_quota_exceeded", "this workspace has reached its feedback storage limit", "An admin can delete handled feedback to free space.")
		}
		if (lim.UserMaxItems > 0 && un >= lim.UserMaxItems) || (lim.UserQuotaMB > 0 && uused+add > int64(lim.UserQuotaMB)<<20) {
			s.audit(ctx, "feedback.submit", "", "denied", map[string]any{"reason": "user_quota"})
			return apierr.New(http.StatusUnprocessableEntity, "feedback_user_quota_exceeded", "you have reached the limit of stored feedback for one person", "Wait until an admin has handled your earlier feedback.")
		}
		if err := s.takeToken(p, lim, s.o.Now()); err != nil {
			s.audit(ctx, "feedback.submit", "", "denied", map[string]any{"reason": "rate_limited"})
			return err
		}
		_, err = tx.ExecContext(ctx, `INSERT INTO feedback(tenant,id,user_id,user_name,category,text,route,status,image,image_mime,image_w,image_h,thumb,thumb_mime,context,blob_bytes,created_at,updated_at)
			VALUES(?,?,?,?,?,?,?,'new',?,?,?,?,?,?,?,?,?,?)`, p.TenantID, id, p.UserID, name, rq.Category, text, rq.Route, nilIfEmpty(img), imime, iw, ih, nilIfEmpty(thumb), tmime, ctxJSON, add, now, now)
		if err != nil {
			return err
		}
		return tx.Commit()
	}()
	s.sub.Unlock()
	if err != nil {
		return nil, err
	}
	// The text is never written to the audit log (it may contain anything a person typed): only sizes and flags.
	s.audit(ctx, "feedback.submit", id, "ok", map[string]any{"category": rq.Category, "chars": utf8.RuneCountInString(text), "image": imime != "", "imageBytes": len(img), "context": ctxJSON != ""})
	return s.item(ctx, p, id, true, false)
}

func nilIfEmpty(b []byte) any {
	if len(b) == 0 {
		return nil
	}
	return b
}

func (s *Service) takeToken(p tenant.Principal, lim Limits, now time.Time) error {
	if lim.RatePerHour <= 0 {
		return nil
	}
	k := p.TenantID + "/" + p.UserID
	s.mu.Lock()
	defer s.mu.Unlock()
	cut := now.Add(-time.Hour)
	s.prune(now)
	h := s.hit[k][:0:0]
	for _, t := range s.hit[k] {
		if t.After(cut) {
			h = append(h, t)
		}
	}
	if len(h) >= lim.RatePerHour {
		s.hit[k] = h
		return apierr.RateLimited(fmt.Sprintf("you can send %d feedback items per hour", lim.RatePerHour), "Try again later.", h[0].Add(time.Hour).Sub(now))
	}
	s.hit[k] = append(h, now)
	return nil
}

// prune drops rate windows that have no hit inside the last hour, at most once a minute, and keeps the map bounded
// (R36-07). The caller holds s.mu.
func (s *Service) prune(now time.Time) {
	if len(s.hit) <= maxRateKeys && now.Sub(s.lastPrune) < time.Minute {
		return
	}
	s.lastPrune = now
	cut := now.Add(-time.Hour)
	for k, ts := range s.hit {
		if len(ts) == 0 || !ts[len(ts)-1].After(cut) {
			delete(s.hit, k)
		}
	}
	for len(s.hit) > maxRateKeys { // still too many live windows: drop the ones whose last hit is oldest
		var ok string
		var ot time.Time
		for k, ts := range s.hit {
			if l := ts[len(ts)-1]; ok == "" || l.Before(ot) {
				ok, ot = k, l
			}
		}
		delete(s.hit, ok)
	}
}

// ---- read ----

func dataURL(mime string, b []byte) string {
	if len(b) == 0 || !oneOf(mime, []string{"image/png", "image/jpeg", "image/webp"}) {
		return ""
	}
	return "data:" + mime + ";base64," + base64.StdEncoding.EncodeToString(b)
}

type row struct {
	Item
	img, thumb          []byte
	imime, tmime, ctxJS string
}

const baseCols = `id, user_id, user_name, category, text, route, status, image_mime, image_w, image_h, image IS NOT NULL, context <> '', created_at, updated_at`

func scanRow(r interface{ Scan(...any) error }, withThumb bool) (*row, error) {
	var x row
	var hasImg, hasCtx bool
	dst := []any{&x.ID, &x.SubmittedBy, &x.Submitter, &x.Category, &x.Text, &x.Route, &x.Status, &x.imime, &x.ImageWidth, &x.ImageHeight, &hasImg, &hasCtx, &x.CreatedAt, &x.UpdatedAt}
	if withThumb {
		dst = append(dst, &x.thumb, &x.tmime)
	}
	if err := r.Scan(dst...); err != nil {
		return nil, err
	}
	x.HasImage, x.HasContext = hasImg, hasCtx
	if withThumb {
		x.Thumbnail = dataURL(x.tmime, x.thumb)
	}
	return &x, nil
}

// item loads one item. Non-admins get only their own and no comments. withImage adds the full image and the context.
func (s *Service) item(ctx context.Context, p tenant.Principal, id string, withImage, comments bool) (*Item, error) {
	q := `SELECT ` + baseCols + `, thumb, thumb_mime FROM feedback WHERE tenant = ? AND id = ?`
	args := []any{p.TenantID, id}
	admin := p.HasScope("admin")
	if !admin {
		q += ` AND user_id = ?`
		args = append(args, p.UserID)
	}
	x, err := scanRow(s.db.QueryRowContext(ctx, q, args...), true)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, apierr.NotFound("no such feedback", "")
	}
	if err != nil {
		return nil, err
	}
	if withImage {
		var img []byte
		var cj string
		if err := s.db.QueryRowContext(ctx, `SELECT image, context FROM feedback WHERE tenant = ? AND id = ?`, p.TenantID, id).Scan(&img, &cj); err != nil {
			return nil, err
		}
		x.Image = dataURL(x.imime, img)
		if cj != "" {
			var v any
			if json.Unmarshal([]byte(cj), &v) == nil {
				x.Context = v
			}
		}
	}
	if comments && admin {
		rows, err := s.db.QueryContext(ctx, `SELECT id, author_name, text, created_at FROM feedback_comments WHERE tenant = ? AND feedback_id = ? ORDER BY created_at, id`, p.TenantID, id)
		if err != nil {
			return nil, err
		}
		defer rows.Close()
		for rows.Next() {
			var c Comment
			if err := rows.Scan(&c.ID, &c.Author, &c.Text, &c.CreatedAt); err != nil {
				return nil, err
			}
			x.Comments = append(x.Comments, c)
		}
	}
	return &x.Item, nil
}

// Get returns one item (admin: any of the tenant, with comments; others: their own).
func (s *Service) Get(ctx context.Context, id string, withImage bool) (*Item, error) {
	p, err := s.principal(ctx)
	if err != nil {
		return nil, err
	}
	it, err := s.item(ctx, p, id, withImage, true)
	if err == nil && withImage && p.HasScope("admin") && (it.Image != "" || it.Context != nil) && p.UserID != it.SubmittedBy {
		// R36-06: screenshots and page context can hold customer data; record who read what (never the content).
		kinds := []string{}
		if it.Image != "" {
			kinds = append(kinds, "screenshot")
		}
		if it.Context != nil {
			kinds = append(kinds, "context")
		}
		s.audit(ctx, "feedback.view", id, "ok", map[string]any{"kinds": kinds, "owner": it.SubmittedBy})
	}
	return it, err
}

// ListQuery filters the list.
type ListQuery struct {
	Status, Category, Q, Cursor string
	Limit                       int
}

func likeEscape(q string) string {
	return strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`).Replace(q)
}

// List returns items newest first: for an admin all of the tenant, for anyone else their own.
func (s *Service) List(ctx context.Context, q ListQuery) (*Page, error) {
	p, err := s.principal(ctx)
	if err != nil {
		return nil, err
	}
	if q.Status != "" && !oneOf(q.Status, Statuses) {
		return nil, apierr.Validation("status must be new, triaged, done or wont-fix", "")
	}
	if q.Category != "" && !oneOf(q.Category, Categories) {
		return nil, apierr.Validation("category must be bug, idea or question", "")
	}
	if q.Limit <= 0 || q.Limit > 200 {
		q.Limit = 50
	}
	scope := ` WHERE tenant = ?`
	sargs := []any{p.TenantID}
	if !p.HasScope("admin") {
		scope += ` AND user_id = ?`
		sargs = append(sargs, p.UserID)
	}
	where, args := scope, append([]any{}, sargs...)
	if q.Status != "" {
		where += ` AND status = ?`
		args = append(args, q.Status)
	}
	if q.Category != "" {
		where += ` AND category = ?`
		args = append(args, q.Category)
	}
	if t := strings.TrimSpace(q.Q); t != "" {
		if len(t) > 100 {
			t = t[:100]
		}
		like := "%" + likeEscape(t) + "%"
		where += ` AND (text LIKE ? ESCAPE '\' OR user_name LIKE ? ESCAPE '\' OR route LIKE ? ESCAPE '\')`
		args = append(args, like, like, like)
	}
	if q.Cursor != "" {
		raw, err := base64.RawURLEncoding.DecodeString(q.Cursor)
		ts, id, ok := strings.Cut(string(raw), "|")
		if err != nil || !ok {
			return nil, apierr.Validation("cursor is not valid", "")
		}
		where += ` AND (created_at < ? OR (created_at = ? AND id > ?))`
		args = append(args, ts, ts, id)
	}
	rows, err := s.db.QueryContext(ctx, `SELECT `+baseCols+`, thumb, thumb_mime FROM feedback`+where+` ORDER BY created_at DESC, id LIMIT ?`, append(args, q.Limit+1)...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	pg := &Page{Items: []Item{}}
	for rows.Next() {
		x, err := scanRow(rows, true)
		if err != nil {
			return nil, err
		}
		pg.Items = append(pg.Items, x.Item)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if len(pg.Items) > q.Limit {
		pg.Items = pg.Items[:q.Limit]
		last := pg.Items[q.Limit-1]
		pg.NextCursor = base64.RawURLEncoding.EncodeToString([]byte(last.CreatedAt + "|" + last.ID))
	}
	cr, err := s.db.QueryContext(ctx, `SELECT status, COUNT(*) FROM feedback`+scope+` GROUP BY status`, sargs...)
	if err != nil {
		return nil, err
	}
	defer cr.Close()
	for cr.Next() {
		var st string
		var n int
		if err := cr.Scan(&st, &n); err != nil {
			return nil, err
		}
		switch st {
		case "new":
			pg.Counts.New = n
		case "triaged":
			pg.Counts.Triaged = n
		case "done":
			pg.Counts.Done = n
		case "wont-fix":
			pg.Counts.WontFix = n
		}
		pg.Counts.Total += n
	}
	return pg, cr.Err()
}

// ---- admin changes ----

// Update changes the status and/or adds a comment (admin).
func (s *Service) Update(ctx context.Context, id string, rq UpdateRequest) (*Item, error) {
	p, err := s.admin(ctx)
	if err != nil {
		return nil, err
	}
	cm := strings.TrimSpace(rq.Comment)
	if rq.Status == "" && cm == "" {
		return nil, apierr.Validation("send a status, a comment or both", "")
	}
	if rq.Status != "" && !oneOf(rq.Status, Statuses) {
		return nil, apierr.Validation("status must be new, triaged, done or wont-fix", "")
	}
	if utf8.RuneCountInString(cm) > MaxCommentRune || !utf8.ValidString(cm) {
		return nil, apierr.Validation(fmt.Sprintf("a comment is at most %d characters", MaxCommentRune), "")
	}
	var one int
	if err := s.db.QueryRowContext(ctx, `SELECT 1 FROM feedback WHERE tenant = ? AND id = ?`, p.TenantID, id).Scan(&one); errors.Is(err, sql.ErrNoRows) {
		return nil, apierr.NotFound("no such feedback", "")
	} else if err != nil {
		return nil, err
	}
	now := s.o.Now().UTC().Format(time.RFC3339)
	if rq.Status != "" {
		if _, err := s.db.ExecContext(ctx, `UPDATE feedback SET status = ?, updated_at = ? WHERE tenant = ? AND id = ?`, rq.Status, now, p.TenantID, id); err != nil {
			return nil, err
		}
		s.audit(ctx, "feedback.status", id, "ok", map[string]any{"status": rq.Status})
	}
	if cm != "" {
		name := p.Name
		if name == "" {
			name = p.UserID
		}
		if _, err := s.db.ExecContext(ctx, `INSERT INTO feedback_comments(tenant,feedback_id,id,author_id,author_name,text,created_at) VALUES(?,?,?,?,?,?,?)`, p.TenantID, id, newID("c_"), p.UserID, name, cm, now); err != nil {
			return nil, err
		}
		if _, err := s.db.ExecContext(ctx, `UPDATE feedback SET updated_at = ? WHERE tenant = ? AND id = ?`, now, p.TenantID, id); err != nil {
			return nil, err
		}
		s.audit(ctx, "feedback.comment", id, "ok", map[string]any{"chars": utf8.RuneCountInString(cm)})
	}
	return s.item(ctx, p, id, false, true)
}

// Delete removes an item and its comments (admin).
func (s *Service) Delete(ctx context.Context, id string) error {
	p, err := s.admin(ctx)
	if err != nil {
		return err
	}
	res, err := s.db.ExecContext(ctx, `DELETE FROM feedback WHERE tenant = ? AND id = ?`, p.TenantID, id)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return apierr.NotFound("no such feedback", "")
	}
	s.db.ExecContext(ctx, `DELETE FROM feedback_comments WHERE tenant = ? AND feedback_id = ?`, p.TenantID, id)
	s.audit(ctx, "feedback.delete", id, "ok", nil)
	return nil
}

// csvSafe stops a spreadsheet from running a cell as a formula.
func csvSafe(v string) string {
	if v != "" && strings.ContainsRune("=+-@\t\r", rune(v[0])) {
		return "'" + v
	}
	return v
}

// Export returns every item of the tenant as CSV (no images, no page context) (admin).
func (s *Service) Export(ctx context.Context) (map[string]any, error) {
	p, err := s.admin(ctx)
	if err != nil {
		return nil, err
	}
	rows, err := s.db.QueryContext(ctx, `SELECT id, created_at, category, status, user_name, route, text, image IS NOT NULL FROM feedback WHERE tenant = ? ORDER BY created_at DESC, id`, p.TenantID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var buf bytes.Buffer
	w := csv.NewWriter(&buf)
	w.Write([]string{"id", "created_at", "category", "status", "submitter", "route", "text", "has_screenshot"})
	n := 0
	for rows.Next() {
		var id, at, cat, st, who, route, text string
		var img bool
		if err := rows.Scan(&id, &at, &cat, &st, &who, &route, &text, &img); err != nil {
			return nil, err
		}
		w.Write([]string{id, at, cat, st, csvSafe(who), csvSafe(route), csvSafe(text), strconv.FormatBool(img)})
		n++
	}
	w.Flush()
	s.audit(ctx, "feedback.export", "", "ok", map[string]any{"rows": n})
	return map[string]any{"filename": "feedback-" + s.o.Now().UTC().Format("20060102") + ".csv", "mediaType": "text/csv", "content": buf.String(), "rows": n}, nil
}

// ---- HTTP ----

func decode[T any](b json.RawMessage) (T, error) {
	var v T
	if len(b) == 0 {
		return v, apierr.Validation("a JSON body is required", "")
	}
	if err := json.Unmarshal(b, &v); err != nil {
		return v, apierr.Validation("the request body does not match the schema", err.Error())
	}
	return v, nil
}

// Module serves the feedback operations.
func (s *Service) Module() httpapi.Module {
	return httpapi.Module{Name: "feedback", Handlers: map[string]httpapi.Handler{
		"feedbackSubmit": func(ctx context.Context, r *httpapi.Request) (any, error) {
			rq, err := decode[SubmitRequest](r.Body)
			if err != nil {
				return nil, err
			}
			if r.DryRun {
				return nil, apierr.Validation("feedback has no dry run", "")
			}
			return s.Submit(ctx, rq)
		},
		"feedbackList": func(ctx context.Context, r *httpapi.Request) (any, error) {
			lim, _ := strconv.Atoi(r.Query.Get("limit"))
			return s.List(ctx, ListQuery{Status: r.Query.Get("status"), Category: r.Query.Get("category"), Q: r.Query.Get("q"), Cursor: r.Query.Get("cursor"), Limit: lim})
		},
		"feedbackGet": func(ctx context.Context, r *httpapi.Request) (any, error) {
			return s.Get(ctx, r.Path["id"], r.Query.Get("image") == "true")
		},
		"feedbackUpdate": func(ctx context.Context, r *httpapi.Request) (any, error) {
			rq, err := decode[UpdateRequest](r.Body)
			if err != nil {
				return nil, err
			}
			return s.Update(ctx, r.Path["id"], rq)
		},
		"feedbackDelete": func(ctx context.Context, r *httpapi.Request) (any, error) {
			if r.DryRun {
				return nil, nil
			}
			return nil, s.Delete(ctx, r.Path["id"])
		},
		"feedbackExport": func(ctx context.Context, r *httpapi.Request) (any, error) { return s.Export(ctx) },
	}}
}

// CountUser is what EraseUser would delete, as a number of items (R150-01).
func (s *Service) CountUser(ctx context.Context, tenantID, userID string) (map[string]int, error) {
	var n int
	if err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM feedback WHERE tenant=? AND user_id=?`, tenantID, userID).Scan(&n); err != nil {
		return nil, err
	}
	return map[string]int{"feedbackItems": n}, nil
}

// EraseUser is the erasure hook of a removed person (S-029, R143-02): their feedback items (text, screenshot, context and the comments under
// them) and the comments they wrote on other items are deleted.
func (s *Service) EraseUser(ctx context.Context, tenantID, userID string) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	for _, st := range []struct {
		q    string
		args []any
	}{
		{`DELETE FROM feedback_comments WHERE tenant=? AND feedback_id IN (SELECT id FROM feedback WHERE tenant=? AND user_id=?)`, []any{tenantID, tenantID, userID}},
		{`DELETE FROM feedback_comments WHERE tenant=? AND author_id=?`, []any{tenantID, userID}},
		{`DELETE FROM feedback WHERE tenant=? AND user_id=?`, []any{tenantID, userID}},
	} {
		if _, err := tx.ExecContext(ctx, st.q, st.args...); err != nil {
			return err
		}
	}
	return tx.Commit()
}
