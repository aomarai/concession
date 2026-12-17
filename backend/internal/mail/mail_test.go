package mail

import (
	"bufio"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/base64"
	"errors"
	"fmt"
	"math/big"
	"net"
	"strings"
	"sync"
	"testing"
	"time"
)

// fakeSMTP is a minimal in-process SMTP server: enough of the protocol for
// net/smtp to talk to it, configurable to advertise STARTTLS/AUTH, to fail at
// a given command, or to drop the connection.
type fakeSMTP struct {
	listener net.Listener
	cert     *tls.Certificate // nil: a STARTTLS upgrade fails the handshake

	// implicitTLS wraps the connection in TLS immediately, before the
	// SMTP banner — the implicit-TLS mode net/smtp expects.
	implicitTLS bool

	advertiseSTARTTLS bool
	advertiseAUTH     bool
	failAt            string // "MAIL", "RCPT", "DATA", "DATA_CLOSE"
	authFails         bool
	closeImmediately  bool
	silent            bool // accepts the connection and never speaks
	done              chan struct{}

	mu   sync.Mutex
	seen fakeSeen
}

type fakeSeen struct {
	tls      bool
	authUser string
	mailFrom string
	rcptTo   string
	data     string
}

func (f *fakeSMTP) observe(fn func(s fakeSeen)) {
	f.mu.Lock()
	defer f.mu.Unlock()
	fn(f.seen)
}

// startFakeSMTP starts a server on 127.0.0.1 and returns its port. The port
// is also the address tests connect to; net/smtp treats "127.0.0.1" as
// localhost for PLAIN auth purposes.
func startFakeSMTP(t *testing.T, f *fakeSMTP) int {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	f.listener = ln
	f.done = make(chan struct{})
	go func() {
		conn, err := ln.Accept()
		if err != nil {
			return // listener closed at cleanup
		}
		defer conn.Close()
		f.handle(conn)
	}()
	t.Cleanup(func() {
		close(f.done)
		_ = ln.Close()
	})
	_, portStr, err := net.SplitHostPort(ln.Addr().String())
	if err != nil {
		t.Fatalf("split address: %v", err)
	}
	port := 0
	if _, err := fmt.Sscanf(portStr, "%d", &port); err != nil {
		t.Fatalf("parse port: %v", err)
	}
	return port
}

func (f *fakeSMTP) handle(conn net.Conn) {
	if f.closeImmediately {
		return
	}
	if f.silent {
		<-f.done // block until the test finishes; the client's deadline fires
		return
	}
	if f.implicitTLS {
		if f.cert == nil {
			return
		}
		tlsConn := tls.Server(conn, &tls.Config{Certificates: []tls.Certificate{*f.cert}})
		if err := tlsConn.Handshake(); err != nil {
			return
		}
		conn = tlsConn
		f.mu.Lock()
		f.seen.tls = true
		f.mu.Unlock()
	}
	bw := bufio.NewWriter(conn)
	br := bufio.NewReader(conn)
	fmt.Fprint(bw, "220 localhost ESMTP concession-test\r\n")
	_ = bw.Flush()

	for {
		line, err := br.ReadString('\n')
		if err != nil {
			return
		}
		verb, rest, _ := strings.Cut(strings.TrimRight(line, "\r\n"), " ")
		switch strings.ToUpper(verb) {
		case "EHLO", "HELO":
			f.respondEHLO(rest, bw)
		case "STARTTLS":
			fmt.Fprint(bw, "220 Ready to start TLS\r\n")
			_ = bw.Flush()
			if f.cert == nil {
				return // no certificate: the client's handshake fails
			}
			tlsConn := tls.Server(conn, &tls.Config{Certificates: []tls.Certificate{*f.cert}})
			if err := tlsConn.Handshake(); err != nil {
				return
			}
			f.mu.Lock()
			f.seen.tls = true
			f.mu.Unlock()
			conn = tlsConn
			br = bufio.NewReader(conn)
			bw = bufio.NewWriter(conn)
		case "AUTH":
			f.respondAUTH(rest, bw)
			if f.authFails {
				return
			}
		case "MAIL":
			f.mu.Lock()
			f.seen.mailFrom = angleAddress(rest)
			f.mu.Unlock()
			f.respond(bw, f.failAt == "MAIL", "550 rejected", "250 OK")
		case "RCPT":
			f.mu.Lock()
			f.seen.rcptTo = angleAddress(rest)
			f.mu.Unlock()
			f.respond(bw, f.failAt == "RCPT", "550 rejected", "250 OK")
		case "DATA":
			if f.failAt == "DATA" {
				f.respond(bw, true, "552 rejected", "")
				continue
			}
			fmt.Fprint(bw, "354 End data with <CR><LF>.<CR><LF>\r\n")
			_ = bw.Flush()
			if f.failAt == "DATA_CLOSE" {
				return // the client's write or Close now fails
			}
			data := f.readData(br)
			f.mu.Lock()
			f.seen.data = data
			f.mu.Unlock()
			f.respond(bw, false, "", "250 OK")
		case "QUIT":
			fmt.Fprint(bw, "221 Bye\r\n")
			_ = bw.Flush()
			return
		default:
			f.respond(bw, true, "500 unrecognized command", "")
		}
	}
}

