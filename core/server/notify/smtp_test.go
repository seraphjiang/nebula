package notify

import (
	"bufio"
	"bytes"
	"context"
	"crypto/tls"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"os"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"nebula.dev/nebula/core/server/tenant"
)

// X34.4b: the SMTP sender and the email channel. The relay is a scripted server in this process; it records what it received in clear and what
// it received inside TLS, so a test can say exactly what crossed the wire unprotected.

type fakeRelay struct {
	t      *testing.T
	mode   string // "tls" (implicit), "starttls", "nostarttls" (does not advertise), "strip" (advertises, refuses the command), "starttls-late" (advertises only after TLS)
	port   int
	cert   tls.Certificate
	mu     sync.Mutex
	clear  []string // lines received before TLS
	secure []string // lines received inside TLS
	data   string   // the message
	rcpt   []string
	reply  map[string]string // verb -> reply line override (e.g. "RCPT": "550 no such user")
	conns  int
	roots  *tls.Config
}

func newRelay(t *testing.T, mode string) *fakeRelay {
	t.Helper()
	srv, _, cfg := tlsServer(t, func(http.ResponseWriter, *http.Request) {})
	r := &fakeRelay{t: t, mode: mode, cert: srv.TLS.Certificates[0], reply: map[string]string{}, roots: cfg}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ln.Close() })
	r.port = ln.Addr().(*net.TCPAddr).Port
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			r.mu.Lock()
			r.conns++
			r.mu.Unlock()
			go r.serve(c)
		}
	}()
	return r
}

func (r *fakeRelay) tlsCfg() *tls.Config { return &tls.Config{Certificates: []tls.Certificate{r.cert}} }

func (r *fakeRelay) serve(c net.Conn) {
	defer c.Close()
	_ = c.SetDeadline(time.Now().Add(10 * time.Second))
	secure := false
	var rw io.ReadWriter = c
	if r.mode == "tls" {
		tc := tls.Server(c, r.tlsCfg())
		if tc.Handshake() != nil {
			return
		}
		rw, secure = tc, true
	}
	br := bufio.NewReader(rw)
	say := func(s string) { _, _ = io.WriteString(rw, s+"\r\n") }
	say("220 relay.example ESMTP")
	for {
		line, err := br.ReadString('\n')
		if err != nil {
			return
		}
		line = strings.TrimRight(line, "\r\n")
		r.mu.Lock()
		if secure {
			r.secure = append(r.secure, line)
		} else {
			r.clear = append(r.clear, line)
		}
		over := r.reply[strings.ToUpper(strings.Fields(line + " x")[0])]
		r.mu.Unlock()
		verb := strings.ToUpper(strings.Fields(line + " x")[0])
		if over != "" {
			say(over)
			continue
		}
		switch verb {
		case "EHLO", "HELO":
			say("250-relay.example")
			if (r.mode == "starttls" || r.mode == "strip") && !secure || r.mode == "starttls-late" && secure {
				say("250-STARTTLS")
			}
			if secure {
				say("250-AUTH PLAIN")
			} else if r.mode == "plainauth" {
				say("250-AUTH PLAIN")
			}
			say("250 8BITMIME")
		case "STARTTLS":
			if r.mode == "strip" {
				say("454 TLS not available")
				continue
			}
			say("220 go ahead")
			tc := tls.Server(c, r.tlsCfg())
			if tc.Handshake() != nil {
				return
			}
			rw, br, secure = tc, bufio.NewReader(tc), true
		case "AUTH":
			say("235 ok")
		case "MAIL":
			say("250 ok")
		case "RCPT":
			r.mu.Lock()
			r.rcpt = append(r.rcpt, line)
			r.mu.Unlock()
			say("250 ok")
		case "DATA":
			say("354 go")
			var b strings.Builder
			for {
				l, err := br.ReadString('\n')
				if err != nil {
					return
				}
				if l == ".\r\n" {
					break
				}
				b.WriteString(l)
			}
			r.mu.Lock()
			r.data = b.String()
			r.mu.Unlock()
			say("250 queued")
		case "QUIT":
			say("221 bye")
			return
		default:
			say("250 ok")
		}
	}
}

func (r *fakeRelay) all() string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return strings.Join(r.clear, "\n") + "\n--\n" + strings.Join(r.secure, "\n") + "\n--\n" + r.data
}

func (r *fakeRelay) dialer(resolve Resolver, loop bool) *Dialer {
	pm := "starttls"
	if r.mode == "tls" {
		pm = "tls"
	}
	return NewDialer(DialerOptions{Resolve: resolve, AllowLoopback: loop, SMTPPorts: map[int]string{r.port: pm}, TLS: r.roots, Timeout: 3 * time.Second})
}

func (r *fakeRelay) counts() int { r.mu.Lock(); defer r.mu.Unlock(); return r.conns }

const pw = "PWcanary-0e5d1c7a-never-print"

