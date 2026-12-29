package notify

import (
	"context"
	"crypto/tls"
	"encoding/base64"
	"errors"
	"mime"
	"net"
	"net/netip"
	"net/smtp"
	"net/textproto"
	"regexp"
	"strconv"
	"strings"
	"sync/atomic"
	"syscall"
	"time"

	"nebula.dev/nebula/core/server/connector/netguard"
)

// The SMTP sender of the core (X34.4b, NOTIFICATIONS 8): the same guarded path as the webhook dialer (resolve, check every answer, connect to
// the one pinned address, verify TLS for the named relay), with TLS required before anything but EHLO crosses the wire: port 465 is implicit
// TLS, port 587 is STARTTLS and a server that does not offer it is a permanent refusal, never a fall back to clear text. Port 25 and every
// other port are refused. The login (AUTH PLAIN) is sent only inside TLS. The message is built here from fixed headers; a recipient, the sender
// and the subject are checked so that no value can add a header, a recipient or a command. Nothing of a server's reply text is kept.

// SMTPPorts are the ports a relay may use and how each one is secured. Tests add the port of their server.
var defaultSMTPPorts = map[int]string{465: "tls", 587: "starttls"}

const (
	maxReplyLine      = 64 << 10 // one line a relay sends, before its end (R93-03)
	maxMailRead       = 1 << 20  // everything a relay sends in one transaction, handshake included
	maxMailWrite      = 1 << 20
	maxMailRecipients = 25
	maxSubject        = 200
)

// MailRequest is one message to send. Every field is checked in SendMail; none of it is trusted.
type MailRequest struct {
	Host      string
	Port      int
	From      string
	To        []string
	Subject   string
	Text      string
	HTML      string // when set, the message is text/html and Text is ignored
	Username  string
	Password  string
	MessageID string // hex; becomes the Message-ID so a repeated send is recognisable
	Date      time.Time
	MaxBody   int // refuse a message over this many bytes before dialing (0: 16 KiB)
}