func (f *fakeSMTP) respondEHLO(host string, bw *bufio.Writer) {
	if host == "" {
		f.respond(bw, true, "500 syntax error", "")
		return
	}
	var lines []string
	if f.advertiseSTARTTLS || f.advertiseAUTH {
		lines = append(lines, "250-localhost")
		if f.advertiseSTARTTLS {
			lines = append(lines, "250-STARTTLS")
		}
		if f.advertiseAUTH {
			lines = append(lines, "250-AUTH PLAIN")
		}
		lines = append(lines, "250 SIZE 10485760")
	} else {
		lines = append(lines, "250 localhost")
	}
	fmt.Fprint(bw, strings.Join(lines, "\r\n")+"\r\n")
	_ = bw.Flush()
}

func (f *fakeSMTP) respondAUTH(rest string, bw *bufio.Writer) {
	// Go's plainAuth sends one command: AUTH PLAIN <base64 of "\0user\0pass">.
	mechanism, payload, _ := strings.Cut(rest, " ")
	if strings.ToUpper(mechanism) != "PLAIN" {
		f.respond(bw, true, "504 unimplemented", "")
		return
	}
	raw, err := base64.StdEncoding.DecodeString(payload)
	if err != nil {
		f.respond(bw, true, "535 malformed", "")
		return
	}
	parts := strings.Split(string(raw), "\x00")
	if f.authFails {
		f.respond(bw, false, "", "535 authentication failed")
		return
	}
	if len(parts) >= 2 {
		f.mu.Lock()
		f.seen.authUser = parts[1]
		f.mu.Unlock()
	}
	f.respond(bw, false, "", "235 authentication successful")
}

func (f *fakeSMTP) respond(bw *bufio.Writer, fail bool, failMsg, okMsg string) {
	if fail {
		fmt.Fprint(bw, failMsg+"\r\n")
	} else {
		fmt.Fprint(bw, okMsg+"\r\n")
	}
	_ = bw.Flush()
}

func (f *fakeSMTP) readData(br *bufio.Reader) string {
	var b strings.Builder
	for {
		line, err := br.ReadString('\n')
		if err != nil {
			return b.String()
		}
		line = strings.TrimRight(line, "\r\n")
		if line == "." {
			return b.String()
		}
		b.WriteString(line)
		b.WriteString("\n")
	}
}

// angleAddress extracts the address from "FROM:<a@b>" style commands.
func angleAddress(s string) string {
	_, rest, ok := strings.Cut(s, ":")
	if !ok {
		return s
	}
	return strings.Trim(rest, "<>")
}

// selfSignedCert mints a throwaway certificate for "localhost"/127.0.0.1.
func selfSignedCert(t *testing.T) (tls.Certificate, *x509.Certificate) {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatalf("generate key: %v", err)
	}
	tmpl := &x509.Certificate{
		SerialNumber:          big.NewInt(1),
		Subject:               pkix.Name{CommonName: "concession-test"},
		NotBefore:             time.Now().Add(-time.Hour),
		NotAfter:              time.Now().Add(time.Hour),
		KeyUsage:              x509.KeyUsageDigitalSignature | x509.KeyUsageCertSign,
		ExtKeyUsage:           []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		DNSNames:              []string{"localhost"},
		IPAddresses:           []net.IP{net.ParseIP("127.0.0.1")},
		BasicConstraintsValid: true,
		IsCA:                  true,
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		t.Fatalf("create certificate: %v", err)
	}
	parsed, err := x509.ParseCertificate(der)
	if err != nil {
		t.Fatalf("parse certificate: %v", err)
	}
	return tls.Certificate{Certificate: [][]byte{der}, PrivateKey: key}, parsed
}