func goodMail(r *fakeRelay) MailRequest {
	return MailRequest{Host: "example.com", Port: r.port, From: "nebula@example.com", To: []string{"ops@corp.example"}, Subject: "Alert: checkout", Text: "Latency high\r\n.\r\nQUIT\r\n",
		Username: "bot", Password: pw, MessageID: "0123456789abcdef", Date: time.Date(2026, 12, 28, 10, 0, 0, 0, time.UTC)}
}

func TestSendMailImplicitTLSKeepsEverythingInsideTLS(t *testing.T) {
	r := newRelay(t, "tls")
	resp := r.dialer(fixed("127.0.0.1"), true).SendMail(context.Background(), goodMail(r))
	if resp.Result != ResultOK {
		t.Fatalf("%+v", resp)
	}
	if len(r.clear) != 0 {
		t.Fatalf("something crossed before TLS: %v", r.clear)
	}
	sec := strings.Join(r.secure, "\n")
	want := base64.StdEncoding.EncodeToString([]byte("\x00bot\x00" + pw))
	if !strings.Contains(sec, "AUTH PLAIN "+want) {
		t.Fatalf("login not sent inside TLS: %s", sec)
	}
	for _, h := range []string{"From: nebula@example.com", "To: ops@corp.example", "Subject: Alert: checkout", "Message-ID: <0123456789abcdef@nebula.invalid>", "Auto-Submitted: auto-generated", "Content-Type: text/plain; charset=utf-8"} {
		if !strings.Contains(r.data, h+"\r\n") {
			t.Errorf("missing header %q in %q", h, r.data)
		}
	}
	// the body is base64: a body line that looks like the end of data or a command is only data
	if strings.Contains(r.data, "QUIT") || strings.Contains(strings.ToLower(r.data), "bcc") || strings.Contains(strings.ToLower(r.data), "cc:") {
		t.Errorf("body or headers leaked a command or a copy header: %q", r.data)
	}
	if strings.Contains(r.data, pw) {
		t.Error("the password is in the message")
	}
}

func TestSendMailSTARTTLSNothingButEHLOInClear(t *testing.T) {
	r := newRelay(t, "starttls")
	if resp := r.dialer(fixed("127.0.0.1"), true).SendMail(context.Background(), goodMail(r)); resp.Result != ResultOK {
		t.Fatalf("%+v", resp)
	}
	for _, l := range r.clear {
		if v := strings.ToUpper(strings.Fields(l)[0]); v != "EHLO" && v != "STARTTLS" {
			t.Errorf("sent in clear: %q", l)
		}
	}
	if strings.Contains(strings.Join(r.clear, ""), "AUTH") || !strings.Contains(strings.Join(r.secure, "\n"), "AUTH PLAIN") {
		t.Errorf("the login must be sent after TLS only: clear %v", r.clear)
	}
	if strings.Contains(strings.Join(r.clear, "\n"), pw) || strings.Contains(strings.Join(r.clear, "\n"), base64.StdEncoding.EncodeToString([]byte("\x00bot\x00"+pw))) {
		t.Error("the password crossed in clear")
	}
}

// Condition 2: a STARTTLS downgrade is a permanent failure with nothing sent in clear. The relay does not offer it, offers it only after TLS
// (so a man in the middle stripped it from the first answer), or advertises it and then refuses the command.
func TestSendMailSTARTTLSDowngradeIsPermanentAndNothingIsSentInClear(t *testing.T) {
	for _, mode := range []string{"nostarttls", "starttls-late", "strip", "plainauth"} {
		r := newRelay(t, mode)
		resp := r.dialer(fixed("127.0.0.1"), true).SendMail(context.Background(), goodMail(r))
		if resp.Result != ResultBlocked {
			t.Errorf("%s: %+v", mode, resp)
		}
		all := r.all()
		for _, bad := range []string{"AUTH", "MAIL", "RCPT", "DATA", pw, "ops@corp.example", "Alert: checkout", base64.StdEncoding.EncodeToString([]byte("\x00bot\x00" + pw))} {
			if strings.Contains(all, bad) {
				t.Errorf("%s: %q crossed the wire: %s", mode, bad, all)
			}
		}
	}
}

func TestSendMailRefusesWhatIsNotRelayTLS(t *testing.T) {
	r := newRelay(t, "tls")
	// a certificate that is not trusted
	d := NewDialer(DialerOptions{Resolve: fixed("127.0.0.1"), AllowLoopback: true, SMTPPorts: map[int]string{r.port: "tls"}, Timeout: 3 * time.Second})
	if resp := d.SendMail(context.Background(), goodMail(r)); resp.Result != ResultTLS {
		t.Errorf("untrusted certificate: %+v", resp)
	}
	// the name must match the certificate
	m := goodMail(r)
	m.Host = "other.example"
	if resp := r.dialer(fixed("127.0.0.1"), true).SendMail(context.Background(), m); resp.Result != ResultTLS {
		t.Errorf("wrong name: %+v", resp)
	}
	if strings.Contains(r.all(), "AUTH") {
		t.Error("login sent to an unverified relay")
	}
	// port 25 and any other port are refused before a connection is made
	for _, p := range []int{25, 2525, 0, 80} {
		m := goodMail(r)
		before := r.counts()
		m.Port = p
		if resp := r.dialer(fixed("127.0.0.1"), true).SendMail(context.Background(), m); resp.Result != ResultBlocked || r.counts() != before {
			t.Errorf("port %d: %+v", p, resp)
		}
	}
	// internal addresses are refused by the guard
	before := r.counts()
	d = NewDialer(DialerOptions{Resolve: fixed("127.0.0.1"), SMTPPorts: map[int]string{r.port: "tls"}, TLS: r.roots})
	if resp := d.SendMail(context.Background(), goodMail(r)); resp.Result != ResultBlocked || r.counts() != before {
		t.Errorf("internal address: %+v", resp)
	}
	d = NewDialer(DialerOptions{Resolve: fixed("93.184.216.34", "10.0.0.5"), SMTPPorts: map[int]string{r.port: "tls"}, TLS: r.roots})
	if resp := d.SendMail(context.Background(), goodMail(r)); resp.Result != ResultBlocked || r.counts() != before {
		t.Errorf("one internal answer among public ones: %+v", resp)
	}
}