var mailRe = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._+\-]{0,63}@[A-Za-z0-9]([A-Za-z0-9\-]{0,61}[A-Za-z0-9])?(\.[A-Za-z0-9]([A-Za-z0-9\-]{0,61}[A-Za-z0-9])?)+$`)
var idRe = regexp.MustCompile(`^[0-9a-f]{8,64}$`)

// ValidAddress says whether s is a plain mailbox: no display name, no quotes, no comments, no list, no control character.
func ValidAddress(s string) bool {
	return len(s) <= 254 && mailRe.MatchString(s) && !strings.Contains(s, "..")
}

func (m MailRequest) check() bool {
	if !ValidAddress(m.From) || len(m.To) == 0 || len(m.To) > maxMailRecipients || len(m.Subject) > maxSubject || !idRe.MatchString(m.MessageID) {
		return false
	}
	for _, r := range m.To {
		if !ValidAddress(r) {
			return false
		}
	}
	for _, s := range []string{m.Subject, m.Username} {
		if strings.ContainsAny(s, "\r\n\x00") {
			return false
		}
	}
	return (m.Username == "") == (m.Password == "") && !strings.ContainsAny(m.Password, "\r\n\x00") && !strings.ContainsAny(m.Username, "\r\n\x00:")
}

// message builds the RFC 5322 text: fixed headers, a base64 body (no line of the body can look like a command or a header, and no dot stuffing
// is needed), CRLF line ends.
func (m MailRequest) message() []byte {
	ctype, body := "text/plain", m.Text
	if m.HTML != "" {
		ctype, body = "text/html", m.HTML
	}
	subj := m.Subject
	for _, r := range subj {
		if r > 126 || r < 32 {
			subj = mime.BEncoding.Encode("utf-8", subj)
			break
		}
	}
	date := m.Date
	if date.IsZero() {
		date = time.Now()
	}
	var b strings.Builder
	h := func(k, v string) { b.WriteString(k + ": " + v + "\r\n") }
	h("From", m.From)
	h("To", strings.Join(m.To, ", "))
	h("Subject", subj)
	h("Date", date.UTC().Format(time.RFC1123Z))
	h("Message-ID", "<"+m.MessageID+"@nebula.invalid>")
	h("MIME-Version", "1.0")
	h("Content-Type", ctype+"; charset=utf-8")
	h("Content-Transfer-Encoding", "base64")
	h("Auto-Submitted", "auto-generated")
	b.WriteString("\r\n")
	enc := base64.StdEncoding.EncodeToString([]byte(body))
	for len(enc) > 76 {
		b.WriteString(enc[:76] + "\r\n")
		enc = enc[76:]
	}
	b.WriteString(enc + "\r\n")
	return []byte(b.String())
}

func (d *Dialer) smtpMode(port int) (string, bool) {
	if d.o.SMTPPorts != nil {
		m, ok := d.o.SMTPPorts[port]
		return m, ok
	}
	m, ok := defaultSMTPPorts[port]
	return m, ok
}

// capConn bounds what a relay can make us read or write. net/smtp reads a reply line without a limit, so a relay that never ends a line (or
// a reply) would fill memory until the deadline. Reading stops with errMailLimit when one line passes maxReplyLine bytes or the total passes
// maxMailRead; the check works on the bytes as they come, before anything is buffered by the caller. Writes are capped too.
type capConn struct {
	net.Conn
	line, read, wrote int
	tripped           *atomic.Bool
}

var errMailLimit = errors.New("notify: the relay sent more than allowed")

func (c *capConn) Read(p []byte) (int, error) {
	if c.tripped.Load() {
		return 0, errMailLimit
	}
	if room := maxMailRead - c.read; room < len(p) {
		if room <= 0 {
			c.tripped.Store(true)
			return 0, errMailLimit
		}
		p = p[:room]
	}
	n, err := c.Conn.Read(p)
	c.read += n
	for _, b := range p[:n] {
		if b == '\n' {
			c.line = 0
		} else if c.line++; c.line > maxReplyLine {
			c.tripped.Store(true)
			return 0, errMailLimit
		}
	}
	if c.read >= maxMailRead && err == nil && n == 0 {
		c.tripped.Store(true)
		return 0, errMailLimit
	}
	return n, err
}

func (c *capConn) Write(p []byte) (int, error) {
	if c.wrote+len(p) > maxMailWrite {
		c.tripped.Store(true)
		return 0, errMailLimit
	}
	c.wrote += len(p)
	return c.Conn.Write(p)
}

// SendMail performs one SMTP transaction to a relay and returns a status class. It never returns an error and keeps nothing of the reply:
// a 4yz answer is the retry class (status_5xx), a 5yz answer the permanent one (status_4xx), a relay that will not secure the connection is
// refused.
func (d *Dialer) SendMail(ctx context.Context, m MailRequest) (out Response) {
	mode, ok := d.smtpMode(m.Port)
	if !ok || !m.check() {
		return Response{Result: ResultBlocked}
	}
	max := m.MaxBody
	if max <= 0 {
		max = 16 << 10
	}
	msg := m.message()
	if len(msg) > max {
		return Response{Result: ResultLimit}
	}
	addr, res := d.Pin(ctx, m.Host)
	if res != "" {
		return Response{Result: res}
	}
	pol := d.o.Policy
	nd := &net.Dialer{Timeout: d.o.Connect, Control: func(_, address string, _ syscall.RawConn) error {
		ap, err := netip.ParseAddrPort(address)
		if err != nil || netguard.Check(ap.Addr(), pol(), nil, d.o.AllowLoopback) != nil {
			return errBlocked
		}
		return nil
	}}
	cctx, cancel := context.WithTimeout(ctx, 2*d.o.Timeout)
	defer cancel()
	raw, err := nd.DialContext(cctx, "tcp", net.JoinHostPort(addr.String(), strconv.Itoa(m.Port)))
	if err != nil {
		return Response{Result: classify(err)}
	}
	defer raw.Close()
	var tripped atomic.Bool
	var conn net.Conn = &capConn{Conn: raw, tripped: &tripped}
	defer func() {
		if tripped.Load() {
			out = Response{Result: ResultLimit}
		}
	}()
	_ = conn.SetDeadline(time.Now().Add(2 * d.o.Timeout))
	cfg := &tls.Config{MinVersion: tls.VersionTLS12}
	if d.o.TLS != nil {
		cfg = d.o.TLS.Clone()
		cfg.MinVersion = tls.VersionTLS12
	}
	cfg.ServerName = m.Host
	var c *smtp.Client
	if mode == "tls" {
		tc := tls.Client(conn, cfg)
		if err := tc.HandshakeContext(cctx); err != nil {
			return Response{Result: classify(err)}
		}
		if c, err = smtp.NewClient(tc, m.Host); err != nil { // tc sits on the capped connection (net/smtp needs the *tls.Conn itself to allow AUTH)
			return smtpFail(err)
		}
	} else {
		if c, err = smtp.NewClient(conn, m.Host); err != nil {
			return smtpFail(err)
		}
		// EHLO is the only thing sent before TLS. A relay that does not offer STARTTLS (or whose offer was stripped on the way) is a permanent
		// refusal: nothing, not the login and not the message, goes in clear.
		if ok, _ := c.Extension("STARTTLS"); !ok {
			return Response{Result: ResultBlocked}
		}
		if err := c.StartTLS(cfg); err != nil {
			var te *textproto.Error
			if errors.As(err, &te) {
				return Response{Result: ResultBlocked} // the relay refused to start TLS: same as not offering it
			}
			return Response{Result: classify(err)}
		}
	}
	defer c.Close()
	if m.Username != "" {
		if err := c.Auth(smtp.PlainAuth("", m.Username, m.Password, m.Host)); err != nil {
			return smtpFail(err)
		}
	}
	if err := c.Mail(m.From); err != nil {
		return smtpFail(err)
	}
	for _, r := range m.To {
		if err := c.Rcpt(r); err != nil {
			return smtpFail(err)
		}
	}
	w, err := c.Data()
	if err != nil {
		return smtpFail(err)
	}
	if _, err := w.Write(msg); err != nil {
		return smtpFail(err)
	}
	if err := w.Close(); err != nil {
		return smtpFail(err)
	}
	_ = c.Quit()
	return Response{Result: ResultOK, Status: 250}
}

// smtpFail maps an error to a status class. The text of an error is dropped: it can hold the relay's words, an address or a login.
func smtpFail(err error) Response {
	var te *textproto.Error
	if errors.As(err, &te) {
		switch {
		case te.Code >= 400 && te.Code < 500:
			return Response{Result: Result5xx, Status: te.Code}
		case te.Code >= 500 && te.Code < 600:
			return Response{Result: Result4xx, Status: te.Code}
		}
	}
	if err != nil && strings.Contains(err.Error(), "doesn't support AUTH") {
		return Response{Result: ResultBlocked}
	}
	return Response{Result: classify(err)}
}
