// Package mail sends the transactional e-mail the app needs — address
// verification and password reset links — over SMTP.
//
// The mailer is optional: with MAIL_SMTP_HOST unset, New returns nil and
// callers skip sending (logging that they did) instead of failing the request,
// the same way a nil Notifier skips notifications. Nothing in this package
// logs message contents or credentials.
package mail

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"mime"
	"net"
	netmail "net/mail"
	"net/smtp"
	"strconv"
	"strings"
	"time"
)

// Message is one plain-text e-mail. To, Subject and Text are written into the
// RFC 5322 message; To and Subject must not contain newlines (they are
// validated on send).
type Message struct {
	To      string
	Subject string
	Text    string
}

// Sender delivers a Message.
type Sender interface {
	Send(ctx context.Context, msg Message) error
}

// SMTP transport modes.
const (
	// ModeStartTLS upgrades a plaintext connection when the server offers
	// STARTTLS, and fails when it does not — credentials are never sent in the
	// clear by accident.
	ModeStartTLS = "starttls"
	// ModeImplicit speaks TLS from the first byte (the port-465 style).
	ModeImplicit = "implicit"
	// ModeNone is plaintext. Only for a relay on localhost or a trusted
	// network; remote SMTP credentials are refused over plaintext anyway.
	ModeNone = "none"
)

// SMTPConfig configures the transport. An empty Host disables the mailer.
type SMTPConfig struct {
	Host     string
	Port     int
	Username string
	Password string
	// Mode is one of ModeStartTLS (the default when empty), ModeImplicit or
	// ModeNone.
	Mode string
	// From is the bare sender address (no display name) used for the envelope
	// and the From header.
	From string
}

// dialContext is a variable so tests can simulate connection failures.
var dialContext = new(net.Dialer).DialContext

// tlsConfig builds the client TLS configuration for the given hostname. It is
// a variable so tests can point the client at a test certificate authority.
var tlsConfig = func(host string) *tls.Config {
	return &tls.Config{ServerName: host}
}

// sendTimeout bounds the whole SMTP conversation. A server that accepts the
// connection and then goes silent must not be able to hang the request
// forever. It is a variable so tests can shrink it.
var sendTimeout = 30 * time.Second

type smtpSender struct {
	cfg  SMTPConfig
	addr string
}

// New returns the configured Sender, or nil when the mailer is disabled (an
// empty Host). The disabled case returns a plain nil interface, so callers can
// simply check `sender != nil`.
func New(cfg SMTPConfig) Sender {
	if strings.TrimSpace(cfg.Host) == "" {
		return nil
	}
	return &smtpSender{
		cfg:  cfg,
		addr: net.JoinHostPort(cfg.Host, strconv.Itoa(cfg.Port)),
	}
}

// Send delivers one message over a fresh connection. Every failure is
// returned (never logged here) so the caller can decide how loud to be; the
// message contents are never part of an error.
func (s *smtpSender) Send(ctx context.Context, msg Message) error {
	if err := validateMessage(msg); err != nil {
		return err
	}
	mode := strings.ToLower(strings.TrimSpace(s.cfg.Mode))
	if mode == "" {
		mode = ModeStartTLS
	}
	if mode != ModeStartTLS && mode != ModeImplicit && mode != ModeNone {
		return fmt.Errorf("mail: unknown mode %q (want starttls, implicit or none)", s.cfg.Mode)
	}

	conn, err := dialContext(ctx, "tcp", s.addr)
	if err != nil {
		return fmt.Errorf("mail: dial %s: %w", s.addr, err)
	}
	_ = conn.SetDeadline(time.Now().Add(sendTimeout))
	if mode == ModeImplicit {
		tlsConn := tls.Client(conn, tlsConfig(s.cfg.Host))
		if err := tlsConn.Handshake(); err != nil {
			_ = conn.Close()
			return fmt.Errorf("mail: TLS handshake with %s: %w", s.addr, err)
		}
		conn = tlsConn
	}

	client, err := smtp.NewClient(conn, s.cfg.Host)
	if err != nil {
		_ = conn.Close()
		return fmt.Errorf("mail: SMTP handshake with %s: %w", s.addr, err)
	}
	// The connection closes when Send returns, on every path, instead of
	// relying on Quit: a server that goes silent mid-conversation must not be
	// able to block a trailing QUIT on a 221 that never arrives.
	defer func() { _ = conn.Close() }()

	if err := s.converse(client, mode, msg); err != nil {
		return err
	}
	// Best effort: the message is accepted by now, so a QUIT failure is not
	// the send failing.
	_ = client.Quit()
	return nil
}

