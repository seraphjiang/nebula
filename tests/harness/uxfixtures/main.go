// Command uxfixtures runs the two local fixtures of the UX review (docs/TESTING.md, "UX fixtures"): a loopback SMTP relay that records mail,
// and a loopback https extension center whose certificate is generated here, in memory, and never committed. Everything binds 127.0.0.1 on a
// random port. The certificate is written only to --dir (a directory the caller made) as cert.pem so the caller can trust it for ONE process
// (SSL_CERT_FILE of the server it starts); nothing is installed in any system store. The relay accepts any login and keeps the messages; it
// never relays them on.
//
// It prints one JSON line on stdout when both listen:
//
//	{"smtp":{"host","port"},"center":{"url","indexKey","publisherKey","namespaces"},"cert":"<path>"}
//
// and then reads commands from stdin, one per line, answering one line each:
//
//	block     the center revokes acme.reports 1.1.0 ("blocked" after the next store refresh of a subscriber)
//	unblock   the center withdraws that revocation
//	mail      the messages the relay holds, as JSON
//	quit      stop (closing stdin also stops)
package main

import (
	"bufio"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/json"
	"encoding/pem"
	"flag"
	"fmt"
	"math/big"
	"net"
	"net/http"
	"net/textproto"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"nebula.dev/nebula/core/server/extsrc/exttest"
	"nebula.dev/nebula/core/server/pkg"
	"nebula.dev/nebula/core/server/registry"
	"nebula.dev/nebula/core/server/sign"
)

const (
	extID    = "acme.reports"
	older    = "1.0.0"
	newer    = "1.1.0"
	namespce = "acme."
)

func die(err error) {
	fmt.Fprintln(os.Stderr, "uxfixtures:", err)
	os.Exit(1)
}

func main() {
	dir := flag.String("dir", "", "a directory the caller made; cert.pem is written here (required)")
	smtpPort := flag.Int("smtp-port", 0, "bind the relay on this 127.0.0.1 port (default: a random one; a server dials only 465 and 587, which need privilege)")
	flag.Parse()
	if *dir == "" {
		die(fmt.Errorf("--dir is required"))
	}
	cert, certPEM, err := throwawayCert()
	if err != nil {
		die(err)
	}
	certFile := filepath.Join(*dir, "cert.pem")
	if err := os.WriteFile(certFile, certPEM, 0o600); err != nil {
		die(err)
	}
	tlsCfg := &tls.Config{Certificates: []tls.Certificate{cert}, MinVersion: tls.VersionTLS12}

	relay, err := startRelay(tlsCfg, *smtpPort)
	if err != nil {
		die(err)
	}
	c, err := startCenter(tlsCfg)
	if err != nil {
		die(err)
	}
	out, _ := json.Marshal(map[string]any{
		"smtp":   map[string]any{"host": "127.0.0.1", "port": relay.port},
		"center": map[string]any{"url": c.url, "indexKey": c.idxPub.File(), "publisherKey": c.pubPub.File(), "namespaces": []string{namespce}, "extension": extID, "versions": []string{older, newer}},
		"cert":   certFile,
	})
	fmt.Println(string(out))
	sc := bufio.NewScanner(os.Stdin)
	for sc.Scan() {
		switch strings.TrimSpace(sc.Text()) {
		case "block":
			c.seal(registry.Revocation{ID: extID, Version: newer, Reason: "fixture: the publisher withdrew this version"})
			fmt.Println("ok")
		case "unblock":
			c.seal(registry.Revocation{ID: extID, Version: newer, Withdrawn: true})
			fmt.Println("ok")
		case "mail":
			b, _ := json.Marshal(relay.messages())
			fmt.Println(string(b))
		case "quit":
			return
		default:
			fmt.Println("error: unknown command")
		}
	}
}

