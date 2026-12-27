package feedback

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"image"
	"image/color"
	"image/jpeg"
	"image/png"
	"net/http"
	"os"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"nebula.dev/nebula/core/server/apierr"
	"nebula.dev/nebula/core/server/audit"
	"nebula.dev/nebula/core/server/tenant"
)

type rec struct {
	mu sync.Mutex
	es []audit.Entry
}

func (r *rec) Record(_ context.Context, e audit.Entry) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.es = append(r.es, e)
	return nil
}

func who(t, u string, admin bool) context.Context {
	sc := []string{"read", "write"}
	if admin {
		sc = []string{"admin"}
	}
	return tenant.WithPrincipal(context.Background(), tenant.Principal{TenantID: t, UserID: u, Name: u, Scopes: sc, AuthMethod: tenant.AuthSession})
}

func pngBytes(w, h int) []byte {
	im := image.NewRGBA(image.Rect(0, 0, w, h))
	im.Set(0, 0, color.White)
	var b bytes.Buffer
	png.Encode(&b, im)
	return b.Bytes()
}

func b64(b []byte) string { return base64.StdEncoding.EncodeToString(b) }

func newSvc(t *testing.T, mod func(*Limits)) (*Service, *rec, *time.Time) {
	t.Helper()
	a := &rec{}
	now := time.Date(2026, 12, 27, 10, 0, 0, 0, time.UTC)
	lim := DefaultLimits()
	if mod != nil {
		mod(&lim)
	}
	s, err := Open("", Options{Audit: a, Limits: func(context.Context) Limits { return lim }, Now: func() time.Time { return now }})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	return s, a, &now
}

func req(text string) SubmitRequest {
	return SubmitRequest{Category: "bug", Text: text, Route: "/explorer"}
}

func code(err error) string {
	if ae, ok := err.(*apierr.Error); ok {
		return ae.Code
	}
	if err != nil {
		return err.Error()
	}
	return ""
}

func TestSubmitAndAuthzMatrix(t *testing.T) {
	s, _, _ := newSvc(t, nil)
	alice, bob, admin, other := who("A", "alice", false), who("A", "bob", false), who("A", "root", true), who("B", "carol", true)
	r := req("the chart is empty")
	r.Image = &Image{Mime: "image/png", Data: b64(pngBytes(8, 8)), Width: 8, Height: 8}
	r.Thumbnail = &Thumb{Mime: "image/png", Data: b64(pngBytes(4, 4))}
	r.Context = json.RawMessage(`{"route":"/explorer","theme":"dark"}`)
	it, err := s.Submit(alice, r)
	if err != nil || it.Status != "new" || !it.HasImage || !it.HasContext || !strings.HasPrefix(it.Thumbnail, "data:image/png;base64,") {
		t.Fatalf("submit: %+v %v", it, err)
	}
	if _, err := s.Submit(bob, req("bob's idea")); err != nil {
		t.Fatal(err)
	}
	// unauthenticated
	if _, err := s.Submit(context.Background(), req("x")); err == nil {
		t.Fatal("anonymous submit must fail")
	}
	// admin sees all, a user only their own, another tenant sees nothing
	for _, c := range []struct {
		name string
		ctx  context.Context
		want int
	}{{"admin", admin, 2}, {"alice", alice, 1}, {"bob", bob, 1}, {"other tenant admin", other, 0}} {
		pg, err := s.List(c.ctx, ListQuery{})
		if err != nil || len(pg.Items) != c.want || pg.Counts.Total != c.want {
			t.Errorf("%s: %d items counts %+v err %v, want %d", c.name, len(pg.Items), pg.Counts, err, c.want)
		}
	}
	if _, err := s.Get(bob, it.ID, false); code(err) != "not_found" {
		t.Errorf("bob reading alice's item: %v", err)
	}
	if _, err := s.Get(other, it.ID, false); code(err) != "not_found" {
		t.Errorf("other tenant reading: %v", err)
	}
	g, err := s.Get(alice, it.ID, true)
	if err != nil || g.Image == "" || g.Context == nil {
		t.Fatalf("own get: %+v %v", g, err)
	}
	if g2, _ := s.Get(alice, it.ID, false); g2.Image != "" {
		t.Error("image must only come with image=true")
	}
	// admin-only operations
	for name, f := range map[string]func(ctx context.Context) error{
		"update": func(ctx context.Context) error { _, e := s.Update(ctx, it.ID, UpdateRequest{Status: "done"}); return e },
		"delete": func(ctx context.Context) error { return s.Delete(ctx, it.ID) },
		"export": func(ctx context.Context) error { _, e := s.Export(ctx); return e },
	} {
		if code(f(alice)) != "insufficient_scope" {
			t.Errorf("%s by a user must be forbidden", name)
		}
		if name != "export" && code(f(other)) != "not_found" {
			t.Errorf("%s across tenants must be not_found, got %v", name, f(other))
		}
	}
}

