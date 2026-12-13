package notifier

import (
	"bytes"
	"context"
	"crypto/tls"
	"fmt"
	"html/template"
	"net"
	"net/mail"
	"net/smtp"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
)

const (
	smtpDialTimeout    = 10 * time.Second
	smtpCommandTimeout = 15 * time.Second
)

var (
	verifyEmailTmpl = template.Must(template.New("verify").Parse(`<!DOCTYPE html>
<html>
<body style="font-family: -apple-system, sans-serif; background: #0b0f19; color: #f3f4f6; padding: 30px;">
  <div style="max-width: 520px; margin: 0 auto; background: #111827; border: 1px solid #1f2937; border-radius: 12px; padding: 28px;">
    <div style="font-size: 22px; font-weight: bold; color: #38bdf8; margin-bottom: 16px;">PulseWatch</div>
    <h1 style="font-size: 18px; color: #fff;">Verify your email address</h1>
    <p style="color: #9ca3af; font-size: 14px; line-height: 1.5;">Hi {{.Name}}, please click the button below to verify your account.</p>
    <p style="margin: 24px 0;"><a href="{{.ActionURL}}" style="background: #0284c7; color: #fff; padding: 12px 24px; border-radius: 8px; text-decoration: none; font-weight: 600; font-size: 14px;" target="_blank">Verify Email Address</a></p>
    <p style="color: #6b7280; font-size: 12px;">Link expires at {{.ExpiresAt}}.</p>
  </div>
</body>
</html>`))

	resetEmailTmpl = template.Must(template.New("reset").Parse(`<!DOCTYPE html>
<html>
<body style="font-family: -apple-system, sans-serif; background: #0b0f19; color: #f3f4f6; padding: 30px;">
  <div style="max-width: 520px; margin: 0 auto; background: #111827; border: 1px solid #1f2937; border-radius: 12px; padding: 28px;">
    <div style="font-size: 22px; font-weight: bold; color: #38bdf8; margin-bottom: 16px;">PulseWatch</div>
    <h1 style="font-size: 18px; color: #fff;">Reset your password</h1>
    <p style="color: #9ca3af; font-size: 14px; line-height: 1.5;">Hi {{.Name}}, click below to set a new password for your account.</p>
    <p style="margin: 24px 0;"><a href="{{.ActionURL}}" style="background: #dc2626; color: #fff; padding: 12px 24px; border-radius: 8px; text-decoration: none; font-weight: 600; font-size: 14px;" target="_blank">Reset Password</a></p>
    <p style="color: #6b7280; font-size: 12px;">Link expires at {{.ExpiresAt}}.</p>
  </div>
</body>
</html>`))

	incidentOpenedTmpl = template.Must(template.New("incidentOpened").Parse(`<!DOCTYPE html>
<html>
<body style="font-family: -apple-system, sans-serif; background: #0b0f19; color: #f3f4f6; padding: 30px;">
  <div style="max-width: 520px; margin: 0 auto; background: #111827; border: 1px solid #dc2626; border-radius: 10px; padding: 24px;">
    <div style="font-size: 20px; font-weight: bold; color: #ef4444; margin-bottom: 12px;">Service Outage Detected</div>
    <p style="font-size: 15px; color: #d1d5db;">Monitor <strong>{{.MonitorName}}</strong> is currently DOWN.</p>
    <div style="background: #1f2937; padding: 12px; border-radius: 6px; font-family: monospace; font-size: 13px; margin: 16px 0;">
      <div><strong>Target:</strong> {{.MonitorURL}}</div>
      <div><strong>Started:</strong> {{.Timestamp}}</div>
      <div><strong>Reason:</strong> {{.Cause}}</div>
    </div>
    <p style="font-size: 13px; color: #9ca3af;">PulseWatch probe workers will automatically alert you when this service recovers.</p>
  </div>
</body>
</html>`))

	incidentResolvedTmpl = template.Must(template.New("incidentResolved").Parse(`<!DOCTYPE html>
<html>
<body style="font-family: -apple-system, sans-serif; background: #0b0f19; color: #f3f4f6; padding: 30px;">
  <div style="max-width: 520px; margin: 0 auto; background: #111827; border: 1px solid #16a34a; border-radius: 10px; padding: 24px;">
    <div style="font-size: 20px; font-weight: bold; color: #22c55e; margin-bottom: 12px;">Incident Resolved</div>
    <p style="font-size: 15px; color: #d1d5db;">Monitor <strong>{{.MonitorName}}</strong> has recovered and is now UP.</p>
    <div style="background: #1f2937; padding: 12px; border-radius: 6px; font-family: monospace; font-size: 13px; margin: 16px 0;">
      <div><strong>Target:</strong> {{.MonitorURL}}</div>
      <div><strong>Resolved:</strong> {{.Timestamp}}</div>
      <div><strong>Total Downtime:</strong> {{.Duration}}</div>
    </div>
    <p style="font-size: 13px; color: #9ca3af;">Consecutive successful checks have met your configured recovery threshold.</p>
  </div>
</body>
</html>`))
)