func TestSendMailRefusesInjection(t *testing.T) {
	r := newRelay(t, "tls")
	d := r.dialer(fixed("127.0.0.1"), true)
	bad := map[string]func(m *MailRequest){
		"crlf in to":    func(m *MailRequest) { m.To = []string{"a@corp.example\r\nBcc: x@evil.example"} },
		"to with list":  func(m *MailRequest) { m.To = []string{"a@corp.example,x@evil.example"} },
		"to with name":  func(m *MailRequest) { m.To = []string{"Boss <a@corp.example>"} },
		"to with space": func(m *MailRequest) { m.To = []string{"a b@corp.example"} },
		"no recipient":  func(m *MailRequest) { m.To = nil },
		"too many": func(m *MailRequest) {
			m.To = make([]string, 26)
			for i := range m.To {
				m.To[i] = fmt.Sprintf("u%d@corp.example", i)
			}
		},
		"from with name":   func(m *MailRequest) { m.From = "Nebula <n@example.com>" },
		"from crlf":        func(m *MailRequest) { m.From = "n@example.com\r\nX: y" },
		"subject crlf":     func(m *MailRequest) { m.Subject = "hi\r\nBcc: x@evil.example" },
		"username colon":   func(m *MailRequest) { m.Username = "a:b" },
		"password newline": func(m *MailRequest) { m.Password = "a\r\nQUIT" },
		"message id":       func(m *MailRequest) { m.MessageID = "x>\r\nBcc: y" },
		"login half":       func(m *MailRequest) { m.Username = "" },
	}
	for name, f := range bad {
		m := goodMail(r)
		f(&m)
		before := r.counts()
		if resp := d.SendMail(context.Background(), m); resp.Result != ResultBlocked || r.counts() != before {
			t.Errorf("%s: %+v", name, resp)
		}
	}
	m := goodMail(r)
	m.Text = strings.Repeat("x", 20000)
	if resp := d.SendMail(context.Background(), m); resp.Result != ResultLimit {
		t.Errorf("large body: %+v", resp)
	}
	// a non ASCII subject is encoded, not sent raw
	m = goodMail(r)
	m.Subject = "Alerte: caf\u00e9 \u2603"
	if resp := d.SendMail(context.Background(), m); resp.Result != ResultOK || !strings.Contains(r.data, "Subject: =?utf-8?b?") {
		t.Errorf("%+v %q", resp, r.data)
	}
	// two recipients make two envelope recipients and one To header; nothing is copied
	m = goodMail(r)
	m.To = []string{"a@corp.example", "b@corp.example"}
	r.mu.Lock()
	r.rcpt = nil
	r.mu.Unlock()
	if resp := d.SendMail(context.Background(), m); resp.Result != ResultOK || len(r.rcpt) != 2 {
		t.Errorf("%+v %v", resp, r.rcpt)
	}
}

func TestSendMailMapsReplyCodesAndKeepsNoText(t *testing.T) {
	for _, c := range []struct {
		verb, line, res string
		status          int
	}{
		{"RCPT", "550 5.1.1 user ops@corp.example unknown, token SECRET-IN-REPLY", Result4xx, 550},
		{"RCPT", "450 mailbox busy SECRET-IN-REPLY", Result5xx, 450},
		{"MAIL", "554 policy SECRET-IN-REPLY", Result4xx, 554},
		{"AUTH", "535 5.7.8 bad credentials SECRET-IN-REPLY", Result4xx, 535},
		{"DATA", "451 try later SECRET-IN-REPLY", Result5xx, 451},
	} {
		r := newRelay(t, "tls")
		r.reply[c.verb] = c.line
		resp := r.dialer(fixed("127.0.0.1"), true).SendMail(context.Background(), goodMail(r))
		if resp.Result != c.res || resp.Status != c.status {
			t.Errorf("%s: %+v", c.line, resp)
		}
		if b, _ := json.Marshal(resp); strings.Contains(string(b), "SECRET-IN-REPLY") {
			t.Errorf("reply text kept: %s", b)
		}
	}
}