// throwawayCert makes a self-signed end-entity certificate (not a CA: it is its own trust anchor and cannot sign for any other name; R199-02) for 127.0.0.1 and localhost, valid for a day, with a key that lives only in this process.
func throwawayCert() (tls.Certificate, []byte, error) {
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return tls.Certificate{}, nil, err
	}
	serial, _ := rand.Int(rand.Reader, big.NewInt(1<<62))
	tpl := &x509.Certificate{
		SerialNumber: serial, Subject: pkix.Name{CommonName: "nebula ux fixture (throwaway)"},
		NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(24 * time.Hour),
		KeyUsage: x509.KeyUsageDigitalSignature, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		BasicConstraintsValid: true, IsCA: false, IPAddresses: []net.IP{net.ParseIP("127.0.0.1")}, DNSNames: []string{"localhost"},
	}
	der, err := x509.CreateCertificate(rand.Reader, tpl, tpl, &key.PublicKey, key)
	if err != nil {
		return tls.Certificate{}, nil, err
	}
	return tls.Certificate{Certificate: [][]byte{der}, PrivateKey: key}, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}), nil
}

// ---- the center ----

type center struct {
	mu     sync.Mutex
	files  map[string][]byte
	idx    registry.Index
	idxKey sign.SecretKey
	idxPub sign.PublicKey
	pubPub sign.PublicKey
	serial int64
	url    string
}

func startCenter(tlsCfg *tls.Config) (*center, error) {
	c := &center{files: map[string][]byte{}, serial: 100}
	var err error
	if c.idxKey, c.idxPub, err = sign.GenerateKey(); err != nil {
		return nil, err
	}
	pubKey, pubPub, err := sign.GenerateKey()
	if err != nil {
		return nil, err
	}
	c.pubPub = pubPub
	c.idx = registry.Index{Schema: 1}
	ext := registry.Extension{ID: extID, Name: "Reports", Publisher: "acme"}
	for _, v := range []string{older, newer} {
		work, err := os.MkdirTemp("", "uxfixtures-pkg-")
		if err != nil {
			return nil, err
		}
		_ = os.MkdirAll(filepath.Join(work, "web"), 0o755)
		_ = os.WriteFile(filepath.Join(work, "nebula.json"), []byte(exttest.Manifest(extID, v, []string{"kv"})), 0o644)
		_ = os.WriteFile(filepath.Join(work, "web", "index.js"), []byte("export default {v:'"+v+"'}"), 0o644)
		archive, err := pkg.Pack(work, pkg.Limits{})
		os.RemoveAll(work)
		if err != nil {
			return nil, err
		}
		p, err := pkg.Read(archive, pkg.Limits{})
		if err != nil {
			return nil, err
		}
		rel := fmt.Sprintf("%s/%s/%s-%s.nebulaext", extID, v, extID, v)
		c.files[rel] = archive
		c.files[rel+".minisig"] = []byte(exttest.Sign(pubKey, archive, extID, v))
		ext.Versions = append(ext.Versions, registry.Version{Version: v, Permissions: []string{"kv"}, SHA256: p.Digest, Size: int64(len(archive))})
	}
	c.idx.Extensions = []registry.Extension{ext}
	c.seal()
	ln, err := tls.Listen("tcp", "127.0.0.1:0", tlsCfg)
	if err != nil {
		return nil, err
	}
	c.url = "https://" + ln.Addr().String()
	srv := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		c.mu.Lock()
		b, ok := c.files[strings.TrimPrefix(r.URL.Path, "/")]
		c.mu.Unlock()
		if !ok {
			http.NotFound(w, r)
			return
		}
		_, _ = w.Write(b)
	}), ReadHeaderTimeout: 10 * time.Second}
	go func() { _ = srv.Serve(ln) }()
	return c, nil
}

