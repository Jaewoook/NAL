package notifier

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"mime"
	"mime/multipart"
	"mime/quotedprintable"
	"net/smtp"
	"net/textproto"
	"strings"
	"time"

	"github.com/jaewoook/security-hub/internal/config"
	"github.com/jaewoook/security-hub/internal/db"
	"github.com/jaewoook/security-hub/internal/models"
)

type Alerter struct {
	cfg          config.EmailConfig
	store        db.AlertStore
	dashboardURL string
	sendMailFunc sendMailFunc
	dialer       dialerFunc
	timeout      time.Duration
	nowFunc      func() time.Time
}

func NewAlerter(cfg config.EmailConfig, store db.AlertStore) *Alerter {
	return &Alerter{
		cfg:          cfg,
		store:        store,
		sendMailFunc: nil, // set to nil so sendEmail uses sendMailWithDialer
		dialer:       defaultDial,
		timeout:      25 * time.Second,
	}
}

// SetDashboardURL configures the clickable Security Hub web dashboard URL embedded in alert emails.
// Non-HTTP(S) or malformed URLs are ignored.
func (a *Alerter) SetDashboardURL(rawURL string) {
	if a == nil {
		return
	}
	a.dashboardURL = sanitizeDashboardURL(rawURL)
}

func (a *Alerter) now() time.Time {
	if a != nil && a.nowFunc != nil {
		return a.nowFunc()
	}
	return time.Now()
}

func sanitizeEmailHeader(s string) string {
	return strings.NewReplacer("\r", "", "\n", "", "\x00", "").Replace(strings.TrimSpace(s))
}

func (a *Alerter) appendFindingIfUnsent(ctx context.Context, findings []alertFinding, seen map[string]struct{}, f alertFinding) []alertFinding {
	if _, dup := seen[f.Fingerprint]; dup {
		return findings
	}
	if a.store != nil {
		if sent, _ := a.store.HasAlertBeenSent(ctx, f.Fingerprint); sent {
			return findings
		}
	}
	seen[f.Fingerprint] = struct{}{}
	return append(findings, f)
}

func (a *Alerter) NotifyScanFindings(ctx context.Context, scan *models.ScanResult) (int, error) {
	if scan == nil || !a.cfg.Enabled {
		return 0, nil
	}
	var findings []alertFinding
	seen := make(map[string]struct{})

	for _, item := range scan.Items {
		nodePrefix := ""
		if item.Node != "" {
			nodePrefix = item.Node + ":"
		}

		for _, v := range item.Vulnerabilities {
			if v.Severity != models.SeverityCritical && v.Severity != models.SeverityHigh {
				continue
			}
			fp := fmt.Sprintf("%scve:%s:%s:%s", nodePrefix, item.TargetType, item.Name, v.ID)
			findings = a.appendFindingIfUnsent(ctx, findings, seen, newCVEFinding(fp, item, v))
		}

		if item.EoL.Status == models.EoLExpired || item.EoL.Status == models.EoLExpiringSoon {
			fp := fmt.Sprintf("%seol:%s:%s:%s:%s", nodePrefix, item.TargetType, item.Name, item.EoL.Cycle, item.EoL.Status)
			findings = a.appendFindingIfUnsent(ctx, findings, seen, newEoLFinding(fp, item))
		}

		if item.BrokenLinkage {
			fp := fmt.Sprintf("%slinkage:%s:%s:%s", nodePrefix, item.TargetType, item.Name, item.CurrentVersion)
			findings = a.appendFindingIfUnsent(ctx, findings, seen, newLinkageFinding(fp, item))
		}
	}

	if len(findings) == 0 {
		return 0, nil
	}

	scannedAt := scan.ScannedAt
	if scannedAt.IsZero() {
		scannedAt = a.now()
	}

	subject, textBody, htmlBody, err := renderScanAlert(findings, scannedAt, a.dashboardURL)
	if err != nil {
		return 0, err
	}
	if err := a.sendEmail(ctx, subject, textBody, htmlBody); err != nil {
		return 0, err
	}

	if a.store != nil {
		for _, f := range findings {
			_ = a.store.RecordAlertSent(ctx, f.Fingerprint, f.AlertType)
		}
	}

	return len(findings), nil
}

func (a *Alerter) NotifyDeadManRollback(ctx context.Context, serviceName, fromVer, toVer, reason string) error {
	if !a.cfg.Enabled {
		return nil
	}
	subject, textBody, htmlBody, err := renderRollbackAlert(serviceName, fromVer, toVer, reason, a.now(), a.dashboardURL)
	if err != nil {
		return err
	}
	return a.sendEmail(ctx, subject, textBody, htmlBody)
}