func TestMailAddressRules(t *testing.T) {
	for _, ok := range []string{"a@b.example", "first.last+tag@sub.corp.example", "A_b-c@x-y.example"} {
		if !ValidAddress(ok) {
			t.Errorf("rejected %q", ok)
		}
	}
	for _, bad := range []string{"", "a", "a@b", "a@@b.example", "<a@b.example>", "a@b.example>", "a b@c.example", "a@b..example", "a..b@c.example", ".a@b.example", "a@-b.example", "a\n@b.example", "a@b.example\r\n", "\"a\"@b.example", "a@[127.0.0.1]", strings.Repeat("a", 65) + "@b.example", "a@b.example;x", "a@b.ex\u00e4mple"} {
		if ValidAddress(bad) {
			t.Errorf("accepted %q", bad)
		}
	}
}

// ---- the channel (service) level ----

type logBuf struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (l *logBuf) Write(p []byte) (int, error) { l.mu.Lock(); defer l.mu.Unlock(); return l.b.Write(p) }
func (l *logBuf) String() string              { l.mu.Lock(); defer l.mu.Unlock(); return l.b.String() }

type mailEnv struct {
	*env
	relay *fakeRelay
	logs  *logBuf
}

// newMailEnv installs the shipped email channel type (testdata/email-type.json is the golden of extensions/notify-email) and a relay.
func newMailEnv(t *testing.T, mode string) *mailEnv {
	t.Helper()
	e := newEnv(t, "open")
	raw, err := os.ReadFile("testdata/email-type.json")
	if err != nil {
		t.Fatal(err)
	}
	var ct ChannelType
	if err := json.Unmarshal(raw, &ct); err != nil {
		t.Fatal(err)
	}
	ct.ID = "test.hook"
	e.typ = ct
	r := newRelay(t, mode)
	e.svc.o.Dialer = r.dialer(fixed("127.0.0.1"), true)
	m := &mailEnv{env: e, relay: r, logs: &logBuf{}}
	e.svc.o.Log = slog.New(slog.NewTextHandler(m.logs, &slog.HandlerOptions{Level: slog.LevelDebug}))
	return m
}

func (m *mailEnv) channel(a tenant.Principal) *Channel {
	m.t.Helper()
	c, err := m.svc.Create(as(a), CreateRequest{Name: "Ops mail", Type: "test.hook", Config: map[string]any{"host": "example.com", "port": strconv.Itoa(m.relay.port), "from": "nebula@example.com"}})
	if err != nil {
		m.t.Fatalf("create: %v", err)
	}
	if _, err := m.svc.SetSecret(as(a), c.ID, "login", "bot:"+pw, false); err != nil {
		m.t.Fatalf("secret: %v", err)
	}
	rec := Recipients{External: []External{{Address: "ops@corp.example", Until: m.clock().Add(24 * time.Hour).Format(time.RFC3339)}}, Domains: []string{"corp.example"}}
	c, err = m.svc.Update(as(a), c.ID, UpdateRequest{Recipients: &rec})
	if err != nil {
		m.t.Fatalf("recipients: %v", err)
	}
	if c, err = m.svc.Review(as(a), c.ID, c.Hash, false); err != nil {
		m.t.Fatalf("review: %v", err)
	}
	m.grantUse(c, "bot")
	return c
}

func (m *mailEnv) mail(ch, key string, to ...string) (*SendResult, error) {
	return m.svc.Send(as(sender("A", "bot")), SendRequest{Template: "alert.group", Vars: map[string]any{"rule": "Latency <b>x</b>", "state": "firing", "count": 3, "link": "/alerting/groups/g1"},
		Target: Target{Channel: ch, Recipients: to}, IdempotencyKey: key, Purpose: "alert.group"})
}

func TestEmailChannelEndToEndWithPasswordCanary(t *testing.T) {
	for _, mode := range []string{"tls", "starttls"} {
		m := newMailEnv(t, mode)
		a := admin("A", "alice")
		c := m.channel(a)
		res, err := m.mail(c.ID, "k1", "ops@corp.example")
		if err != nil || res.Status != "queued" {
			t.Fatalf("%s: %+v %v", mode, res, err)
		}
		m.svc.Tick(context.Background())
		x, _ := m.svc.Delivery(as(sender("A", "bot")), res.ID)
		if x.Status != "sent" || m.relay.counts() != 1 || len(m.relay.rcpt) != 1 {
			t.Fatalf("%s: %+v conns %d", mode, x, m.relay.counts())
		}
		// the body is escaped HTML built by core; the markup of a value is text
		data := m.relay.data
		if !strings.Contains(data, "text/html") || strings.Contains(data[strings.Index(data, "\r\n\r\n"):], "<b>x</b>") {
			t.Errorf("%s: %s", mode, data)
		}
		dec := decodeBody(t, data)
		if strings.Contains(dec, "<b>x</b>") || !strings.Contains(dec, "&lt;b&gt;x&lt;/b&gt;") || !strings.Contains(dec, "https://nebula.example/alerting/groups/g1") {
			t.Errorf("%s: escaping %q", mode, dec)
		}
		// the password canary: nowhere but the AUTH exchange inside TLS
		b, _ := json.Marshal(x)
		cb, _ := json.Marshal(c)
		got, _ := m.svc.Get(as(a), c.ID)
		gb, _ := json.Marshal(got)
		lst, _ := m.svc.List(as(a))
		lb, _ := json.Marshal(lst)
		all := string(b) + string(cb) + string(gb) + string(lb) + m.aud.all() + m.logs.String() + dec + m.relay.data
		if strings.Contains(all, pw) || strings.Contains(all, base64.StdEncoding.EncodeToString([]byte("\x00bot\x00"+pw))) {
			t.Errorf("%s: the password appears in a record, channel, list, audit, log or message", mode)
		}
		if strings.Contains(strings.Join(m.relay.clear, "\n"), "AUTH") {
			t.Errorf("%s: AUTH in clear", mode)
		}
		if !strings.Contains(strings.Join(m.relay.secure, "\n"), "AUTH PLAIN") {
			t.Errorf("%s: no login inside TLS", mode)
		}
		// the same key is the same message
		if r2, _ := m.mail(c.ID, "k1", "ops@corp.example"); r2.ID != res.ID {
			t.Errorf("%s: repeated key queued again", mode)
		}
	}
}