// converse runs the post-handshake conversation: the optional upgrade and
// authentication, then the message itself.
func (s *smtpSender) converse(client *smtp.Client, mode string, msg Message) error {
	if mode == ModeStartTLS {
		ok, _ := client.Extension("STARTTLS")
		if !ok {
			return fmt.Errorf("mail: %s does not offer STARTTLS (set MAIL_SMTP_MODE=none for a trusted local relay)", s.addr)
		}
		if err := client.StartTLS(tlsConfig(s.cfg.Host)); err != nil {
			return fmt.Errorf("mail: STARTTLS with %s: %w", s.addr, err)
		}
	}
	if s.cfg.Username != "" {
		auth := smtp.PlainAuth("", s.cfg.Username, s.cfg.Password, s.cfg.Host)
		if err := client.Auth(auth); err != nil {
			return fmt.Errorf("mail: AUTH with %s: %w", s.addr, err)
		}
	}

	if err := client.Mail(s.cfg.From); err != nil {
		return fmt.Errorf("mail: MAIL FROM: %w", err)
	}
	if err := client.Rcpt(msg.To); err != nil {
		return fmt.Errorf("mail: RCPT TO: %w", err)
	}
	w, err := client.Data()
	if err != nil {
		return fmt.Errorf("mail: DATA: %w", err)
	}
	if _, err := w.Write(buildMessage(s.cfg.From, msg)); err != nil {
		// Deliberately no w.Close(): the data writer's Close waits for the
		// server's 250, which never comes for a half-written message, and
		// would stall the request until the conversation deadline. The
		// deferred connection close tears the exchange down instead.
		return fmt.Errorf("mail: writing message: %w", err)
	}
	if err := w.Close(); err != nil {
		return fmt.Errorf("mail: ending message: %w", err)
	}
	return nil
}

// validateMessage rejects recipients and subjects that could break (or inject
// into) the message headers.
func validateMessage(msg Message) error {
	if strings.ContainsAny(msg.To, "\r\n") || strings.ContainsAny(msg.Subject, "\r\n") {
		return errors.New("mail: message headers must not contain newlines")
	}
	if _, err := netmail.ParseAddress(msg.To); err != nil {
		return fmt.Errorf("mail: invalid recipient %q", msg.To)
	}
	return nil
}

// buildMessage renders the RFC 5322 message: headers plus the plain-text body.
// The body's line endings are normalised to CRLF, which the SMTP DATA writer
// then dot-stuffs.
func buildMessage(from string, msg Message) []byte {
	var b strings.Builder
	fmt.Fprintf(&b, "From: %s\r\n", from)
	fmt.Fprintf(&b, "To: %s\r\n", msg.To)
	fmt.Fprintf(&b, "Subject: %s\r\n", mime.QEncoding.Encode("utf-8", msg.Subject))
	b.WriteString("MIME-Version: 1.0\r\n")
	b.WriteString("Content-Type: text/plain; charset=utf-8\r\n")
	b.WriteString("\r\n")
	b.WriteString(strings.ReplaceAll(msg.Text, "\r\n", "\n"))
	b.WriteString("\r\n")
	return []byte(b.String())
}