func (a *Alerter) SendTestEmail(ctx context.Context) error {
	subject, textBody, htmlBody, err := renderTestAlert(a.cfg.ToEmail, a.now(), a.dashboardURL)
	if err != nil {
		return err
	}
	return a.sendEmail(ctx, subject, textBody, htmlBody)
}

func normalizeLF(s string) string {
	s = strings.ReplaceAll(s, "\r\n", "\n")
	return strings.ReplaceAll(s, "\r", "\n")
}

func writeQuotedPrintablePart(mw *multipart.Writer, contentType, body string) error {
	headers := textproto.MIMEHeader{}
	headers.Set("Content-Type", contentType)
	headers.Set("Content-Transfer-Encoding", "quoted-printable")

	part, err := mw.CreatePart(headers)
	if err != nil {
		return err
	}
	qpw := quotedprintable.NewWriter(part)
	if _, err := qpw.Write([]byte(normalizeLF(body))); err != nil {
		_ = qpw.Close()
		return err
	}
	return qpw.Close()
}

func buildMIMEAlternativeMessage(from, to, subject string, now time.Time, textBody, htmlBody string) ([]byte, error) {
	var bodyBuf bytes.Buffer
	mw := multipart.NewWriter(&bodyBuf)

	if err := writeQuotedPrintablePart(mw, "text/plain; charset=UTF-8", textBody); err != nil {
		return nil, fmt.Errorf("encode text/plain MIME part: %w", err)
	}
	if err := writeQuotedPrintablePart(mw, "text/html; charset=UTF-8", htmlBody); err != nil {
		return nil, fmt.Errorf("encode text/html MIME part: %w", err)
	}
	if err := mw.Close(); err != nil {
		return nil, fmt.Errorf("finalize MIME multipart message: %w", err)
	}

	encodedSubject := mime.QEncoding.Encode("utf-8", sanitizeEmailHeader(subject))
	var msgBuf bytes.Buffer
	fmt.Fprintf(&msgBuf, "From: %s\r\n", from)
	fmt.Fprintf(&msgBuf, "To: %s\r\n", to)
	fmt.Fprintf(&msgBuf, "Subject: %s\r\n", encodedSubject)
	fmt.Fprintf(&msgBuf, "Date: %s\r\n", now.UTC().Format(time.RFC1123Z))
	msgBuf.WriteString("MIME-Version: 1.0\r\n")
	msgBuf.WriteString("Auto-Submitted: auto-generated\r\n")
	fmt.Fprintf(&msgBuf, "Content-Type: multipart/alternative; boundary=%q\r\n", mw.Boundary())
	msgBuf.WriteString("\r\n")
	msgBuf.Write(bodyBuf.Bytes())
	return msgBuf.Bytes(), nil
}

func (a *Alerter) sendEmail(ctx context.Context, subject, textBody, htmlBody string) error {
	if a.cfg.SMTPHost == "" {
		return errors.New("smtp_host is not configured")
	}
	if strings.ContainsAny(a.cfg.ToEmail, "\r\n\x00") || strings.ContainsAny(a.cfg.FromEmail, "\r\n\x00") || strings.ContainsAny(a.cfg.SMTPHost, "\r\n\x00") {
		return errors.New("invalid email configuration containing control characters")
	}
	toEmail := sanitizeEmailHeader(a.cfg.ToEmail)
	if toEmail == "" {
		return errors.New("to_email is not configured")
	}
	from := sanitizeEmailHeader(a.cfg.FromEmail)
	if from == "" {
		from = sanitizeEmailHeader(a.cfg.Username)
	}
	if from == "" {
		from = "security-hub@localhost"
	}
	addr := fmt.Sprintf("%s:%d", a.cfg.SMTPHost, a.cfg.SMTPPort)
	var auth smtp.Auth
	if a.cfg.Username != "" && a.cfg.Password != "" {
		auth = smtp.PlainAuth("", a.cfg.Username, a.cfg.Password, a.cfg.SMTPHost)
	}

	msg, err := buildMIMEAlternativeMessage(from, toEmail, subject, a.now(), textBody, htmlBody)
	if err != nil {
		return err
	}

	timeout := a.timeout
	if timeout <= 0 {
		timeout = 25 * time.Second
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if _, ok := ctx.Deadline(); !ok {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, timeout)
		defer cancel()
	}

	done := make(chan error, 1)
	go func() {
		if a.sendMailFunc != nil {
			done <- a.sendMailFunc(ctx, a.cfg, addr, auth, from, []string{toEmail}, msg)
		} else {
			dialer := a.dialer
			if dialer == nil {
				dialer = defaultDial
			}
			done <- sendMailWithDialer(ctx, dialer, a.cfg, addr, auth, from, []string{toEmail}, msg)
		}
	}()
	select {
	case <-ctx.Done():
		return fmt.Errorf("smtp send timed out after %v: %w", timeout, ctx.Err())
	case err := <-done:
		return err
	}
}