type EmailSender struct {
	host     string
	port     int
	user     string
	password string
	from     string
}

func NewEmailSender() *EmailSender {
	port, err := strconv.Atoi(getEnv("SMTP_PORT", "1025"))
	if err != nil {
		port = 1025
	}
	return NewEmailSenderWithConfig(
		getEnv("SMTP_HOST", "localhost"),
		port,
		getEnv("SMTP_USER", ""),
		getEnv("SMTP_PASSWORD", ""),
		getEnv("SMTP_FROM", "PulseWatch <alerts@pulsewatch.dev>"),
	)
}

func NewEmailSenderWithConfig(host string, port int, user, password, from string) *EmailSender {
	return &EmailSender{
		host:     host,
		port:     port,
		user:     user,
		password: password,
		from:     from,
	}
}

func sanitizeHeaderValue(v string) string {
	v = strings.ReplaceAll(v, "\r", " ")
	v = strings.ReplaceAll(v, "\n", " ")
	return strings.TrimSpace(v)
}

func (s *EmailSender) Send(to, subject, textBody, htmlBody string) error {
	return s.SendWithID(context.Background(), to, subject, textBody, htmlBody, "")
}

// SendWithID sends a MIME multipart email with CRLF-sanitized headers and bounded dial/socket deadlines.
func (s *EmailSender) SendWithID(ctx context.Context, to, subject, textBody, htmlBody, messageID string) error {
	cleanTo := sanitizeHeaderValue(to)
	parsedTo, err := mail.ParseAddress(cleanTo)
	if err != nil || parsedTo.Address == "" {
		return fmt.Errorf("invalid recipient email address: %w", err)
	}
	cleanSubject := sanitizeHeaderValue(subject)
	cleanFrom := sanitizeHeaderValue(s.from)

	fromAddr := cleanFrom
	if parsedFrom, err := mail.ParseAddress(cleanFrom); err == nil && parsedFrom.Address != "" {
		fromAddr = parsedFrom.Address
	}

	boundary := fmt.Sprintf("boundary_%d", time.Now().UnixNano())

	var msg bytes.Buffer
	msg.WriteString(fmt.Sprintf("From: %s\r\n", cleanFrom))
	msg.WriteString(fmt.Sprintf("To: %s\r\n", parsedTo.Address))
	msg.WriteString(fmt.Sprintf("Subject: %s\r\n", cleanSubject))
	if id, err := uuid.Parse(messageID); err == nil {
		fmt.Fprintf(&msg, "Message-ID: <%s@pulsewatch.local>\r\n", id.String())
	}
	msg.WriteString("MIME-Version: 1.0\r\n")
	msg.WriteString(fmt.Sprintf("Content-Type: multipart/alternative; boundary=\"%s\"\r\n\r\n", boundary))

	msg.WriteString(fmt.Sprintf("--%s\r\n", boundary))
	msg.WriteString("Content-Type: text/plain; charset=\"UTF-8\"\r\n")
	msg.WriteString("Content-Transfer-Encoding: 8bit\r\n\r\n")
	msg.WriteString(textBody)
	msg.WriteString("\r\n\r\n")

	msg.WriteString(fmt.Sprintf("--%s\r\n", boundary))
	msg.WriteString("Content-Type: text/html; charset=\"UTF-8\"\r\n")
	msg.WriteString("Content-Transfer-Encoding: 8bit\r\n\r\n")
	msg.WriteString(htmlBody)
	msg.WriteString("\r\n\r\n")

	msg.WriteString(fmt.Sprintf("--%s--\r\n", boundary))

	addr := net.JoinHostPort(s.host, strconv.Itoa(s.port))
	var auth smtp.Auth
	if s.user != "" {
		auth = smtp.PlainAuth("", s.user, s.password, s.host)
	}

	dialCtx, cancel := context.WithTimeout(ctx, smtpDialTimeout)
	defer cancel()

	dialer := &net.Dialer{Timeout: smtpDialTimeout}
	var conn net.Conn
	if s.port == 465 {
		tlsDialer := &tls.Dialer{
			NetDialer: dialer,
			Config: &tls.Config{
				ServerName: s.host,
				MinVersion: tls.VersionTLS12,
			},
		}
		conn, err = tlsDialer.DialContext(dialCtx, "tcp", addr)
	} else {
		conn, err = dialer.DialContext(dialCtx, "tcp", addr)
	}
	if err != nil {
		return fmt.Errorf("dial SMTP %s: %w", addr, err)
	}
	defer conn.Close()

	deadline := time.Now().Add(smtpCommandTimeout)
	if ctxDeadline, ok := ctx.Deadline(); ok && ctxDeadline.Before(deadline) {
		deadline = ctxDeadline
	}
	_ = conn.SetDeadline(deadline)

	client, err := smtp.NewClient(conn, s.host)
	if err != nil {
		return fmt.Errorf("create SMTP client: %w", err)
	}
	defer client.Close()

	if s.port != 465 {
		if ok, _ := client.Extension("STARTTLS"); ok {
			tlsCfg := &tls.Config{
				ServerName: s.host,
				MinVersion: tls.VersionTLS12,
			}
			if err := client.StartTLS(tlsCfg); err != nil {
				return fmt.Errorf("SMTP STARTTLS failed: %w", err)
			}
		}
	}

	if auth != nil {
		if err := client.Auth(auth); err != nil {
			return fmt.Errorf("authenticate SMTP: %w", err)
		}
	}

	if err := client.Mail(fromAddr); err != nil {
		return fmt.Errorf("set SMTP sender: %w", err)
	}
	if err := client.Rcpt(parsedTo.Address); err != nil {
		return fmt.Errorf("set SMTP recipient: %w", err)
	}

	w, err := client.Data()
	if err != nil {
		return fmt.Errorf("open SMTP data writer: %w", err)
	}
	if _, err := w.Write(msg.Bytes()); err != nil {
		_ = w.Close()
		return fmt.Errorf("write SMTP body: %w", err)
	}
	if err := w.Close(); err != nil {
		return fmt.Errorf("close SMTP data writer: %w", err)
	}
	return client.Quit()
}

