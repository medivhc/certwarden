package alerts

import (
	"bytes"
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/smtp"
	"strings"
	"time"
)

// SMTP TLS modes accepted by SMTPConfig.TLS.
const (
	SMTPTLSStartTLS = "starttls"
	SMTPTLSImplicit = "implicit"
	SMTPTLSNone     = "none"
)

// SMTPConfig configures the SMTP notification channel.
//
// Passwords are supplied by the caller after resolving a file or environment
// variable; they are never read from server.yaml directly.
type SMTPConfig struct {
	Host          string
	Port          int
	Username      string
	Password      string
	From          string
	To            []string
	TLS           string
	SubjectPrefix string
	Timeout       time.Duration
	// Logger receives delivery diagnostics. Nil uses slog.Default().
	Logger *slog.Logger
	// Now is injectable for deterministic tests.
	Now func() time.Time
	// Send replaces the SMTP transport. It is primarily used by tests; nil
	// uses the standard library over a context-aware TCP connection.
	Send func(ctx context.Context, addr string, auth smtp.Auth, from string, to []string, msg []byte) error
}

// SMTP is a synchronous Notifier that delivers alerts as plain-text email.
// Wrap it in an Async notifier when Notify must not block the caller.
type SMTP struct {
	cfg    SMTPConfig
	addr   string
	auth   smtp.Auth
	send   func(ctx context.Context, addr string, auth smtp.Auth, from string, to []string, msg []byte) error
	logger *slog.Logger
	now    func() time.Time
}

// NewSMTP validates cfg and returns a ready channel.
func NewSMTP(cfg SMTPConfig) (*SMTP, error) {
	cfg.Host = strings.TrimSpace(cfg.Host)
	if cfg.Host == "" {
		return nil, errors.New("alerts: smtp host is required")
	}
	if cfg.Port < 0 || cfg.Port > 65535 {
		return nil, fmt.Errorf("alerts: smtp port %d is out of range", cfg.Port)
	}
	if cfg.Port == 0 {
		switch normalizeSMTPTLS(cfg.TLS) {
		case SMTPTLSImplicit:
			cfg.Port = 465
		case SMTPTLSNone:
			cfg.Port = 25
		default:
			cfg.Port = 587
		}
	}
	cfg.TLS = normalizeSMTPTLS(cfg.TLS)
	switch cfg.TLS {
	case SMTPTLSStartTLS, SMTPTLSImplicit, SMTPTLSNone:
	default:
		return nil, fmt.Errorf("alerts: smtp tls mode %q must be starttls, implicit, or none", cfg.TLS)
	}
	cfg.From = strings.TrimSpace(cfg.From)
	if cfg.From == "" {
		return nil, errors.New("alerts: smtp from address is required")
	}
	to := make([]string, 0, len(cfg.To))
	for _, addr := range cfg.To {
		addr = strings.TrimSpace(addr)
		if addr == "" {
			continue
		}
		to = append(to, addr)
	}
	if len(to) == 0 {
		return nil, errors.New("alerts: at least one smtp recipient is required")
	}
	cfg.To = to
	if cfg.Timeout <= 0 {
		cfg.Timeout = 10 * time.Second
	}
	if strings.TrimSpace(cfg.SubjectPrefix) == "" {
		cfg.SubjectPrefix = "[certwarden] "
	}
	logger := cfg.Logger
	if logger == nil {
		logger = slog.Default()
	}
	now := cfg.Now
	if now == nil {
		now = time.Now
	}
	var auth smtp.Auth
	if cfg.Username != "" {
		auth = smtp.PlainAuth("", cfg.Username, cfg.Password, cfg.Host)
	}
	send := cfg.Send
	if send == nil {
		send = func(ctx context.Context, addr string, auth smtp.Auth, from string, to []string, msg []byte) error {
			return sendSMTP(ctx, cfg, addr, auth, from, to, msg)
		}
	}
	return &SMTP{
		cfg:    cfg,
		addr:   net.JoinHostPort(cfg.Host, fmt.Sprintf("%d", cfg.Port)),
		auth:   auth,
		send:   send,
		logger: logger,
		now:    now,
	}, nil
}

func normalizeSMTPTLS(mode string) string {
	switch strings.ToLower(strings.TrimSpace(mode)) {
	case "", SMTPTLSStartTLS:
		return SMTPTLSStartTLS
	case SMTPTLSImplicit:
		return SMTPTLSImplicit
	case SMTPTLSNone:
		return SMTPTLSNone
	default:
		return strings.ToLower(strings.TrimSpace(mode))
	}
}

// Notify implements Notifier by sending one email synchronously.
func (s *SMTP) Notify(ctx context.Context, event Event) error {
	if s == nil {
		return errors.New("alerts: nil smtp notifier")
	}
	if err := ctxError(ctx); err != nil {
		return err
	}
	if ctx == nil {
		ctx = context.Background()
	}
	prepared, err := prepareEvent(event, s.now().UTC())
	if err != nil {
		return err
	}
	msg, err := s.message(prepared)
	if err != nil {
		return err
	}
	sendCtx, cancel := context.WithTimeout(ctx, s.cfg.Timeout)
	defer cancel()
	if err := s.send(sendCtx, s.addr, s.auth, s.cfg.From, s.cfg.To, msg); err != nil {
		return fmt.Errorf("alerts: smtp delivery failed: %w", err)
	}
	s.logger.Debug("alerts: smtp delivered", "event", prepared.Type, "cert_id", prepared.CertificateID)
	return nil
}

// Close implements Channel. SMTP has no background worker to drain.
func (s *SMTP) Close(context.Context) error { return nil }