// trustTestCert points the client TLS configuration at the test certificate.
func trustTestCert(t *testing.T, parsed *x509.Certificate) {
	t.Helper()
	pool := x509.NewCertPool()
	pool.AddCert(parsed)
	original := tlsConfig
	tlsConfig = func(host string) *tls.Config {
		return &tls.Config{ServerName: host, RootCAs: pool}
	}
	t.Cleanup(func() { tlsConfig = original })
}

func testConfig(port int) SMTPConfig {
	return SMTPConfig{Host: "127.0.0.1", Port: port, From: "concession@example.com", Mode: ModeNone}
}

func sampleMessage() Message {
	return Message{To: "alice@example.com", Subject: "Hello", Text: "Body line.\nSecond line.\n"}
}

func TestNewNilWhenDisabled(t *testing.T) {
	if New(SMTPConfig{}) != nil {
		t.Error("expected a nil sender when the host is empty")
	}
	if New(SMTPConfig{Host: "   "}) != nil {
		t.Error("expected a nil sender when the host is blank")
	}
	if New(SMTPConfig{Host: "smtp.example.com", Port: 587}) == nil {
		t.Error("expected a sender when the host is set")
	}
}

func TestSendNoneMode(t *testing.T) {
	f := &fakeSMTP{}
	port := startFakeSMTP(t, f)
	cfg := testConfig(port)
	cfg.Mode = ModeNone
	sender := New(cfg)

	if err := sender.Send(context.Background(), sampleMessage()); err != nil {
		t.Fatalf("send: %v", err)
	}
	f.observe(func(s fakeSeen) {
		if s.mailFrom != "concession@example.com" {
			t.Errorf("MAIL FROM = %q", s.mailFrom)
		}
		if s.rcptTo != "alice@example.com" {
			t.Errorf("RCPT TO = %q", s.rcptTo)
		}
		for _, want := range []string{
			"From: concession@example.com",
			"To: alice@example.com",
			"Subject: Hello",
			"Content-Type: text/plain; charset=utf-8",
			"Body line.",
			"Second line.",
		} {
			if !strings.Contains(s.data, want) {
				t.Errorf("message data missing %q:\n%s", want, s.data)
			}
		}
	})
}

func TestSendNonASCIISubjectIsEncoded(t *testing.T) {
	f := &fakeSMTP{}
	port := startFakeSMTP(t, f)
	msg := sampleMessage()
	msg.Subject = "Café ✓"

	if err := New(testConfig(port)).Send(context.Background(), msg); err != nil {
		t.Fatalf("send: %v", err)
	}
	f.observe(func(s fakeSeen) {
		if !strings.Contains(s.data, "Subject: =?utf-8?q?") {
			t.Errorf("expected a q-encoded subject, got:\n%s", s.data)
		}
		if strings.Contains(s.data, "Café") {
			t.Errorf("raw non-ASCII subject leaked into the headers:\n%s", s.data)
		}
	})
}

func TestSendImplicitTLS(t *testing.T) {
	cert, parsed := selfSignedCert(t)
	f := &fakeSMTP{cert: &cert, implicitTLS: true}
	port := startFakeSMTP(t, f)
	trustTestCert(t, parsed)

	cfg := testConfig(port)
	cfg.Mode = ModeImplicit
	if err := New(cfg).Send(context.Background(), sampleMessage()); err != nil {
		t.Fatalf("send: %v", err)
	}
	f.observe(func(s fakeSeen) {
		if !s.tls {
			t.Error("expected the conversation to be TLS")
		}
		if s.rcptTo != "alice@example.com" {
			t.Errorf("RCPT TO = %q", s.rcptTo)
		}
	})
}

func TestSendImplicitTLSUntrusted(t *testing.T) {
	cert, _ := selfSignedCert(t)
	f := &fakeSMTP{cert: &cert}
	port := startFakeSMTP(t, f)
	// The client does not trust the test certificate.
	original := tlsConfig
	tlsConfig = func(host string) *tls.Config { return &tls.Config{ServerName: host} }
	t.Cleanup(func() { tlsConfig = original })

	cfg := testConfig(port)
	cfg.Mode = ModeImplicit
	err := New(cfg).Send(context.Background(), sampleMessage())
	if err == nil || !strings.Contains(err.Error(), "TLS handshake") {
		t.Errorf("expected a TLS handshake error, got %v", err)
	}
}

