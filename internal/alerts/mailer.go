package alerts

import (
	"crypto/tls"
	"fmt"
	"net"
	"net/smtp"
	"strconv"
	"strings"
	"time"
)

func sanitizeHeader(s string) string {
	r := strings.NewReplacer("\r", " ", "\n", " ", "\x00", "")
	return strings.TrimSpace(r.Replace(s))
}

func buildRFC5322Message(from, to, subject, body string, now time.Time) []byte {
	cleanFrom := sanitizeHeader(from)
	cleanTo := sanitizeHeader(to)
	cleanSubj := sanitizeHeader(subject)
	var b strings.Builder
	fmt.Fprintf(&b, "From: PortixOS Alerts <%s>\r\n", cleanFrom)
	fmt.Fprintf(&b, "To: <%s>\r\n", cleanTo)
	fmt.Fprintf(&b, "Subject: %s\r\n", cleanSubj)
	fmt.Fprintf(&b, "Date: %s\r\n", now.UTC().Format(time.RFC1123Z))
	b.WriteString("MIME-Version: 1.0\r\n")
	b.WriteString("Content-Type: text/plain; charset=UTF-8\r\n")
	b.WriteString("\r\n")
	normBody := strings.ReplaceAll(strings.ReplaceAll(body, "\r\n", "\n"), "\n", "\r\n")
	b.WriteString(normBody)
	if !strings.HasSuffix(normBody, "\r\n") {
		b.WriteString("\r\n")
	}
	return []byte(b.String())
}

func decorateSMTPError(err error) error {
	if err == nil {
		return nil
	}
	msg := err.Error()
	low := strings.ToLower(msg)
	if strings.Contains(msg, "535") || strings.Contains(low, "badcredentials") || strings.Contains(low, "username and password not accepted") {
		return fmt.Errorf("%w — use a 16-character Google App Password (requires 2-Step Verification at myaccount.google.com/apppasswords)", err)
	}
	return err
}

func sendSMTP(cfg Config, appPassword, subject, body string) error {
	host := cfg.SMTPHost
	if host == "" {
		host = DefaultSMTPHost
	}
	port := cfg.SMTPPort
	if port == 0 {
		port = DefaultSMTPPort
	}
	if cfg.GmailAddress == "" || cfg.RecipientEmail == "" || appPassword == "" {
		return fmt.Errorf("SMTP credentials incomplete (sender, recipient, and App Password required)")
	}

	addr := net.JoinHostPort(host, strconv.Itoa(port))
	dialer := &net.Dialer{Timeout: 15 * time.Second}
	tlsCfg := &tls.Config{
		ServerName: host,
		MinVersion: tls.VersionTLS12,
	}

	var conn net.Conn
	var err error
	if port == 465 {
		conn, err = tls.DialWithDialer(dialer, "tcp", addr, tlsCfg)
	} else {
		conn, err = dialer.Dial("tcp", addr)
	}
	if err != nil {
		return fmt.Errorf("connect %s: %w", addr, err)
	}
	_ = conn.SetDeadline(time.Now().Add(25 * time.Second))

	client, err := smtp.NewClient(conn, host)
	if err != nil {
		_ = conn.Close()
		return fmt.Errorf("smtp handshake: %w", err)
	}
	defer func() {
		_ = client.Close()
	}()

	if port != 465 {
		if ok, _ := client.Extension("STARTTLS"); !ok {
			return fmt.Errorf("SMTP server %s does not advertise STARTTLS", addr)
		}
		if err := client.StartTLS(tlsCfg); err != nil {
			return fmt.Errorf("STARTTLS: %w", err)
		}
	}

	auth := smtp.PlainAuth("", cfg.GmailAddress, appPassword, host)
	if err := client.Auth(auth); err != nil {
		return decorateSMTPError(fmt.Errorf("SMTP auth: %w", err))
	}
	if err := client.Mail(sanitizeHeader(cfg.GmailAddress)); err != nil {
		return decorateSMTPError(fmt.Errorf("SMTP MAIL FROM: %w", err))
	}
	if err := client.Rcpt(sanitizeHeader(cfg.RecipientEmail)); err != nil {
		return decorateSMTPError(fmt.Errorf("SMTP RCPT TO: %w", err))
	}
	w, err := client.Data()
	if err != nil {
		return fmt.Errorf("SMTP DATA: %w", err)
	}
	msg := buildRFC5322Message(cfg.GmailAddress, cfg.RecipientEmail, subject, body, nowFunc())
	if _, err := w.Write(msg); err != nil {
		_ = w.Close()
		return fmt.Errorf("SMTP write: %w", err)
	}
	if err := w.Close(); err != nil {
		return fmt.Errorf("SMTP finalize: %w", err)
	}
	_ = client.Quit()
	return nil
}