func TestStatusCommentsAndCountsHideComments(t *testing.T) {
	s, a, _ := newSvc(t, nil)
	alice, admin := who("A", "alice", false), who("A", "root", true)
	it, _ := s.Submit(alice, req("hello"))
	u, err := s.Update(admin, it.ID, UpdateRequest{Status: "triaged", Comment: "looking"})
	if err != nil || u.Status != "triaged" || len(u.Comments) != 1 {
		t.Fatalf("%+v %v", u, err)
	}
	if g, _ := s.Get(alice, it.ID, false); len(g.Comments) != 0 || g.Status != "triaged" {
		t.Errorf("submitter sees status but never admin comments: %+v", g)
	}
	pg, _ := s.List(admin, ListQuery{Status: "new"})
	if len(pg.Items) != 0 || pg.Counts.Triaged != 1 {
		t.Errorf("filter/counts: %+v", pg)
	}
	if _, err := s.Update(admin, it.ID, UpdateRequest{}); code(err) != "validation_failed" && err == nil {
		t.Error("empty update must fail")
	}
	if _, err := s.Update(admin, it.ID, UpdateRequest{Status: "bogus"}); err == nil {
		t.Error("bad status")
	}
	// audit: no user text anywhere
	for _, e := range a.es {
		b, _ := json.Marshal(e)
		if strings.Contains(string(b), "hello") || strings.Contains(string(b), "looking") {
			t.Errorf("audit entry carries user text: %s", b)
		}
	}
	var acts []string
	for _, e := range a.es {
		acts = append(acts, e.Action)
	}
	if strings.Join(acts, ",") != "feedback.submit,feedback.status,feedback.comment" {
		t.Errorf("audit actions %v", acts)
	}
	if err := s.Delete(admin, it.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Get(admin, it.ID, false); code(err) != "not_found" {
		t.Error("deleted")
	}
}

func TestSearchFilterAndPaging(t *testing.T) {
	s, _, now := newSvc(t, func(l *Limits) { l.RatePerHour = 0 })
	admin := who("A", "root", true)
	for i, tx := range []string{"alpha 100%", "beta", "gamma_x"} {
		*now = now.Add(time.Minute)
		r := req(tx)
		if i == 1 {
			r.Category = "idea"
		}
		s.Submit(who("A", "u"+string(rune('a'+i)), false), r)
	}
	if pg, _ := s.List(admin, ListQuery{Q: "100%"}); len(pg.Items) != 1 {
		t.Errorf("literal percent search: %d", len(pg.Items))
	}
	if pg, _ := s.List(admin, ListQuery{Q: "%"}); len(pg.Items) != 1 {
		t.Errorf("percent must not be a wildcard: %d", len(pg.Items))
	}
	if pg, _ := s.List(admin, ListQuery{Category: "idea"}); len(pg.Items) != 1 || pg.Items[0].Text != "beta" {
		t.Errorf("category filter: %+v", pg.Items)
	}
	p1, _ := s.List(admin, ListQuery{Limit: 2})
	if len(p1.Items) != 2 || p1.NextCursor == "" || p1.Items[0].Text != "gamma_x" {
		t.Fatalf("page 1: %+v", p1)
	}
	p2, err := s.List(admin, ListQuery{Limit: 2, Cursor: p1.NextCursor})
	if err != nil || len(p2.Items) != 1 || p2.Items[0].Text != "alpha 100%" {
		t.Fatalf("page 2: %+v %v", p2, err)
	}
	if _, err := s.List(admin, ListQuery{Cursor: "!!"}); err == nil {
		t.Error("bad cursor")
	}
}

func TestRateLimitPerUser(t *testing.T) {
	s, _, now := newSvc(t, func(l *Limits) { l.RatePerHour = 2 })
	a, b := who("A", "a", false), who("A", "b", false)
	for i := 0; i < 2; i++ {
		if _, err := s.Submit(a, req("x")); err != nil {
			t.Fatal(err)
		}
	}
	_, err := s.Submit(a, req("x"))
	ae, ok := err.(*apierr.Error)
	if !ok || ae.Status != http.StatusTooManyRequests || ae.RetryAfter <= 0 {
		t.Fatalf("third must be limited: %v", err)
	}
	if _, err := s.Submit(b, req("x")); err != nil {
		t.Errorf("another user is not limited: %v", err)
	}
	*now = now.Add(61 * time.Minute)
	if _, err := s.Submit(a, req("x")); err != nil {
		t.Errorf("window slid: %v", err)
	}
}

func TestImageValidation(t *testing.T) {
	s, _, _ := newSvc(t, func(l *Limits) { l.RatePerHour = 0; l.ImageMaxKB = 16 })
	u := who("A", "u", false)
	good := pngBytes(4, 4)
	var jb bytes.Buffer
	jpeg.Encode(&jb, image.NewRGBA(image.Rect(0, 0, 3, 3)), nil)
	html := []byte("<html><script>alert(1)</script></html>")
	svg := []byte(`<svg xmlns="http://www.w3.org/2000/svg" onload="alert(1)"/>`)
	big := append(append([]byte{}, good...), make([]byte, 20<<10)...)
	fake := append([]byte("\x89PNG\r\n\x1a\n"), []byte("garbage")...)
	huge := pngBytes(9000, 2)
	cases := []struct {
		name, mime string
		b          []byte
		want       string
	}{
		{"ok png", "image/png", good, ""}, {"ok jpeg", "image/jpeg", jb.Bytes(), ""},
		{"html as png", "image/png", html, "validation_failed"}, {"svg as png", "image/png", svg, "validation_failed"},
		{"png declared jpeg", "image/jpeg", good, "validation_failed"}, {"too big", "image/png", big, "image_too_large"},
		{"damaged header", "image/png", fake, "validation_failed"}, {"dimension cap", "image/png", huge, "validation_failed"},
	}
	for _, c := range cases {
		r := req("x")
		r.Image = &Image{Mime: c.mime, Data: b64(c.b), Width: 1, Height: 1}
		_, err := s.Submit(u, r)
		if got := code(err); got != c.want {
			t.Errorf("%s: got %q want %q (%v)", c.name, got, c.want, err)
		}
	}
	r := req("x")
	r.Image = &Image{Mime: "image/png", Data: "not base64!!", Width: 1, Height: 1}
	if _, err := s.Submit(u, r); code(err) != "validation_failed" {
		t.Errorf("bad base64: %v", err)
	}
	r = req("x")
	r.Thumbnail = &Thumb{Mime: "image/png", Data: b64(good)}
	if _, err := s.Submit(u, r); code(err) != "validation_failed" {
		t.Errorf("thumbnail without image: %v", err)
	}
}

func TestWebPSniff(t *testing.T) {
	// VP8X lossless-free minimal header: 100x50
	b := []byte("RIFF\x00\x00\x00\x00WEBPVP8X\x0a\x00\x00\x00\x00\x00\x00\x00\x63\x00\x00\x31\x00\x00")
	m, w, h, err := SniffImage(b)
	if err != nil || m != "image/webp" || w != 100 || h != 50 {
		t.Fatalf("%s %d %d %v", m, w, h, err)
	}
	if _, _, _, err := SniffImage([]byte("RIFF\x00\x00\x00\x00WAVEfmt xxxxxxxxxxxxxxxx")); err == nil {
		t.Error("WAV is not WebP")
	}
}

func TestQuotaAndItemCap(t *testing.T) {
	s, _, _ := newSvc(t, func(l *Limits) { l.RatePerHour = 0; l.MaxItems = 2 })
	u := who("A", "u", false)
	for i := 0; i < 2; i++ {
		if _, err := s.Submit(u, req("x")); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := s.Submit(u, req("x")); code(err) != "feedback_quota_exceeded" {
		t.Errorf("item cap: %v", err)
	}
	if _, err := s.Submit(who("B", "u", false), req("x")); err != nil {
		t.Errorf("another tenant has its own quota: %v", err)
	}
	s2, _, _ := newSvc(t, func(l *Limits) { l.RatePerHour = 0; l.QuotaMB = 1 })
	r := req("x")
	r.Image = &Image{Mime: "image/png", Data: b64(pngBytes(4, 4)), Width: 4, Height: 4}
	if _, err := s2.Submit(u, r); err != nil {
		t.Fatal(err)
	}
	s2.db.Exec(`UPDATE feedback SET blob_bytes = ?`, 1<<20)
	if _, err := s2.Submit(u, r); code(err) != "feedback_quota_exceeded" {
		t.Errorf("byte quota: %v", err)
	}
}

func TestInputLimitsAndDisabled(t *testing.T) {
	s, _, _ := newSvc(t, func(l *Limits) { l.RatePerHour = 0 })
	u := who("A", "u", false)
	for name, r := range map[string]SubmitRequest{
		"empty":    {Category: "bug", Text: "  ", Route: "/"},
		"long":     {Category: "bug", Text: strings.Repeat("é", MaxTextRunes+1), Route: "/"},
		"category": {Category: "rant", Text: "x", Route: "/"},
		"route":    {Category: "bug", Text: "x", Route: "http://evil.example/"},
		"newline":  {Category: "bug", Text: "x", Route: "/a\nb"},
		"ctxarray": {Category: "bug", Text: "x", Route: "/", Context: json.RawMessage(`[1]`)},
	} {
		if _, err := s.Submit(u, r); code(err) != "validation_failed" {
			t.Errorf("%s: %v", name, err)
		}
	}
	r := req("x")
	r.Context = json.RawMessage(`{"a":"` + strings.Repeat("a", MaxContext) + `"}`)
	if _, err := s.Submit(u, r); code(err) != "context_too_large" {
		t.Errorf("context size: %v", err)
	}
	if _, err := s.Submit(u, SubmitRequest{Category: "bug", Text: "<script>alert(1)</script>", Route: "/"}); err != nil {
		t.Errorf("markup is stored as plain text: %v", err)
	}
	pg, _ := s.List(who("A", "root", true), ListQuery{})
	if pg.Items[0].Text != "<script>alert(1)</script>" {
		t.Error("text must be stored verbatim (the UI escapes it)")
	}
	off, _, _ := newSvc(t, func(l *Limits) { l.Enabled = false })
	if _, err := off.Submit(u, req("x")); code(err) != "feedback_disabled" {
		t.Errorf("disabled: %v", err)
	}
}

func TestContextIsScrubbed(t *testing.T) {
	s, _, _ := newSvc(t, nil)
	u := who("A", "u", false)
	r := req("x")
	r.Context = json.RawMessage(`{"snapshot":{"apiToken":"abc","note":"Bearer abcdefghijkl1234","jwt":"eyJhbGciOiJIUzI1NiJ9.eyJzdWIiOiIxIn0.sig","ok":"fine","nested":[{"password":"p"}]}}`)
	it, err := s.Submit(u, r)
	if err != nil {
		t.Fatal(err)
	}
	g, _ := s.Get(u, it.ID, true)
	b, _ := json.Marshal(g.Context)
	for _, bad := range []string{`"abc"`, "abcdefghijkl1234", "eyJhbGci", `"p"`} {
		if strings.Contains(string(b), bad) {
			t.Errorf("secret %s survived: %s", bad, b)
		}
	}
	if !strings.Contains(string(b), "fine") {
		t.Errorf("harmless value lost: %s", b)
	}
}

func TestExportEscapesFormulas(t *testing.T) {
	s, a, _ := newSvc(t, nil)
	s.Submit(who("A", "u", false), req(`=HYPERLINK("http://x","y")`))
	out, err := s.Export(who("A", "root", true))
	if err != nil {
		t.Fatal(err)
	}
	c := out["content"].(string)
	if strings.Contains(c, ",=HYPERLINK") || !strings.Contains(c, `'=HYPERLINK`) {
		t.Errorf("formula not neutralised: %s", c)
	}
	if a.es[len(a.es)-1].Action != "feedback.export" {
		t.Error("export is audited")
	}
}

// The service never makes an outbound request: no HTTP client, no dialing. Text and routes that look like URLs stay inert.
func TestNoOutboundCalls(t *testing.T) {
	b, err := os.ReadFile("service.go")
	if err != nil {
		t.Fatal(err)
	}
	for _, bad := range []string{"http.Get", "http.Client", "http.Post", "net.Dial", "NewRequest"} {
		if bytes.Contains(b, []byte(bad)) {
			t.Errorf("service.go must not use %s", bad)
		}
	}
}

// ---- pass 36 (R36-04..07, X26.2) ----

func whoRole(t, u, role string) context.Context { return whoAuth(t, u, role, tenant.AuthSession) }

func whoAuth(t, u, role string, m tenant.AuthMethod) context.Context {
	return tenant.WithPrincipal(context.Background(), tenant.Principal{TenantID: t, UserID: u, Name: u, Roles: []string{role}, Scopes: []string{"read"}, AuthMethod: m})
}

func TestSubmitNeedsASessionNotAToken(t *testing.T) {
	s, a, _ := newSvc(t, func(l *Limits) { l.RatePerHour = 0 })
	for _, c := range []struct {
		name string
		ctx  context.Context
		want string
	}{
		{"session member", whoRole("A", "u1", "member"), ""},
		{"session viewer", whoRole("A", "u2", "viewer"), ""},
		{"api token read scope", whoAuth("A", "u3", "member", tenant.AuthToken), "session_required"},
		{"oauth grant", whoAuth("A", "u4", "member", tenant.AuthOAuth), "session_required"},
		{"static operator token (R38-02)", whoAuth("A", "u7", "member", tenant.AuthUnset), "session_required"},
		// R37-04: the decision is the typed method, not a role name: a person whose group maps to a role called token or oauth is not locked out
		{"session with a role called token", whoRole("A", "u5", "token"), ""},
		{"session with a role called oauth", whoRole("A", "u6", "oauth"), ""},
		{"no principal", context.Background(), "unauthorized"},
	} {
		_, err := s.Submit(c.ctx, req("hello"))
		if got := code(err); got != c.want && !(c.want == "unauthorized" && err != nil) {
			t.Errorf("%s: got %q want %q", c.name, got, c.want)
		}
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	found := false
	for _, e := range a.es {
		if e.Outcome == "denied" && e.Detail["reason"] == "not_a_session" {
			found = true
		}
	}
	if !found {
		t.Error("the refusal is not audited")
	}
}

func TestPerUserCapInsideTenantQuota(t *testing.T) {
	s, _, _ := newSvc(t, func(l *Limits) { l.RatePerHour = 0; l.UserMaxItems = 3 })
	hog, other := who("A", "hog", false), who("A", "polite", false)
	for i := 0; i < 3; i++ {
		if _, err := s.Submit(hog, req("x")); err != nil {
			t.Fatal(err)
		}
	}
	if err := func() error { _, e := s.Submit(hog, req("x")); return e }(); code(err) != "feedback_user_quota_exceeded" {
		t.Errorf("4th item of one user: %v", err)
	}
	if _, err := s.Submit(other, req("still works")); err != nil {
		t.Errorf("another user is blocked by the hog: %v", err)
	}
	// bytes cap
	s2, _, _ := newSvc(t, func(l *Limits) { l.RatePerHour = 0; l.UserQuotaMB = 1 })
	big := req("pic")
	raw := noisePNG(t, 600, 600) // incompressible: several hundred KB
	big.Image = &Image{Mime: "image/png", Data: b64(raw), Width: 600, Height: 600}
	s2.o.Limits = func(context.Context) Limits {
		l := DefaultLimits()
		l.RatePerHour = 0
		l.UserQuotaMB = 1
		l.ImageMaxKB = 700
		return l
	}
	if len(raw) > 700<<10 || len(raw) < 400<<10 {
		t.Skipf("fixture size %d not in range", len(raw))
	}
	var denied bool
	for i := 0; i < 4; i++ {
		if _, err := s2.Submit(hog, big); err != nil {
			denied = code(err) == "feedback_user_quota_exceeded"
			break
		}
	}
	if !denied {
		t.Error("per user byte cap never reached")
	}
	if _, err := s2.Submit(other, big); err != nil {
		t.Errorf("other user refused: %v", err)
	}
}

func noisePNG(t *testing.T, w, h int) []byte {
	t.Helper()
	im := image.NewNRGBA(image.Rect(0, 0, w, h))
	r := uint32(12345)
	for i := range im.Pix {
		r = r*1664525 + 1013904223
		im.Pix[i] = byte(r >> 24)
	}
	var b bytes.Buffer
	if err := png.Encode(&b, im); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

func TestRateTokenNotSpentOnQuotaDenial(t *testing.T) {
	s, _, _ := newSvc(t, func(l *Limits) { l.RatePerHour = 2; l.UserMaxItems = 1 })
	u := who("A", "u", false)
	if _, err := s.Submit(u, req("one")); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 5; i++ {
		if _, err := s.Submit(u, req("two")); code(err) != "feedback_user_quota_exceeded" {
			t.Fatalf("expected quota denial, got %v", err)
		}
	}
	s.mu.Lock()
	n := len(s.hit["A/u"])
	s.mu.Unlock()
	if n != 1 {
		t.Errorf("rate tokens spent: %d, want 1 (denied submits must not spend one)", n)
	}
}

func TestConcurrentSubmitsRespectTheCaps(t *testing.T) {
	s, _, _ := newSvc(t, func(l *Limits) { l.RatePerHour = 0; l.MaxItems = 5; l.UserMaxItems = 0 })
	var wg sync.WaitGroup
	var mu sync.Mutex
	ok := 0
	for i := 0; i < 40; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			if _, err := s.Submit(who("A", "u"+strings.Repeat("x", i%3), false), req("race")); err == nil {
				mu.Lock()
				ok++
				mu.Unlock()
			}
		}(i)
	}
	wg.Wait()
	if ok != 5 {
		t.Errorf("stored %d items with a cap of 5", ok)
	}
	var n int
	s.db.QueryRow(`SELECT COUNT(*) FROM feedback`).Scan(&n)
	if n != 5 {
		t.Errorf("rows %d", n)
	}
}

func TestOversizedPixelsAndThumbnail(t *testing.T) {
	s, _, _ := newSvc(t, func(l *Limits) { l.RatePerHour = 0 })
	huge := pngGray(t, 4200, 4200) // 17.6 Mpx, tiny file
	r := req("big canvas")
	r.Image = &Image{Mime: "image/png", Data: b64(huge), Width: 4200, Height: 4200}
	if _, err := s.Submit(who("A", "u", false), r); code(err) != "validation_failed" || !strings.Contains(err.Error(), "megapixels") {
		t.Errorf("17 Mpx image: %v", err)
	}
	ok := pngGray(t, 4000, 4000) // 16 Mpx < 16.78
	r.Image = &Image{Mime: "image/png", Data: b64(ok), Width: 4000, Height: 4000}
	if _, err := s.Submit(who("A", "u", false), r); err != nil {
		t.Errorf("16 Mpx image refused: %v", err)
	}
	r = req("fat thumb")
	r.Image = &Image{Mime: "image/png", Data: b64(pngBytes(8, 8)), Width: 8, Height: 8}
	r.Thumbnail = &Thumb{Mime: "image/png", Data: b64(pngGray(t, 401, 20))}
	if _, err := s.Submit(who("A", "u", false), r); code(err) != "validation_failed" {
		t.Errorf("401 px thumbnail: %v", err)
	}
	r.Thumbnail = &Thumb{Mime: "image/png", Data: b64(pngGray(t, 400, 20))}
	if _, err := s.Submit(who("A", "u", false), r); err != nil {
		t.Errorf("400 px thumbnail refused: %v", err)
	}
}

func pngGray(t *testing.T, w, h int) []byte {
	t.Helper()
	var b bytes.Buffer
	if err := png.Encode(&b, image.NewGray(image.Rect(0, 0, w, h))); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

func TestAdminReadsAreAudited(t *testing.T) {
	s, a, _ := newSvc(t, func(l *Limits) { l.RatePerHour = 0 })
	r := req("with picture")
	r.Image = &Image{Mime: "image/png", Data: b64(pngBytes(8, 8)), Width: 8, Height: 8}
	r.Context = json.RawMessage(`{"route":"/x"}`)
	it, err := s.Submit(who("A", "alice", false), r)
	if err != nil {
		t.Fatal(err)
	}
	views := func() []audit.Entry {
		a.mu.Lock()
		defer a.mu.Unlock()
		var v []audit.Entry
		for _, e := range a.es {
			if e.Action == "feedback.view" {
				v = append(v, e)
			}
		}
		return v
	}
	admin := who("A", "root", true)
	s.Get(admin, it.ID, false) // no image, no context: not a sensitive read
	if len(views()) != 0 {
		t.Fatal("a plain read is audited")
	}
	s.Get(who("A", "alice", false), it.ID, true) // own item
	if len(views()) != 0 {
		t.Fatal("the owner's own read is audited")
	}
	if _, err := s.Get(admin, it.ID, true); err != nil {
		t.Fatal(err)
	}
	v := views()
	if len(v) != 1 || v[0].Target != it.ID || v[0].Outcome != "ok" {
		t.Fatalf("audit rows: %+v", v)
	}
	if b, _ := json.Marshal(v[0].Detail); strings.Contains(string(b), "data:image") || strings.Contains(string(b), "/x") {
		t.Errorf("audit holds content: %s", b)
	}
	if k := v[0].Detail["kinds"].([]string); len(k) != 2 {
		t.Errorf("kinds %v", k)
	}
}

func TestRateMapIsPruned(t *testing.T) {
	s, _, now := newSvc(t, func(l *Limits) { l.RatePerHour = 5 })
	for i := 0; i < 50; i++ {
		if _, err := s.Submit(who("A", "u"+strconv.Itoa(i), false), req("x")); err != nil {
			t.Fatal(err)
		}
	}
	if len(s.hit) != 50 {
		t.Fatalf("keys %d", len(s.hit))
	}
	*now = now.Add(2 * time.Hour)
	if _, err := s.Submit(who("A", "late", false), req("x")); err != nil {
		t.Fatal(err)
	}
	if len(s.hit) != 1 {
		t.Errorf("idle keys not pruned: %d", len(s.hit))
	}
	// bounded size
	s.mu.Lock()
	for i := 0; i < maxRateKeys+500; i++ {
		s.hit["A/f"+strconv.Itoa(i)] = []time.Time{now.Add(-time.Duration(i%50) * time.Second)}
	}
	s.lastPrune = time.Time{}
	s.prune(*now)
	n := len(s.hit)
	s.mu.Unlock()
	if n > maxRateKeys {
		t.Errorf("map holds %d keys", n)
	}
}