func TestSendStartTLS(t *testing.T) {
	cert, parsed := selfSignedCert(t)
	f := &fakeSMTP{cert: &cert, advertiseSTARTTLS: true}
	port := startFakeSMTP(t, f)
	trustTestCert(t, parsed)

	cfg := testConfig(port)
	cfg.Mode = ModeStartTLS
	if err := New(cfg).Send(context.Background(), sampleMessage()); err != nil {
		t.Fatalf("send: %v", err)
	}
	f.observe(func(s fakeSeen) {
		if !s.tls {
			t.Error("expected the conversation to be upgraded to TLS")
		}
	})
}

func TestSendStartTLSNotOffered(t *testing.T) {
	f := &fakeSMTP{} // no STARTTLS advertised
	port := startFakeSMTP(t, f)
	cfg := testConfig(port)
	cfg.Mode = ModeStartTLS

	err := New(cfg).Send(context.Background(), sampleMessage())
	if err == nil || !strings.Contains(err.Error(), "STARTTLS") {
		t.Errorf("expected an error about the missing STARTTLS extension, got %v", err)
	}
}

func TestSendStartTLSHandshakeFails(t *testing.T) {
	f := &fakeSMTP{advertiseSTARTTLS: true} // cert nil: upgrade fails
	port := startFakeSMTP(t, f)
	cfg := testConfig(port)
	cfg.Mode = ModeStartTLS

	err := New(cfg).Send(context.Background(), sampleMessage())
	if err == nil || !strings.Contains(err.Error(), "STARTTLS") {
		t.Errorf("expected a STARTTLS error, got %v", err)
	}
}

func TestSendWithAuth(t *testing.T) {
	f := &fakeSMTP{advertiseAUTH: true}
	port := startFakeSMTP(t, f)

	cfg := testConfig(port)
	cfg.Mode = ModeNone // 127.0.0.1 counts as localhost, so plaintext auth is allowed
	cfg.Username = "mailer"
	cfg.Password = "s3cret"
	if err := New(cfg).Send(context.Background(), sampleMessage()); err != nil {
		t.Fatalf("send: %v", err)
	}
	f.observe(func(s fakeSeen) {
		if s.authUser != "mailer" {
			t.Errorf("authenticated as %q", s.authUser)
		}
	})
}

func TestSendAuthRejected(t *testing.T) {
	f := &fakeSMTP{advertiseAUTH: true, authFails: true}
	port := startFakeSMTP(t, f)

	cfg := testConfig(port)
	cfg.Mode = ModeNone
	cfg.Username = "mailer"
	cfg.Password = "wrong"
	err := New(cfg).Send(context.Background(), sampleMessage())
	if err == nil || !strings.Contains(err.Error(), "AUTH") {
		t.Errorf("expected an AUTH error, got %v", err)
	}
}

func TestSendDialFailure(t *testing.T) {
	original := dialContext
	dialContext = func(ctx context.Context, network, addr string) (net.Conn, error) {
		return nil, errors.New("connection refused")
	}
	t.Cleanup(func() { dialContext = original })

	err := New(testConfig(1)).Send(context.Background(), sampleMessage())
	if err == nil || !strings.Contains(err.Error(), "dial") {
		t.Errorf("expected a dial error, got %v", err)
	}
}

// failWriteConn counts the bytes written and starts failing after limit, so a
// test can fail the message write while the SMTP commands still go through.
type failWriteConn struct {
	net.Conn
	written int
	limit   int
}

func (c *failWriteConn) Write(p []byte) (int, error) {
	if c.written+len(p) > c.limit {
		return 0, errors.New("write failed")
	}
	c.written += len(p)
	return c.Conn.Write(p)
}

func TestSendWriteFailure(t *testing.T) {
	f := &fakeSMTP{}
	port := startFakeSMTP(t, f)

	original := dialContext
	dialer := new(net.Dialer)
	dialContext = func(ctx context.Context, network, addr string) (net.Conn, error) {
		conn, err := dialer.DialContext(ctx, network, addr)
		if err != nil {
			return nil, err
		}
		// The commands total well under 200 bytes; the message flushes in
		// 4 KiB chunks once the body is bigger than the textproto buffer.
		return &failWriteConn{Conn: conn, limit: 200}, nil
	}
	t.Cleanup(func() { dialContext = original })

	msg := sampleMessage()
	msg.Text = strings.Repeat("x", 8192)

	err := New(testConfig(port)).Send(context.Background(), msg)
	if err == nil || !strings.Contains(err.Error(), "writing message") {
		t.Errorf("expected a writing-message error, got %v", err)
	}
}