func renderTemplate(t *template.Template, data any) (string, error) {
	var buf bytes.Buffer
	if err := t.Execute(&buf, data); err != nil {
		return "", fmt.Errorf("render email template: %w", err)
	}
	return buf.String(), nil
}

func (s *EmailSender) SendVerification(ctx context.Context, to, name, verificationLink string, expiresAt time.Time, messageID string) error {
	exp := expiresAt.UTC().Format(time.RFC1123)
	textBody := fmt.Sprintf("Hi %s,\n\nPlease verify your email address by visiting:\n%s\n\nThis link expires at %s.\n\nPulseWatch Team",
		name, verificationLink, exp)
	htmlBody, err := renderTemplate(verifyEmailTmpl, struct {
		Name      string
		ActionURL string
		ExpiresAt string
	}{Name: name, ActionURL: verificationLink, ExpiresAt: exp})
	if err != nil {
		return err
	}
	return s.SendWithID(ctx, to, "Verify your PulseWatch account", textBody, htmlBody, messageID)
}

func (s *EmailSender) SendPasswordReset(ctx context.Context, to, name, resetLink string, expiresAt time.Time, messageID string) error {
	exp := expiresAt.UTC().Format(time.RFC1123)
	textBody := fmt.Sprintf("Hi %s,\n\nA password reset was requested. Visit:\n%s\n\nExpires at: %s.\n\nPulseWatch Team",
		name, resetLink, exp)
	htmlBody, err := renderTemplate(resetEmailTmpl, struct {
		Name      string
		ActionURL string
		ExpiresAt string
	}{Name: name, ActionURL: resetLink, ExpiresAt: exp})
	if err != nil {
		return err
	}
	return s.SendWithID(ctx, to, "Reset your PulseWatch password", textBody, htmlBody, messageID)
}