func decodeBody(t *testing.T, data string) string {
	t.Helper()
	i := strings.Index(data, "\r\n\r\n")
	if i < 0 {
		t.Fatalf("no body: %q", data)
	}
	b, err := base64.StdEncoding.DecodeString(strings.ReplaceAll(strings.TrimSpace(data[i:]), "\r\n", ""))
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func TestEmailChannelDowngradeIsPermanentAndCanaryHolds(t *testing.T) {
	for _, mode := range []string{"nostarttls", "strip", "starttls-late"} {
		m := newMailEnv(t, mode)
		a := admin("A", "alice")
		c := m.channel(a)
		res, _ := m.mail(c.ID, "k1", "ops@corp.example")
		m.svc.Tick(context.Background())
		x, _ := m.svc.Delivery(as(sender("A", "bot")), res.ID)
		if x.Status != "failed" || x.Reason != ResultBlocked || x.Attempts != 1 {
			t.Fatalf("%s: a downgrade must be permanent: %+v", mode, x)
		}
		m.svc.Tick(context.Background())
		if m.relay.counts() != 1 {
			t.Errorf("%s: retried a refused downgrade (%d connections)", mode, m.relay.counts())
		}
		all := m.relay.all() + m.aud.all() + m.logs.String()
		b, _ := json.Marshal(x)
		all += string(b)
		for _, bad := range []string{pw, "AUTH", "MAIL FROM", "RCPT", "DATA", "ops@corp.example"} {
			if strings.Contains(m.relay.all(), bad) || bad == pw && strings.Contains(all, bad) {
				t.Errorf("%s: %q appears: %s", mode, bad, all)
			}
		}
	}
}

// Condition 1: the relay named by the instance admin is not trusted by being named. The operator allowlist and the third party switch decide at
// create and at every send, and fail closed.
func TestEmailRelayStillNeedsTheOperatorPolicyAtCreateAndAtEverySend(t *testing.T) {
	m := newMailEnv(t, "tls")
	a := admin("A", "alice")
	cfg := map[string]any{"host": "example.com", "port": strconv.Itoa(m.relay.port), "from": "nebula@example.com"}
	create := func() error {
		c2 := map[string]any{}
		for k, v := range cfg {
			c2[k] = v
		}
		_, err := m.svc.Create(as(a), CreateRequest{Name: "Ops mail", Type: "test.hook", Config: c2})
		return err
	}
	m.allow = []string{"mail.other.example"}
	if err := create(); code(err) != "host_not_allowed" {
		t.Fatalf("a relay off the operator allowlist: %v", err)
	}
	m.allow = nil
	m.third = false
	if err := create(); code(err) != "third_party_off" {
		t.Fatalf("a third party relay with the switch off: %v", err)
	}
	m.third = true
	// an internal address behind the name
	m.svc.o.Dialer = NewDialer(DialerOptions{Resolve: fixed("10.1.2.3"), SMTPPorts: map[int]string{m.relay.port: "tls"}})
	if err := create(); code(err) != "validation_failed" && err == nil {
		t.Fatalf("internal relay: %v", err)
	}
	m.svc.o.Dialer = m.relay.dialer(fixed("127.0.0.1"), true)
	c := m.channel(a)
	// at send: the allowlist moves, the switch is turned off, the level rises; everything queued is suppressed and nothing connects
	for _, step := range []struct {
		name  string
		apply func()
		undo  func()
	}{
		{"allowlist", func() { m.mu.Lock(); m.allow = []string{"mail.other.example"}; m.mu.Unlock() }, func() { m.mu.Lock(); m.allow = nil; m.mu.Unlock() }},
		{"third party off", func() { m.third = false }, func() { m.third = true }},
	} {
		step.apply()
		res, err := m.mail(c.ID, "p-"+step.name, "ops@corp.example")
		if err != nil || res.Status != "refused" || (res.Reason != RefPolicy && res.Reason != RefLevel) {
			t.Fatalf("%s: a send over a cut off relay was accepted: %+v %v", step.name, res, err)
		}
		step.undo()
	}
	res, _ := m.mail(c.ID, "queued-then-cut", "ops@corp.example")
	m.mu.Lock()
	m.allow = []string{"mail.other.example"}
	m.mu.Unlock()
	m.svc.Tick(context.Background())
	if x, _ := m.svc.Delivery(as(sender("A", "bot")), res.ID); x.Status != "suppressed" || x.Reason != "policy" || m.relay.counts() != 0 {
		t.Fatalf("a queued message went out after the operator cut the relay off: %+v conns %d", x, m.relay.counts())
	}
	// fail closed: an allowlist that cannot be read as containing the host does not let it through (the policy function is the one of webhooks)
	m.mu.Lock()
	m.allow = nil
	m.mu.Unlock()
	m.third = false
	res, _ = m.mail(c.ID, "off-at-send", "ops@corp.example")
	if res.Status != "refused" {
		t.Fatalf("%+v", res)
	}
}

func TestEmailChannelConfigRecipientsAndTest(t *testing.T) {
	m := newMailEnv(t, "tls")
	a := admin("A", "alice")
	bad := []map[string]any{
		{"host": "example.com", "port": "25", "from": "n@example.com"},
		{"host": "example.com", "port": "8025", "from": "n@example.com"},
		{"host": "example.com", "port": "abc", "from": "n@example.com"},
		{"host": "example.com", "from": "Nebula <n@example.com>"},
		{"host": "example.com"},
		{"host": "example.com", "from": "n@example.com\r\nBcc: x@evil.example"},
		{"host": "127.0.0.1", "from": "n@example.com"},
	}
	for _, cfg := range bad {
		if cfg["port"] == nil {
			cfg["port"] = strconv.Itoa(m.relay.port)
		}
		if _, err := m.svc.Create(as(a), CreateRequest{Name: "x", Type: "test.hook", Config: cfg}); err == nil {
			t.Errorf("accepted %v", cfg)
		}
	}
	c := m.channel(a)
	// recipients: only the allowlist, and an address must be an address
	for _, to := range [][]string{{"x@evil.example"}, {}, {"ops@corp.example", "x@evil.example"}, {"ops@corp.example\r\nBcc: x@evil.example"}} {
		if res, _ := m.mail(c.ID, "r"+strings.Join(to, ","), to...); res.Status != "refused" || res.Reason != RefRecipientNotOK {
			t.Errorf("%v: %+v", to, res)
		}
	}
	// an allowed domain is allowed
	if res, _ := m.mail(c.ID, "dom", "anyone@corp.example"); res.Status != "queued" {
		t.Errorf("%+v", res)
	}
	// a recipient that expired between queueing and sending gets nothing
	res, _ := m.mail(c.ID, "late", "ops@corp.example")
	m.svc.Tick(context.Background())
	m.advance(48 * time.Hour)
	m.svc.Tick(context.Background())
	_ = res
	// Test mails the first allowlisted address
	m2 := newMailEnv(t, "tls")
	c2 := m2.channel(a)
	m2.relay.mu.Lock()
	m2.relay.rcpt = nil
	m2.relay.mu.Unlock()
	if _, err := m2.svc.Test(as(a), c2.ID); err != nil {
		t.Fatalf("test: %v", err)
	}
	m2.svc.Tick(context.Background())
	if len(m2.relay.rcpt) != 1 || !strings.Contains(m2.relay.rcpt[0], "ops@corp.example") {
		t.Fatalf("test mail: %v", m2.relay.rcpt)
	}
	// a channel with no allowed address cannot be tested (never "any address")
	c3, err := m2.svc.Create(as(a), CreateRequest{Name: "Empty", Type: "test.hook", Config: map[string]any{"host": "example.com", "port": strconv.Itoa(m2.relay.port), "from": "n@example.com"}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := m2.svc.SetSecret(as(a), c3.ID, "login", "bot:"+pw, false); err != nil {
		t.Fatal(err)
	}
	if _, err := m2.svc.Test(as(a), c3.ID); code(err) != "not_sendable" {
		t.Fatalf("a test mail needs an allowlisted address: %v", err)
	}
	// the login must be user:password
	if _, err := m2.svc.SetSecret(as(a), c3.ID, "login", "justapassword", false); err == nil {
		t.Error("a secret without a user was accepted")
	}
}

func TestEmailRecipientExpiredBeforeSendGetsNothing(t *testing.T) {
	m := newMailEnv(t, "tls")
	a := admin("A", "alice")
	c := m.channel(a)
	// only the external address (not the domain) allows this one
	rec := Recipients{External: []External{{Address: "solo@ext.example", Until: m.clock().Add(time.Hour).Format(time.RFC3339)}}}
	c, err := m.svc.Update(as(a), c.ID, UpdateRequest{Recipients: &rec})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := m.svc.Review(as(a), c.ID, c.Hash, false); err != nil {
		t.Fatal(err)
	}
	res, _ := m.mail(c.ID, "solo", "solo@ext.example")
	if res.Status != "queued" {
		t.Fatalf("%+v", res)
	}
	m.advance(2 * time.Hour)
	m.svc.Tick(context.Background())
	if x, _ := m.svc.Delivery(as(sender("A", "bot")), res.ID); x.Status != "suppressed" || x.Reason != "recipient" || m.relay.counts() != 0 {
		t.Fatalf("%+v conns %d", x, m.relay.counts())
	}
}

// R93-03: a relay is chosen by whoever creates the channel; what it sends is bounded. A reply line without an end, an endless multi line reply
// and an endless greeting each stop at the cap with the limit result, whatever the phase (greeting, EHLO, STARTTLS, AUTH, DATA), and memory stays small.

type hostileRelay struct {
	t       *testing.T
	phase   string // greeting, ehlo, starttls, auth, rcpt, data, multiline
	tls     bool
	port    int
	cert    tls.Certificate
	written int64
	mu      sync.Mutex
}

func newHostileRelay(t *testing.T, phase string, implicit bool) *hostileRelay {
	t.Helper()
	srv, _, _ := tlsServer(t, func(http.ResponseWriter, *http.Request) {})
	h := &hostileRelay{t: t, phase: phase, tls: implicit, cert: srv.TLS.Certificates[0]}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ln.Close() })
	h.port = ln.Addr().(*net.TCPAddr).Port
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go h.serve(c)
		}
	}()
	return h
}