func (s *SMTP) message(event Event) ([]byte, error) {
	var b bytes.Buffer
	subject := event.Title
	if strings.TrimSpace(subject) == "" {
		subject = event.Type
	}
	fmt.Fprintf(&b, "From: %s\r\n", sanitizeHeader(s.cfg.From))
	fmt.Fprintf(&b, "To: %s\r\n", sanitizeHeader(strings.Join(s.cfg.To, ", ")))
	fmt.Fprintf(&b, "Subject: %s\r\n", sanitizeHeader(s.cfg.SubjectPrefix+subject))
	fmt.Fprintf(&b, "Date: %s\r\n", event.SentAt.Format(time.RFC1123Z))
	fmt.Fprintf(&b, "Message-ID: <%d.%s@certwarden>\r\n", event.SentAt.UnixNano(), sanitizeMessageID(event.Type))
	b.WriteString("MIME-Version: 1.0\r\n")
	b.WriteString("Content-Type: text/plain; charset=UTF-8\r\n")
	b.WriteString("Content-Transfer-Encoding: 8bit\r\n")
	b.WriteString("\r\n")
	b.WriteString(sanitizeBody(s.body(event)))
	return b.Bytes(), nil
}

func (s *SMTP) body(event Event) string {
	var b strings.Builder
	fmt.Fprintf(&b, "Event: %s\n", event.Type)
	fmt.Fprintf(&b, "Severity: %s\n", event.Severity)
	if event.CertificateID != "" {
		fmt.Fprintf(&b, "Certificate: %s\n", event.CertificateID)
	}
	if event.PrimaryDomain != "" {
		fmt.Fprintf(&b, "Domain: %s\n", event.PrimaryDomain)
	}
	if event.Rule != "" {
		fmt.Fprintf(&b, "Rule: %s\n", event.Rule)
	}
	if event.DaysLeft != nil {
		fmt.Fprintf(&b, "Days left: %d\n", *event.DaysLeft)
	}
	if event.NotAfter != nil {
		fmt.Fprintf(&b, "Not after: %s\n", event.NotAfter.UTC().Format(time.RFC3339))
	}
	if event.RenewalID != "" {
		fmt.Fprintf(&b, "Renewal: %s\n", event.RenewalID)
	}
	if event.Trigger != "" {
		fmt.Fprintf(&b, "Trigger: %s\n", event.Trigger)
	}
	if event.Message != "" {
		fmt.Fprintf(&b, "\n%s\n", event.Message)
	}
	if event.Error != "" {
		fmt.Fprintf(&b, "\nError: %s\n", event.Error)
	}
	fmt.Fprintf(&b, "\nSent at: %s\n", event.SentAt.UTC().Format(time.RFC3339))
	return b.String()
}

func sanitizeHeader(value string) string {
	value = strings.ReplaceAll(value, "\r\n", " ")
	value = strings.ReplaceAll(value, "\r", " ")
	return strings.ReplaceAll(value, "\n", " ")
}

func sanitizeMessageID(value string) string {
	var b strings.Builder
	for _, r := range value {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9', r == '.', r == '-', r == '_':
			b.WriteRune(r)
		default:
			b.WriteByte('.')
		}
	}
	if b.Len() == 0 {
		return "alert"
	}
	return b.String()
}

// sanitizeBody normalises line endings so an SMTP server never sees a bare LF
// inside DATA, which some strict relays reject.
func sanitizeBody(body string) string {
	body = strings.ReplaceAll(body, "\r\n", "\n")
	body = strings.ReplaceAll(body, "\r", "\n")
	return strings.ReplaceAll(body, "\n", "\r\n")
}

func sendSMTP(ctx context.Context, cfg SMTPConfig, addr string, auth smtp.Auth, from string, to []string, msg []byte) error {
	dialer := &net.Dialer{}
	conn, err := dialer.DialContext(ctx, "tcp", addr)
	if err != nil {
		return err
	}
	defer conn.Close()
	if deadline, ok := ctx.Deadline(); ok {
		_ = conn.SetDeadline(deadline)
	}
	host := cfg.Host
	if cfg.TLS == SMTPTLSImplicit {
		tlsConn := tls.Client(conn, &tls.Config{ServerName: host, MinVersion: tls.VersionTLS12})
		if err := tlsConn.HandshakeContext(ctx); err != nil {
			return fmt.Errorf("smtp: tls handshake: %w", err)
		}
		conn = tlsConn
	}
	client, err := smtp.NewClient(conn, host)
	if err != nil {
		return err
	}
	defer client.Close()
	if cfg.TLS == SMTPTLSStartTLS {
		if ok, _ := client.Extension("STARTTLS"); !ok {
			return errors.New("smtp: server does not advertise STARTTLS")
		}
		if err := client.StartTLS(&tls.Config{ServerName: host, MinVersion: tls.VersionTLS12}); err != nil {
			return fmt.Errorf("smtp: starttls: %w", err)
		}
	}
	if auth != nil {
		if err := client.Auth(auth); err != nil {
			return fmt.Errorf("smtp: auth: %w", err)
		}
	}
	if err := client.Mail(from); err != nil {
		return err
	}
	for _, rcpt := range to {
		if err := client.Rcpt(rcpt); err != nil {
			return err
		}
	}
	writer, err := client.Data()
	if err != nil {
		return err
	}
	if _, err := writer.Write(msg); err != nil {
		_ = writer.Close()
		return err
	}
	if err := writer.Close(); err != nil {
		return err
	}
	return client.Quit()
}