func (s *EmailSender) SendIncidentOpened(ctx context.Context, to, monitorName, monitorURL, cause string, startedAt time.Time, messageID string) error {
	subject := fmt.Sprintf("Outage Alert: %s is DOWN", sanitizeHeaderValue(monitorName))
	timeFormatted := startedAt.UTC().Format(time.RFC1123)

	textBody := fmt.Sprintf("Service Outage Detected!\n\nMonitor: %s\nTarget URL: %s\nDetected at: %s\nCause: %s\n\nPulseWatch is monitoring for recovery.",
		monitorName, monitorURL, timeFormatted, cause)

	htmlBody, err := renderTemplate(incidentOpenedTmpl, struct {
		MonitorName string
		MonitorURL  string
		Timestamp   string
		Cause       string
	}{
		MonitorName: monitorName,
		MonitorURL:  monitorURL,
		Timestamp:   timeFormatted,
		Cause:       cause,
	})
	if err != nil {
		return err
	}
	return s.SendWithID(ctx, to, subject, textBody, htmlBody, messageID)
}

func (s *EmailSender) SendIncidentResolved(ctx context.Context, to, monitorName, monitorURL string, durationSeconds int, resolvedAt time.Time, messageID string) error {
	subject := fmt.Sprintf("Incident Resolved: %s is UP", sanitizeHeaderValue(monitorName))
	timeFormatted := resolvedAt.UTC().Format(time.RFC1123)
	if durationSeconds < 0 {
		durationSeconds = 0
	}
	durationStr := fmt.Sprintf("%dm %ds", durationSeconds/60, durationSeconds%60)

	textBody := fmt.Sprintf("Incident Resolved!\n\nMonitor: %s\nTarget URL: %s\nResolved at: %s\nDowntime Duration: %s\n\nService has met recovery thresholds.",
		monitorName, monitorURL, timeFormatted, durationStr)

	htmlBody, err := renderTemplate(incidentResolvedTmpl, struct {
		MonitorName string
		MonitorURL  string
		Timestamp   string
		Duration    string
	}{
		MonitorName: monitorName,
		MonitorURL:  monitorURL,
		Timestamp:   timeFormatted,
		Duration:    durationStr,
	})
	if err != nil {
		return err
	}
	return s.SendWithID(ctx, to, subject, textBody, htmlBody, messageID)
}

func getEnv(key, fallback string) string {
	if val := os.Getenv(key); val != "" {
		return val
	}
	return fallback
}