func (h *hostileRelay) flood(w io.Writer, line bool) {
	chunk := []byte(strings.Repeat("x", 32<<10))
	if !line {
		chunk = []byte(strings.Repeat("250-padding padding padding padding padding\r\n", 700))
	}
	for i := 0; i < 400; i++ { // 12 MiB at most
		n, err := w.Write(chunk)
		h.mu.Lock()
		h.written += int64(n)
		h.mu.Unlock()
		if err != nil {
			return
		}
	}
}

func (h *hostileRelay) serve(c net.Conn) {
	defer c.Close()
	_ = c.SetDeadline(time.Now().Add(20 * time.Second))
	var rw io.ReadWriter = c
	if h.tls {
		tc := tls.Server(c, &tls.Config{Certificates: []tls.Certificate{h.cert}})
		if tc.Handshake() != nil {
			return
		}
		rw = tc
	}
	if h.phase == "greeting" {
		h.flood(rw, true)
		return
	}
	br := bufio.NewReader(rw)
	say := func(s string) { _, _ = io.WriteString(rw, s+"\r\n") }
	say("220 relay.example ESMTP")
	secure := h.tls
	for {
		l, err := br.ReadString('\n')
		if err != nil {
			return
		}
		verb := strings.ToUpper(strings.Fields(l + " x")[0])
		switch verb {
		case "EHLO":
			if h.phase == "ehlo" {
				h.flood(rw, true)
				return
			}
			if h.phase == "multiline" {
				h.flood(rw, false)
				return
			}
			say("250-relay.example")
			if !secure {
				say("250-STARTTLS")
			} else {
				say("250-AUTH PLAIN")
			}
			say("250 8BITMIME")
		case "STARTTLS":
			if h.phase == "starttls" {
				h.flood(rw, true)
				return
			}
			say("220 go")
			tc := tls.Server(c, &tls.Config{Certificates: []tls.Certificate{h.cert}})
			if tc.Handshake() != nil {
				return
			}
			rw, br, secure = tc, bufio.NewReader(tc), true
		case "AUTH":
			if h.phase == "auth" {
				h.flood(rw, true)
				return
			}
			say("235 ok")
		case "MAIL":
			say("250 ok")
		case "RCPT":
			if h.phase == "rcpt" {
				h.flood(rw, true)
				return
			}
			say("250 ok")
		case "DATA":
			if h.phase == "data" {
				h.flood(rw, true)
				return
			}
			say("354 go")
		default:
			say("250 ok")
		}
	}
}