// seal writes the signed index with a fresh serial: an attestation on every version, the namespace map naming the publisher key, and the given revocations.
func (c *center) seal(revoked ...registry.Revocation) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.serial++
	idx := c.idx
	idx.Serial = c.serial
	idx.Namespaces = map[string][]string{namespce: {c.pubPub.ID.String()}}
	idx.Revoked = revoked
	idx.Extensions = nil
	for _, e := range c.idx.Extensions {
		e.Versions = append([]registry.Version(nil), e.Versions...)
		for j := range e.Versions {
			v := &e.Versions[j]
			sig := c.idxKey.Sign(registry.AttestationMessage(e.ID, v.Version, v.SHA256, "ap1"), registry.AttestationComment)
			v.Attestations = []registry.Attestation{{Type: registry.AttestationType, KeyID: c.idxPub.ID.String(), Approval: "ap1", Sig: sig.String()}}
		}
		idx.Extensions = append(idx.Extensions, e)
	}
	out, _ := json.Marshal(idx)
	c.files["index.json"] = out
	c.files["index.json.minisig"] = []byte(c.idxKey.Sign(out, "index").String())
}

// ---- the relay ----

type mailRow struct {
	From string   `json:"from"`
	To   []string `json:"to"`
	Data string   `json:"data"`
	Auth bool     `json:"auth"`
}

type relay struct {
	port int
	mu   sync.Mutex
	rows []mailRow
}

func (r *relay) messages() []mailRow {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]mailRow{}, r.rows...)
}

func startRelay(tlsCfg *tls.Config, port int) (*relay, error) {
	ln, err := net.Listen("tcp", fmt.Sprintf("127.0.0.1:%d", port))
	if err != nil {
		return nil, err
	}
	r := &relay{port: ln.Addr().(*net.TCPAddr).Port}
	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			go r.serve(conn, tlsCfg)
		}
	}()
	return r, nil
}

// serve speaks just enough ESMTP: EHLO, STARTTLS, AUTH (any login), MAIL, RCPT, DATA, RSET, NOOP, QUIT.
func (r *relay) serve(conn net.Conn, tlsCfg *tls.Config) {
	defer func() { conn.Close() }()
	_ = conn.SetDeadline(time.Now().Add(2 * time.Minute))
	tp := textproto.NewConn(conn)
	say := func(f string, a ...any) { _ = tp.PrintfLine(f, a...) }
	say("220 localhost nebula ux fixture relay")
	var cur mailRow
	authed, secure := false, false
	for {
		line, err := tp.ReadLine()
		if err != nil {
			return
		}
		verb, rest, _ := strings.Cut(line, " ")
		switch strings.ToUpper(verb) {
		case "EHLO", "HELO":
			_ = tp.PrintfLine("250-localhost")
			if !secure {
				_ = tp.PrintfLine("250-STARTTLS")
			}
			_ = tp.PrintfLine("250-AUTH PLAIN LOGIN")
			say("250 8BITMIME")
		case "STARTTLS":
			say("220 ready")
			t := tls.Server(conn, tlsCfg)
			if err := t.Handshake(); err != nil {
				return
			}
			conn, secure = t, true
			tp = textproto.NewConn(conn)
		case "AUTH":
			if strings.HasPrefix(strings.ToUpper(rest), "LOGIN") && strings.TrimSpace(rest[len("LOGIN"):]) == "" {
				say("334 VXNlcm5hbWU6")
				_, _ = tp.ReadLine()
				say("334 UGFzc3dvcmQ6")
				_, _ = tp.ReadLine()
			}
			authed = true
			say("235 ok")
		case "MAIL":
			cur = mailRow{From: addr(rest), Auth: authed}
			say("250 ok")
		case "RCPT":
			cur.To = append(cur.To, addr(rest))
			say("250 ok")
		case "DATA":
			say("354 end with .")
			b, err := tp.ReadDotBytes()
			if err != nil {
				return
			}
			cur.Data = string(b)
			r.mu.Lock()
			r.rows = append(r.rows, cur)
			r.mu.Unlock()
			cur = mailRow{}
			say("250 queued")
		case "RSET", "NOOP":
			say("250 ok")
		case "QUIT":
			say("221 bye")
			return
		default:
			say("502 not supported")
		}
	}
}

func addr(s string) string {
	if i := strings.Index(s, "<"); i >= 0 {
		if j := strings.Index(s[i:], ">"); j > 0 {
			return s[i+1 : i+j]
		}
	}
	return strings.TrimSpace(s)
}