func TestSendServerGoesSilent(t *testing.T) {
	f := &fakeSMTP{silent: true}
	port := startFakeSMTP(t, f)

	original := sendTimeout
	sendTimeout = 100 * time.Millisecond
	t.Cleanup(func() { sendTimeout = original })

	err := New(testConfig(port)).Send(context.Background(), sampleMessage())
	if err == nil || !strings.Contains(err.Error(), "SMTP handshake") {
		t.Errorf("expected an SMTP handshake timeout, got %v", err)
	}
}

func TestSendServerClosesBeforeBanner(t *testing.T) {
	f := &fakeSMTP{closeImmediately: true}
	port := startFakeSMTP(t, f)

	err := New(testConfig(port)).Send(context.Background(), sampleMessage())
	if err == nil || !strings.Contains(err.Error(), "SMTP handshake") {
		t.Errorf("expected an SMTP handshake error, got %v", err)
	}
}

func TestSendCommandFailures(t *testing.T) {
	cases := []struct {
		name   string
		failAt string
		want   string
	}{
		{"MAIL", "MAIL", "MAIL FROM"},
		{"RCPT", "RCPT", "RCPT TO"},
		{"DATA", "DATA", "DATA"},
		{"DATA_CLOSE", "DATA_CLOSE", "mail:"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f := &fakeSMTP{failAt: tc.failAt}
			port := startFakeSMTP(t, f)
			err := New(testConfig(port)).Send(context.Background(), sampleMessage())
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Errorf("expected an error containing %q, got %v", tc.want, err)
			}
		})
	}
}

func TestSendRejectsBadMessages(t *testing.T) {
	// No server needed: validation happens before dialing.
	sender := New(SMTPConfig{Host: "127.0.0.1", Port: 1, From: "a@b.c"})
	cases := []struct {
		name string
		msg  Message
		want string
	}{
		{"empty recipient", Message{Subject: "s"}, "invalid recipient"},
		{"malformed recipient", Message{To: "not-an-email", Subject: "s"}, "invalid recipient"},
		{"newline in subject", Message{To: "a@b.c", Subject: "s\nX-Evil: 1"}, "newlines"},
		{"newline in recipient", Message{To: "a@b.c\nX-Evil: 1", Subject: "s"}, "newlines"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := sender.Send(context.Background(), tc.msg)
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Errorf("expected an error containing %q, got %v", tc.want, err)
			}
		})
	}
}

func TestSendUnknownMode(t *testing.T) {
	cfg := testConfig(1) // never dialed: the mode is checked first
	cfg.Mode = "bogus"
	err := New(cfg).Send(context.Background(), sampleMessage())
	if err == nil || !strings.Contains(err.Error(), "unknown mode") {
		t.Errorf("expected an unknown-mode error, got %v", err)
	}
}

func TestSendEmptyModeDefaultsToStartTLS(t *testing.T) {
	f := &fakeSMTP{} // does not advertise STARTTLS
	port := startFakeSMTP(t, f)

	cfg := testConfig(port)
	cfg.Mode = "" // the empty mode must behave like starttls
	err := New(cfg).Send(context.Background(), sampleMessage())
	if err == nil || !strings.Contains(err.Error(), "STARTTLS") {
		t.Errorf("expected the empty mode to default to starttls, got %v", err)
	}
}

func TestBuildMessageNormalizesBody(t *testing.T) {
	msg := Message{To: "a@b.c", Subject: "S", Text: "one\r\ntwo\nthree\r\n"}
	got := string(buildMessage("from@x.y", msg))
	want := "From: from@x.y\r\n" +
		"To: a@b.c\r\n" +
		"Subject: S\r\n" +
		"MIME-Version: 1.0\r\n" +
		"Content-Type: text/plain; charset=utf-8\r\n" +
		"\r\n" +
		"one\ntwo\nthree\n\r\n"
	if got != want {
		t.Errorf("buildMessage() =\n%q\nwant\n%q", got, want)
	}
}