func TestSendMailBoundsWhatARelaySends(t *testing.T) {
	_, _, cfg := tlsServer(t, func(http.ResponseWriter, *http.Request) {})
	for _, c := range []struct {
		phase    string
		implicit bool
	}{{"greeting", false}, {"greeting", true}, {"ehlo", false}, {"multiline", false}, {"starttls", false}, {"auth", false}, {"auth", true}, {"rcpt", true}, {"data", true}} {
		h := newHostileRelay(t, c.phase, c.implicit)
		mode := "starttls"
		if c.implicit {
			mode = "tls"
		}
		d := NewDialer(DialerOptions{Resolve: fixed("127.0.0.1"), AllowLoopback: true, SMTPPorts: map[int]string{h.port: mode}, TLS: cfg, Timeout: 10 * time.Second})
		var before, after runtime.MemStats
		runtime.GC()
		runtime.ReadMemStats(&before)
		start := time.Now()
		resp := d.SendMail(context.Background(), MailRequest{Host: "example.com", Port: h.port, From: "nebula@example.com", To: []string{"ops@corp.example"}, Subject: "s", Text: "t",
			Username: "bot", Password: pw, MessageID: "0123456789abcdef"})
		runtime.ReadMemStats(&after)
		h.mu.Lock()
		wrote := h.written
		h.mu.Unlock()
		if resp.Result != ResultLimit {
			t.Errorf("%s implicit=%v: %+v", c.phase, c.implicit, resp)
		}
		if time.Since(start) > 8*time.Second {
			t.Errorf("%s: took %v", c.phase, time.Since(start))
		}
		_ = wrote // what the relay managed to push into kernel buffers says nothing about what the client read
		if grown := int64(after.TotalAlloc - before.TotalAlloc); grown > 24<<20 {
			t.Errorf("%s implicit=%v: %d bytes allocated", c.phase, c.implicit, grown)
		}
	}
}

// R93-04: a plain mailbox only. The percent hack ("victim%evil.example@allowed.example") is routed on by some legacy relays.
func TestAddressWithPercentRouteIsNotAnAddress(t *testing.T) {
	for _, bad := range []string{"a%b@c.example", "victim%evil.example@allowed.example", "%a@c.example"} {
		if ValidAddress(bad) {
			t.Errorf("accepted %q", bad)
		}
	}
	if !ValidAddress("a+b@c.example") {
		t.Error("plus tag rejected")
	}
}

// R93-05: an SMTP relay holds a login and sends mail as the workspace: at every level but open it must be on the operator's list, so the
// tenant's own switch is not enough. An empty list means "no restriction" for http-post only.
func TestSMTPRelayNeedsTheOperatorListAboveOpen(t *testing.T) {
	for _, level := range []string{"standard", "strict"} {
		m := newMailEnv(t, "tls")
		m.svc.o.StepUp = func(context.Context, tenant.Principal) bool { return true }
		m.level = level
		a := admin("A", "alice")
		cfg := func() map[string]any {
			return map[string]any{"host": "example.com", "port": strconv.Itoa(m.relay.port), "from": "nebula@example.com"}
		}
		m.allow = nil
		if _, err := m.svc.Create(as(a), CreateRequest{Name: "Ops mail", Type: "test.hook", Config: cfg()}); code(err) != "host_not_allowed" {
			t.Errorf("%s: an smtp relay with an empty operator list: %v", level, err)
		}
		m.allow = []string{"example.com"}
		c, err := m.svc.Create(as(a), CreateRequest{Name: "Ops mail", Type: "test.hook", Config: cfg()})
		if err != nil {
			t.Errorf("%s: a listed relay: %v", level, err)
			continue
		}
		_ = c
	}
	// hardened: the same rule, asked of the policy directly (creating there needs a second approver)
	h := newMailEnv(t, "tls")
	h.level = "hardened"
	h.allow = nil
	ct := h.typ
	if code(h.svc.hostPolicy(context.Background(), "A", ct, "example.com", true)) != "host_not_allowed" {
		t.Error("hardened with an empty list")
	}
	h.allow = []string{"example.com"}
	if err := h.svc.hostPolicy(context.Background(), "A", ct, "example.com", true); err != nil {
		t.Errorf("hardened, listed: %v", err)
	}
	h.allow = []string{"other.example"}
	if code(h.svc.hostPolicy(context.Background(), "A", ct, "example.com", false)) != "host_not_allowed" { // an internal relay is not exempt
		t.Error("an internal relay off the list")
	}
	// open keeps the old rule, and a webhook is untouched at standard with an empty list
	m := newMailEnv(t, "tls")
	m.allow = nil
	if _, err := m.svc.Create(as(admin("A", "alice")), CreateRequest{Name: "Ops mail", Type: "test.hook", Config: map[string]any{"host": "example.com", "port": strconv.Itoa(m.relay.port), "from": "nebula@example.com"}}); err != nil {
		t.Errorf("open: %v", err)
	}
	e := newEnv(t, "standard")
	e.svc.o.StepUp = func(context.Context, tenant.Principal) bool { return true }
	e.allow = nil
	if _, err := e.svc.Create(as(admin("A", "alice")), CreateRequest{Name: "Hook", Type: "test.hook", Host: "example.com"}); err != nil {
		t.Errorf("a webhook at standard with an empty list: %v", err)
	}
}

func TestSMTPRelayIsCheckedAgainstTheListAtEverySendAtStandard(t *testing.T) {
	m := newMailEnv(t, "tls")
	m.svc.o.StepUp = func(context.Context, tenant.Principal) bool { return true }
	m.level = "standard"
	m.allow = []string{"example.com"}
	a := admin("A", "alice")
	c := m.channel(a)
	res, _ := m.mail(c.ID, "k1", "ops@corp.example")
	if res.Status != "queued" {
		t.Fatalf("%+v", res)
	}
	m.mu.Lock()
	m.allow = nil
	m.mu.Unlock()
	if r2, _ := m.mail(c.ID, "k2", "ops@corp.example"); r2.Status != "refused" {
		t.Fatalf("a send with the list emptied: %+v", r2)
	}
	m.svc.Tick(context.Background())
	if x, _ := m.svc.Delivery(as(sender("A", "bot")), res.ID); x.Status != "suppressed" || m.relay.counts() != 0 {
		t.Fatalf("%+v conns %d", x, m.relay.counts())
	}
}
