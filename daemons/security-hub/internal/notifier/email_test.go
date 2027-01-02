package notifier

import (
	"bufio"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"io"
	"math/big"
	"mime"
	"mime/multipart"
	"mime/quotedprintable"
	"net"
	"net/mail"
	"net/smtp"
	"strings"
	"testing"
	"time"

	"github.com/jaewoook/security-hub/internal/config"
	"github.com/jaewoook/security-hub/internal/db"
	"github.com/jaewoook/security-hub/internal/models"
)

type parsedMIMEEmail struct {
	Headers mail.Header
	Subject string
	Text    string
	HTML    string
}

func parseMIMEAlternative(t *testing.T, raw string) parsedMIMEEmail {
	t.Helper()
	msg, err := mail.ReadMessage(strings.NewReader(raw))
	if err != nil {
		t.Fatalf("failed to parse MIME email: %v\nraw:\n%s", err, raw)
	}
	mediaType, params, err := mime.ParseMediaType(msg.Header.Get("Content-Type"))
	if err != nil {
		t.Fatalf("failed to parse Content-Type header %q: %v", msg.Header.Get("Content-Type"), err)
	}
	if mediaType != "multipart/alternative" {
		t.Fatalf("expected Content-Type multipart/alternative, got %q", mediaType)
	}
	boundary := params["boundary"]
	if boundary == "" {
		t.Fatal("missing multipart boundary")
	}

	var decodedSubject string
	dec := new(mime.WordDecoder)
	if s, err := dec.DecodeHeader(msg.Header.Get("Subject")); err == nil {
		decodedSubject = s
	} else {
		decodedSubject = msg.Header.Get("Subject")
	}

	out := parsedMIMEEmail{
		Headers: msg.Header,
		Subject: decodedSubject,
	}

	mr := multipart.NewReader(msg.Body, boundary)
	var partOrder []string
	for {
		part, err := mr.NextPart()
		if err == io.EOF {
			break
		}
		if err != nil {
			t.Fatalf("failed reading MIME part: %v", err)
		}
		pt, _, err := mime.ParseMediaType(part.Header.Get("Content-Type"))
		if err != nil {
			t.Fatalf("failed parsing part Content-Type %q: %v", part.Header.Get("Content-Type"), err)
		}
		partOrder = append(partOrder, pt)
		var r io.Reader = part
		if strings.EqualFold(part.Header.Get("Content-Transfer-Encoding"), "quoted-printable") {
			r = quotedprintable.NewReader(part)
		}
		bodyBytes, err := io.ReadAll(r)
		if err != nil {
			t.Fatalf("failed reading part %s body: %v", pt, err)
		}
		switch pt {
		case "text/plain":
			out.Text = string(bodyBytes)
		case "text/html":
			out.HTML = string(bodyBytes)
		default:
			t.Fatalf("unexpected MIME part type: %s", pt)
		}
	}

	if len(partOrder) != 2 || partOrder[0] != "text/plain" || partOrder[1] != "text/html" {
		t.Fatalf("expected MIME part order [text/plain text/html], got %v", partOrder)
	}
	if out.Text == "" || out.HTML == "" {
		t.Fatalf("expected both text/plain and text/html parts, got text=%d bytes html=%d bytes", len(out.Text), len(out.HTML))
	}
	if strings.Contains(out.HTML, "ZgotmplZ") {
		t.Fatalf("HTML template rendered unsafe ZgotmplZ sentinel:\n%s", out.HTML)
	}
	return out
}

func TestAlerter_NotifyScanFindingsDeduplicationAndRollback(t *testing.T) {
	ctx := context.Background()
	store, err := db.NewSpoolStore(t.TempDir(), nil)
	if err != nil {
		t.Fatal(err)
	}

	fixedTime := time.Date(2027, 1, 2, 19, 1, 0, 0, time.UTC)
	var sentMessages []string
	alerter := NewAlerter(config.EmailConfig{
		Enabled:   true,
		SMTPHost:  "smtp.example.com",
		SMTPPort:  587,
		Username:  "nal@example.com",
		Password:  "secret",
		FromEmail: "nal@example.com",
		ToEmail:   "admin@jaewook.dev",
	}, store)
	alerter.SetDashboardURL("https://securityhub.jaewook.dev/")
	alerter.nowFunc = func() time.Time { return fixedTime }

	alerter.sendMailFunc = func(ctx context.Context, cfg config.EmailConfig, addr string, a smtp.Auth, from string, to []string, msg []byte) error {
		sentMessages = append(sentMessages, string(msg))
		return nil
	}

	scan := &models.ScanResult{
		ScannedAt: fixedTime,
		Items: []models.ManagedItem{
			{
				TargetType:     models.TargetDocker,
				Name:           "cloudflare-tunnel",
				CurrentVersion: "2026.8.0",
				LatestVersion:  "2026.10.2",
				CriticalPath:   true,
				CritCount:      1,
				Vulnerabilities: []models.Vulnerability{
					{
						ID:           "GHSA-cf-1234",
						Severity:     models.SeverityCritical,
						Summary:      "Tunnel compromise",
						FixedVersion: "2026.10.2",
						URL:          "https://osv.dev/vulnerability/GHSA-cf-1234",
					},
				},
			},
			{
				TargetType:     models.TargetDocker,
				Name:           "auth",
				CurrentVersion: "2026.5.3",
				EoL: models.EoLInfo{
					Product:       "authentik",
					Cycle:         "2026.5",
					Status:        models.EoLExpiringSoon,
					EoLDate:       "2026-11-18",
					DaysRemaining: 19,
				},
			},
			{
				TargetType:     models.TargetBrew,
				Name:           "node@22",
				CurrentVersion: "22.23.2_2",
				LatestVersion:  "22.24.0",
				BrokenLinkage:  true,
				LinkageDetails: "Missing libraries:\n  /opt/homebrew/opt/simdjson/lib/libsimdjson.33.dylib",
			},
		},
	}

	count, err := alerter.NotifyScanFindings(ctx, scan)
	if err != nil {
		t.Fatalf("NotifyScanFindings failed: %v", err)
	}
	if count != 3 || len(sentMessages) != 1 {
		t.Fatalf("expected 3 findings in 1 email, got count=%d emails=%d", count, len(sentMessages))
	}

	first := parseMIMEAlternative(t, sentMessages[0])
	if first.Subject != "[NAL Security Alert] 3 Findings (1 Critical CVE, 1 EoL, 1 Broken Linkage)" {
		t.Fatalf("unexpected subject: %q", first.Subject)
	}
	if first.Headers.Get("Auto-Submitted") != "auto-generated" {
		t.Fatalf("expected Auto-Submitted header, got %q", first.Headers.Get("Auto-Submitted"))
	}
	for _, want := range []string{
		"2027-01-02 19:01 UTC",
		"GHSA-cf-1234",
		"Fix 2026.10.2",
		"authentik 2026.5",
		"19d left",
		"node@22",
		"Missing libsimdjson.33.dylib",
		"https://securityhub.jaewook.dev",
	} {
		if !strings.Contains(first.Text, want) {
			t.Fatalf("plain-text body missing %q:\n%s", want, first.Text)
		}
		if !strings.Contains(first.HTML, want) {
			t.Fatalf("HTML body missing %q:\n%s", want, first.HTML)
		}
	}
	if !strings.Contains(first.HTML, `background-color:#7f1d1d;`) {
		t.Fatalf("expected red header background for critical/high scan alert:\n%s", first.HTML)
	}
	if !strings.Contains(first.HTML, `href="https://securityhub.jaewook.dev"`) {
		t.Fatalf("expected trimmed dashboard CTA link in HTML:\n%s", first.HTML)
	}
	if !strings.Contains(first.HTML, `href="https://osv.dev/vulnerability/GHSA-cf-1234"`) {
		t.Fatalf("expected advisory link in HTML:\n%s", first.HTML)
	}
	// Verify priority ordering inside the Local group: CRITICAL CVE -> BROKEN LINKAGE -> EOL EXPIRING.
	cveIdx := strings.Index(first.Text, "GHSA-cf-1234")
	linkIdx := strings.Index(first.Text, "node@22")
	eolIdx := strings.Index(first.Text, "authentik 2026.5")
	if cveIdx < 0 || cveIdx >= linkIdx || linkIdx >= eolIdx {
		t.Fatalf("expected priority order CVE < Linkage < Expiring EoL, got indexes cve=%d linkage=%d eol=%d\n%s", cveIdx, linkIdx, eolIdx, first.Text)
	}

	// Second call with identical scan findings should send 0 emails (deduplicated)
	count2, err := alerter.NotifyScanFindings(ctx, scan)
	if err != nil {
		t.Fatalf("second NotifyScanFindings failed: %v", err)
	}
	if count2 != 0 || len(sentMessages) != 1 {
		t.Fatalf("expected 0 new findings and no extra email on duplicate scan, got count=%d emails=%d", count2, len(sentMessages))
	}

	// Node-scoped findings on distinct Raspberry Pi nodes should NOT deduplicate against each other
	piScan := &models.ScanResult{
		ScannedAt: fixedTime,
		Items: []models.ManagedItem{
			{Node: "RPi-01", TargetType: models.TargetApt, Name: "nginx", CurrentVersion: "1.22.1-9", BrokenLinkage: true, LinkageDetails: "unmet dependency"},
			{Node: "RPi-02", TargetType: models.TargetApt, Name: "nginx", CurrentVersion: "1.22.1-9", BrokenLinkage: true, LinkageDetails: "unmet dependency"},
		},
	}
	piCount, err := alerter.NotifyScanFindings(ctx, piScan)
	if err != nil || piCount != 2 || len(sentMessages) != 2 {
		t.Fatalf("expected 2 node-scoped APT findings across RPi-01 and RPi-02, got count=%d err=%v emails=%d", piCount, err, len(sentMessages))
	}
	second := parseMIMEAlternative(t, sentMessages[1])
	if second.Subject != "[NAL Security Alert] 2 Broken Dependencies across RPi-01, RPi-02" {
		t.Fatalf("unexpected APT multi-node subject: %q", second.Subject)
	}
	for _, want := range []string{"[RPi-01]", "[RPi-02]", "BROKEN DEPENDENCY", "nginx", "unmet dependency"} {
		if !strings.Contains(second.Text, want) {
			t.Fatalf("expected %q in APT plain-text email body:\n%s", want, second.Text)
		}
	}

	// Rollback alert
	if err := alerter.NotifyDeadManRollback(ctx, "cloudflare-tunnel", "2026.8.0", "2026.10.2", "external probe failed"); err != nil {
		t.Fatalf("NotifyDeadManRollback failed: %v", err)
	}
	if len(sentMessages) != 3 {
		t.Fatalf("expected rollback email to be sent, got %d messages", len(sentMessages))
	}
	rb := parseMIMEAlternative(t, sentMessages[2])
	if !strings.Contains(rb.Subject, "[NAL ROLLBACK ALERT]") || !strings.Contains(rb.Subject, "cloudflare-tunnel") {
		t.Fatalf("unexpected rollback subject: %q", rb.Subject)
	}
	if !strings.Contains(rb.HTML, `background-color:#9a3412;`) {
		t.Fatalf("expected deep orange header background for rollback alert:\n%s", rb.HTML)
	}
	for _, want := range []string{"cloudflare-tunnel", "2026.8.0", "2026.10.2", "external probe failed", "https://securityhub.jaewook.dev"} {
		if !strings.Contains(rb.Text, want) || !strings.Contains(rb.HTML, want) {
			t.Fatalf("rollback email missing %q:\ntext:\n%s\nhtml:\n%s", want, rb.Text, rb.HTML)
		}
	}
}

func TestAlerter_BrokenLinkageGroupingEmptyDetailsAndEdgeFormatting(t *testing.T) {
	ctx := context.Background()
	var sent []string
	alerter := NewAlerter(config.EmailConfig{
		Enabled:   true,
		SMTPHost:  "smtp.example.com",
		SMTPPort:  587,
		FromEmail: "nal@example.com",
		ToEmail:   "admin@jaewook.dev",
	}, nil)
	alerter.SetDashboardURL("https://securityhub.jaewook.dev")
	alerter.sendMailFunc = func(ctx context.Context, cfg config.EmailConfig, addr string, a smtp.Auth, from string, to []string, msg []byte) error {
		sent = append(sent, string(msg))
		return nil
	}

	// 1. Six Homebrew broken linkage items on Axis with empty LinkageDetails (the original bug sample)
	brewOnlyScan := &models.ScanResult{
		ScannedAt: time.Date(2027, 1, 2, 19, 1, 0, 0, time.UTC),
		Items: []models.ManagedItem{
			{Node: "Axis", TargetType: models.TargetBrew, Name: "llvm", CurrentVersion: "23.1.8", BrokenLinkage: true},
			{Node: "Axis", TargetType: models.TargetBrew, Name: "ncurses", CurrentVersion: "6.6", BrokenLinkage: true},
			{Node: "Axis", TargetType: models.TargetBrew, Name: "node", CurrentVersion: "26.15.1_3", BrokenLinkage: true},
			{Node: "Axis", TargetType: models.TargetBrew, Name: "npth", CurrentVersion: "1.8", BrokenLinkage: true},
			{Node: "Axis", TargetType: models.TargetBrew, Name: "opencode", CurrentVersion: "2.5.1", BrokenLinkage: true},
			{Node: "Axis", TargetType: models.TargetBrew, Name: "openssl@4", CurrentVersion: "4.1.1", BrokenLinkage: true},
		},
	}
	n, err := alerter.NotifyScanFindings(ctx, brewOnlyScan)
	if err != nil || n != 6 {
		t.Fatalf("expected 6 findings sent, got n=%d err=%v", n, err)
	}
	parsed := parseMIMEAlternative(t, sent[0])
	if parsed.Subject != "[NAL Security Alert] 6 Broken Linkage Issues on Axis" {
		t.Fatalf("unexpected subject: %q", parsed.Subject)
	}
	if strings.Contains(parsed.Text, "(23.1.8):") || strings.Contains(parsed.Text, "llvm (23.1.8) [brew] —") {
		t.Fatalf("expected no dangling punctuation when LinkageDetails is empty:\n%s", parsed.Text)
	}
	normalizedText := strings.ReplaceAll(parsed.Text, "\r\n", "\n")
	if !strings.Contains(normalizedText, "- [BROKEN LINKAGE] llvm (23.1.8) [brew]\n") {
		t.Fatalf("expected concise linkage line without empty trailing metadata:\n%s", parsed.Text)
	}
	if !strings.Contains(parsed.HTML, `background-color:#854d0e;`) {
		t.Fatalf("expected yellow header background for linkage-only scan alert:\n%s", parsed.HTML)
	}
	if !strings.Contains(parsed.HTML, "openssl@4") || !strings.Contains(parsed.HTML, "4.1.1") {
		t.Fatalf("expected compact linkage entries in HTML")
	}

	// 2. Host priority ordering across 3 nodes + deprecated Brew EoL + expired EoL + empty CVE summary + multi-section linkage compaction + single-line truncation + XSS escaping
	multiSectionLinkage := strings.Join([]string{
		"Warning: Homebrew formula metadata is stale",
		"Missing libraries:",
		"  /opt/homebrew/opt/a/lib/liba.1.dylib",
		"  /opt/homebrew/opt/b/lib/libb.2.dylib",
		"Broken libraries:",
		"  /opt/homebrew/opt/c/lib/libc.3.dylib",
	}, "\n")
	longAptDep := "Pre-Depends: libvery-long-dependency-package-name-example (>= 9.9.9-1~deb12u9) but 1.0-1 is currently installed on host"
	mixedScan := &models.ScanResult{
		ScannedAt: time.Date(2027, 1, 2, 20, 0, 0, 0, time.UTC),
		Items: []models.ManagedItem{
			{
				Node:           "Zeta",
				TargetType:     models.TargetDocker,
				Name:           "app-expiring",
				CurrentVersion: "1.0",
				EoL: models.EoLInfo{
					Product:       "python",
					Cycle:         "3.9",
					Status:        models.EoLExpiringSoon,
					EoLDate:       "2027-01-20",
					DaysRemaining: 18,
				},
			},
			{
				Node:           "Beta",
				TargetType:     models.TargetBrew,
				Name:           "legacy-tool",
				CurrentVersion: "0.9.1",
				EoL: models.EoLInfo{
					Product: "legacy-tool",
					Status:  models.EoLExpired,
					Message: "Formula deprecated/disabled in Homebrew",
				},
			},
			{
				Node:           "Beta",
				TargetType:     models.TargetDocker,
				Name:           "old-db",
				CurrentVersion: "12.1",
				EoL: models.EoLInfo{
					Product:       "postgresql",
					Cycle:         "12",
					Status:        models.EoLExpired,
					EoLDate:       "2024-11-14",
					DaysRemaining: -45,
				},
			},
			{
				Node:            "Alpha<script>alert(1)</script>",
				TargetType:      models.TargetDocker,
				Name:            "gateway",
				CurrentVersion:  "latest",
				ResolvedVersion: "1.2.3",
				LatestVersion:   "1.2.3", // matches ResolvedVersion; must not show redundant "Latest 1.2.3"
				Vulnerabilities: []models.Vulnerability{
					{
						ID:       "CVE-2027-9999",
						Severity: models.SeverityCritical,
						Summary:  "", // empty summary must not leave dangling dash
						URL:      "javascript:alert(1)",
					},
				},
			},
			{
				Node:           "Beta",
				TargetType:     models.TargetBrew,
				Name:           "huge-pkg",
				CurrentVersion: "4.0.0",
				BrokenLinkage:  true,
				LinkageDetails: multiSectionLinkage,
			},
			{
				Node:           "Beta",
				TargetType:     models.TargetApt,
				Name:           "long-apt",
				CurrentVersion: "1.0",
				BrokenLinkage:  true,
				LinkageDetails: longAptDep,
			},
		},
	}
	n2, err := alerter.NotifyScanFindings(ctx, mixedScan)
	if err != nil || n2 != 6 {
		t.Fatalf("expected 6 findings sent, got n=%d err=%v", n2, err)
	}
	parsed2 := parseMIMEAlternative(t, sent[1])
	if parsed2.Subject != "[NAL Security Alert] 6 Findings (1 Critical CVE, 3 EoL, 2 Broken Linkage) across 3 Nodes" {
		t.Fatalf("unexpected 3-node subject: %q", parsed2.Subject)
	}
	// Host ordering: Alpha (CRITICAL CVE) before Beta (EOL EXPIRED + BROKEN LINKAGE) before Zeta (EOL EXPIRING).
	alphaIdx := strings.Index(parsed2.Text, "[Alpha<script>alert(1)</script>]")
	betaIdx := strings.Index(parsed2.Text, "[Beta]")
	zetaIdx := strings.Index(parsed2.Text, "[Zeta]")
	if alphaIdx < 0 || betaIdx <= alphaIdx || zetaIdx <= betaIdx {
		t.Fatalf("expected host ordering Alpha < Beta < Zeta, got alpha=%d beta=%d zeta=%d\n%s", alphaIdx, betaIdx, zetaIdx, parsed2.Text)
	}
	// XSS escaping & unsafe URL filtering in HTML
	if strings.Contains(parsed2.HTML, "<script>alert(1)</script>") {
		t.Fatalf("unescaped script tag found in HTML:\n%s", parsed2.HTML)
	}
	if !strings.Contains(parsed2.HTML, "&lt;script&gt;alert(1)&lt;/script&gt;") {
		t.Fatalf("expected escaped script tag in HTML:\n%s", parsed2.HTML)
	}
	if strings.Contains(parsed2.HTML, "javascript:alert(1)") || strings.Contains(parsed2.Text, "javascript:alert(1)") {
		t.Fatalf("unsafe javascript: URL must be filtered out")
	}
	// Deprecated brew EoL without EoLDate or Cycle renders cleanly without blank date/cycle artifacts
	if strings.Contains(parsed2.Text, "EoL date  (") || strings.Contains(parsed2.Text, "(legacy-tool )") {
		t.Fatalf("deprecated brew EoL rendered malformed blank fields:\n%s", parsed2.Text)
	}
	if !strings.Contains(parsed2.Text, "Formula deprecated/disabled in Homebrew") {
		t.Fatalf("expected deprecation message in text body:\n%s", parsed2.Text)
	}
	// Expired negative days renders concise "45d ago"
	if !strings.Contains(parsed2.Text, "45d ago") || !strings.Contains(parsed2.HTML, "45d ago") {
		t.Fatalf("expected concise expired days:\n%s", parsed2.Text)
	}
	// Empty CVE summary and floating tag matching ResolvedVersion do not emit redundant Latest or dangling separator
	if strings.Contains(parsed2.Text, "CVE-2027-9999 ·") || strings.Contains(parsed2.Text, "CVE-2027-9999 —") || strings.Contains(parsed2.Text, "Latest 1.2.3") {
		t.Fatalf("unexpected separator or redundant Latest on floating tag:\n%s", parsed2.Text)
	}
	// Multi-section linkage skips Warning: and subsequent section headers, keeping basenames and accurate (+1 more)
	if !strings.Contains(parsed2.Text, "Missing liba.1.dylib, libb.2.dylib (+1 more)") || strings.Contains(parsed2.Text, "Broken libraries:") {
		t.Fatalf("expected clean multi-section linkage compaction:\n%s", parsed2.Text)
	}
	// Single-line linkage detail longer than 80 runes is truncated with "..."
	if !strings.Contains(parsed2.Text, "Pre-Depends: libvery-long-dependency") || !strings.Contains(parsed2.Text, "...") {
		t.Fatalf("expected long single-line linkage detail to be truncated:\n%s", parsed2.Text)
	}
}

func TestAlerter_SubjectsMixedNodesWithinScanDedupAndEncoding(t *testing.T) {
	ctx := context.Background()
	var sent []string
	alerter := NewAlerter(config.EmailConfig{
		Enabled:   true,
		SMTPHost:  "smtp.example.com",
		SMTPPort:  587,
		FromEmail: "nal@example.com",
		ToEmail:   "admin@jaewook.dev",
	}, nil)
	alerter.sendMailFunc = func(ctx context.Context, cfg config.EmailConfig, addr string, a smtp.Auth, from string, to []string, msg []byte) error {
		sent = append(sent, string(msg))
		return nil
	}

	// 1. Within-scan duplicate suppression + mixed named ("Axis") + unnamed ("") node reporting + empty DashboardURL + long Trivy FixedVersion truncation
	longFix := "1.2.3-r1, 1.2.4-r2, 1.3.0-r3, 1.4.0-r4, 1.5.0-r5, 1.6.0-r6, 1.7.0-r7, 1.8.0-r8, 1.9.0-r9"
	mixedNodeScan := &models.ScanResult{
		ScannedAt: time.Date(2027, 1, 2, 21, 0, 0, 0, time.UTC),
		Items: []models.ManagedItem{
			{
				Node:           "Axis",
				TargetType:     models.TargetDocker,
				Name:           "svc",
				CurrentVersion: "1.0",
				Vulnerabilities: []models.Vulnerability{
					{ID: "CVE-2027-0001", Severity: models.SeverityCritical, FixedVersion: longFix},
					{ID: "CVE-2027-0001", Severity: models.SeverityCritical, FixedVersion: longFix}, // duplicate in same scan
				},
			},
			{
				Node:           "",
				TargetType:     models.TargetDocker,
				Name:           "local-svc",
				CurrentVersion: "2.0",
				Vulnerabilities: []models.Vulnerability{
					{ID: "CVE-2027-0002", Severity: models.SeverityHigh},
				},
			},
		},
	}
	cnt, err := alerter.NotifyScanFindings(ctx, mixedNodeScan)
	if err != nil || cnt != 2 {
		t.Fatalf("expected 2 deduplicated findings, got cnt=%d err=%v", cnt, err)
	}
	m1 := parseMIMEAlternative(t, sent[0])
	if m1.Subject != "[NAL Security Alert] 2 CVEs (1 Critical, 1 High) across Axis, Local" {
		t.Fatalf("expected mixed named+unnamed subject including Local, got %q", m1.Subject)
	}
	if strings.Contains(m1.HTML, "Open Security Hub") || strings.Contains(m1.Text, "Dashboard:") {
		t.Fatalf("expected no dashboard link when DashboardURL is empty")
	}
	if !strings.Contains(m1.Text, "Fix 1.2.3-r1") || !strings.Contains(m1.Text, "...") {
		t.Fatalf("expected long FixedVersion to be truncated:\n%s", m1.Text)
	}

	// 2. Non-ASCII node name RFC 2047 Q-encoding round-trip + EoL expires today + named host "local" stays distinct from unnamed ""
	nonASCIIScan := &models.ScanResult{
		ScannedAt: time.Date(2027, 1, 2, 21, 5, 0, 0, time.UTC),
		Items: []models.ManagedItem{
			{
				Node:           "Axis-서울",
				TargetType:     models.TargetDocker,
				Name:           "auth",
				CurrentVersion: "2026.5",
				EoL: models.EoLInfo{
					Product:       "authentik",
					Cycle:         "2026.5",
					Status:        models.EoLExpiringSoon,
					EoLDate:       "2027-01-02",
					DaysRemaining: 0,
				},
			},
		},
	}
	if _, err := alerter.NotifyScanFindings(ctx, nonASCIIScan); err != nil {
		t.Fatalf("non-ASCII scan notify failed: %v", err)
	}
	if !strings.Contains(sent[1], "=?utf-8?q?") {
		t.Fatalf("expected RFC 2047 Q-encoded Subject header for non-ASCII node name:\n%s", sent[1])
	}
	m2 := parseMIMEAlternative(t, sent[1])
	if m2.Subject != "[NAL Security Alert] 1 Expiring EoL Warning on Axis-서울" {
		t.Fatalf("unexpected decoded non-ASCII subject: %q", m2.Subject)
	}
	if !strings.Contains(m2.Text, "EoL 2027-01-02 (today)") {
		t.Fatalf("expected today EoL phrasing:\n%s", m2.Text)
	}

	// 3. Unnamed item ("") and real host named "local" do not collide in grouping
	localCollisionScan := &models.ScanResult{
		ScannedAt: time.Date(2027, 1, 2, 21, 10, 0, 0, time.UTC),
		Items: []models.ManagedItem{
			{Node: "local", TargetType: models.TargetDocker, Name: "app-a", CurrentVersion: "1.0", Vulnerabilities: []models.Vulnerability{{ID: "CVE-1", Severity: models.SeverityHigh}}},
			{Node: "", TargetType: models.TargetDocker, Name: "app-b", CurrentVersion: "1.0", Vulnerabilities: []models.Vulnerability{{ID: "CVE-2", Severity: models.SeverityHigh}}},
		},
	}
	if _, err := alerter.NotifyScanFindings(ctx, localCollisionScan); err != nil {
		t.Fatalf("local collision scan notify failed: %v", err)
	}
	m3 := parseMIMEAlternative(t, sent[2])
	if m3.Subject != "[NAL Security Alert] 2 High CVEs across local, Local" {
		t.Fatalf("expected distinct groups for host 'local' and unnamed Local, got %q", m3.Subject)
	}

	// 4. Rollback email without DashboardURL omits button cleanly
	if err := alerter.NotifyDeadManRollback(ctx, "auth", "1.0", "2.0", "health check failed"); err != nil {
		t.Fatalf("rollback notify failed: %v", err)
	}
	m4 := parseMIMEAlternative(t, sent[3])
	if strings.Contains(m4.HTML, "Open Security Hub") || strings.Contains(m4.Text, "Dashboard:") {
		t.Fatalf("expected rollback email without DashboardURL to omit link")
	}
}

func TestAlerter_DashboardURLValidationAndTestEmail(t *testing.T) {
	var sent []string
	alerter := NewAlerter(config.EmailConfig{
		Enabled:   true,
		SMTPHost:  "smtp.example.com",
		SMTPPort:  587,
		FromEmail: "nal@example.com",
		ToEmail:   "admin@jaewook.dev",
	}, nil)
	alerter.sendMailFunc = func(ctx context.Context, cfg config.EmailConfig, addr string, a smtp.Auth, from string, to []string, msg []byte) error {
		sent = append(sent, string(msg))
		return nil
	}

	// Unsafe dashboard URLs (non-HTTP scheme or embedded userinfo) are rejected
	for _, unsafeURL := range []string{"javascript:alert(1)", "https://user:pass@securityhub.jaewook.dev"} {
		sent = nil
		alerter.SetDashboardURL(unsafeURL)
		if err := alerter.SendTestEmail(context.Background()); err != nil {
			t.Fatalf("SendTestEmail failed for %q: %v", unsafeURL, err)
		}
		m1 := parseMIMEAlternative(t, sent[0])
		if m1.Subject != "[NAL Security Hub] Test Notification" {
			t.Fatalf("unexpected test email subject: %q", m1.Subject)
		}
		if strings.Contains(m1.HTML, "javascript:") || strings.Contains(m1.HTML, "user:pass") || strings.Contains(m1.HTML, "Open Security Hub") {
			t.Fatalf("unsafe dashboard URL %q should be omitted from test email:\n%s", unsafeURL, m1.HTML)
		}
	}

	// Valid HTTPS dashboard URL is included as clickable button and plain-text line
	sent = nil
	alerter.SetDashboardURL("https://securityhub.jaewook.dev///")
	if err := alerter.SendTestEmail(context.Background()); err != nil {
		t.Fatalf("SendTestEmail failed: %v", err)
	}
	m2 := parseMIMEAlternative(t, sent[0])
	if !strings.Contains(m2.Text, "Dashboard: https://securityhub.jaewook.dev") {
		t.Fatalf("expected dashboard URL in test email text:\n%s", m2.Text)
	}
	if !strings.Contains(m2.HTML, `background-color:#0c4a6e;`) {
		t.Fatalf("expected blue header background for test notification:\n%s", m2.HTML)
	}
	if !strings.Contains(m2.HTML, `href="https://securityhub.jaewook.dev"`) || !strings.Contains(m2.HTML, "Open Security Hub") {
		t.Fatalf("expected clickable dashboard button in test email HTML:\n%s", m2.HTML)
	}
}

func testCert(t *testing.T) tls.Certificate {
	priv, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	template := x509.Certificate{
		SerialNumber: big.NewInt(1),
		Subject: pkix.Name{
			CommonName: "127.0.0.1",
		},
		NotBefore:             time.Now().Add(-1 * time.Hour),
		NotAfter:              time.Now().Add(1 * time.Hour),
		KeyUsage:              x509.KeyUsageDigitalSignature,
		ExtKeyUsage:           []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		BasicConstraintsValid: true,
		IPAddresses:           []net.IP{net.ParseIP("127.0.0.1")},
		DNSNames:              []string{"localhost"},
	}
	der, err := x509.CreateCertificate(rand.Reader, &template, &template, &priv.PublicKey, priv)
	if err != nil {
		t.Fatal(err)
	}
	return tls.Certificate{
		Certificate: [][]byte{der},
		PrivateKey:  priv,
	}
}

func readRawLine(conn net.Conn) (string, error) {
	var buf []byte
	b := make([]byte, 1)
	for {
		n, err := conn.Read(b)
		if err != nil {
			return string(buf), err
		}
		if n > 0 {
			buf = append(buf, b[0])
			if b[0] == '\n' {
				return string(buf), nil
			}
		}
	}
}

func handleMockSMTPSession(conn net.Conn, sendGreeting bool) {
	defer conn.Close()
	reader := bufio.NewReader(conn)
	writer := bufio.NewWriter(conn)

	writeLine := func(s string) {
		_, _ = writer.WriteString(s + "\r\n")
		_ = writer.Flush()
	}

	if sendGreeting {
		writeLine("220 127.0.0.1 ESMTP MockServer")
	}
	for {
		line, err := reader.ReadString('\n')
		if err != nil {
			return
		}
		cmd := strings.TrimSpace(line)
		upper := strings.ToUpper(cmd)
		switch {
		case strings.HasPrefix(upper, "EHLO") || strings.HasPrefix(upper, "HELO"):
			writeLine("250-127.0.0.1 Hello\r\n250-AUTH PLAIN LOGIN\r\n250 HELP")
		case strings.HasPrefix(upper, "AUTH PLAIN"):
			writeLine("235 2.7.0 Authentication successful")
		case strings.HasPrefix(upper, "MAIL FROM:"):
			writeLine("250 2.1.0 Ok")
		case strings.HasPrefix(upper, "RCPT TO:"):
			writeLine("250 2.1.5 Ok")
		case upper == "DATA":
			writeLine("354 End data with <CR><LF>.<CR><LF>")
			for {
				dataLine, dErr := reader.ReadString('\n')
				if dErr != nil || strings.TrimSpace(dataLine) == "." {
					break
				}
			}
			writeLine("250 2.0.0 Ok: queued")
		case upper == "QUIT":
			writeLine("221 2.0.0 Bye")
			return
		default:
			writeLine("502 5.5.1 Command not implemented")
		}
	}
}

func TestAlerter_DefaultSendMail_SMTPS_Port465(t *testing.T) {
	cert := testCert(t)
	tlsConf := &tls.Config{
		Certificates: []tls.Certificate{cert},
	}

	cfg := config.EmailConfig{
		Enabled:   true,
		SMTPHost:  "127.0.0.1",
		SMTPPort:  465,
		UseTLS:    true,
		Username:  "resend",
		Password:  "api-key",
		FromEmail: "sender@example.com",
		ToEmail:   "dest@example.com",
	}

	alerter := NewAlerter(cfg, nil)
	alerter.dialer = func(ctx context.Context, addr string, isImplicit bool, clientTLS *tls.Config) (net.Conn, error) {
		clientPipe, serverPipe := net.Pipe()
		serverTLS := tls.Server(serverPipe, tlsConf)
		go handleMockSMTPSession(serverTLS, true)
		clientConn := tls.Client(clientPipe, clientTLS)
		return clientConn, nil
	}

	err := alerter.SendTestEmail(context.Background())
	if err != nil {
		t.Fatalf("SendTestEmail over implicit TLS failed: %v", err)
	}
}

func TestAlerter_DefaultSendMail_STARTTLS_Port587(t *testing.T) {
	cert := testCert(t)

	cfg := config.EmailConfig{
		Enabled:   true,
		SMTPHost:  "127.0.0.1",
		SMTPPort:  587,
		UseTLS:    true,
		Username:  "user",
		Password:  "pass",
		FromEmail: "sender@example.com",
		ToEmail:   "dest@example.com",
	}

	alerter := NewAlerter(cfg, nil)
	alerter.dialer = func(ctx context.Context, addr string, isImplicit bool, clientTLS *tls.Config) (net.Conn, error) {
		clientPipe, serverPipe := net.Pipe()
		go func() {
			defer serverPipe.Close()
			_, _ = serverPipe.Write([]byte("220 127.0.0.1 ESMTP MockServer\r\n"))
			line, _ := readRawLine(serverPipe)
			if strings.HasPrefix(strings.ToUpper(line), "EHLO") {
				_, _ = serverPipe.Write([]byte("250-127.0.0.1\r\n250-STARTTLS\r\n250 HELP\r\n"))
			}
			stLine, _ := readRawLine(serverPipe)
			if strings.HasPrefix(strings.ToUpper(stLine), "STARTTLS") {
				_, _ = serverPipe.Write([]byte("220 2.0.0 Ready for TLS\r\n"))
			}
			tlsConn := tls.Server(serverPipe, &tls.Config{Certificates: []tls.Certificate{cert}})
			handleMockSMTPSession(tlsConn, false)
		}()
		return clientPipe, nil
	}

	err := alerter.SendTestEmail(context.Background())
	if err != nil {
		t.Fatalf("SendTestEmail over STARTTLS failed: %v", err)
	}
}

func TestAlerter_DefaultSendMail_Timeout(t *testing.T) {
	cfg := config.EmailConfig{
		Enabled:   true,
		SMTPHost:  "127.0.0.1",
		SMTPPort:  465,
		FromEmail: "a@b.com",
		ToEmail:   "c@d.com",
	}
	alerter := NewAlerter(cfg, nil)
	alerter.timeout = 50 * time.Millisecond
	alerter.dialer = func(ctx context.Context, addr string, isImplicit bool, clientTLS *tls.Config) (net.Conn, error) {
		<-ctx.Done()
		return nil, ctx.Err()
	}

	err := alerter.SendTestEmail(context.Background())
	if err == nil || !strings.Contains(err.Error(), "timed out") {
		t.Fatalf("expected timeout error, got %v", err)
	}
}

func TestAlerter_STARTTLS_Required_FailsFastIfMissing(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = ln.Close() }()

	go func() {
		conn, err := ln.Accept()
		if err != nil {
			return
		}
		defer conn.Close()
		r := bufio.NewReader(conn)
		w := bufio.NewWriter(conn)
		_, _ = w.WriteString("220 mock.smtp Service Ready\r\n")
		_ = w.Flush()
		for {
			line, err := r.ReadString('\n')
			if err != nil {
				return
			}
			upper := strings.ToUpper(strings.TrimSpace(line))
			if strings.HasPrefix(upper, "EHLO") || strings.HasPrefix(upper, "HELO") {
				_, _ = w.WriteString("250-mock.smtp Hello\r\n250 AUTH PLAIN\r\n")
				_ = w.Flush()
			} else if strings.HasPrefix(upper, "QUIT") {
				_, _ = w.WriteString("221 Bye\r\n")
				_ = w.Flush()
				return
			}
		}
	}()

	cfg := config.EmailConfig{
		Enabled:   true,
		SMTPHost:  "127.0.0.1",
		SMTPPort:  587,
		UseTLS:    true,
		Username:  "user",
		Password:  "pass",
		FromEmail: "from@example.com",
		ToEmail:   "to@example.com",
	}
	alerter := NewAlerter(cfg, nil)
	alerter.timeout = 2 * time.Second
	alerter.dialer = func(ctx context.Context, addr string, isImplicit bool, clientTLS *tls.Config) (net.Conn, error) {
		return net.Dial("tcp", ln.Addr().String())
	}
	err = alerter.SendTestEmail(context.Background())
	if err == nil {
		t.Fatal("expected failure when STARTTLS is required but not advertised")
	}
	if !strings.Contains(err.Error(), "STARTTLS") {
		t.Fatalf("expected error mentioning STARTTLS, got: %v", err)
	}
}

func TestAlerter_HeaderInjectionDisabledDedupAndLoginAuthTLS(t *testing.T) {
	ctx := context.Background()
	store, _ := db.NewSpoolStore(t.TempDir(), nil)

	// 1. Disabled alerter must NOT mark findings as already alerted
	disabled := NewAlerter(config.EmailConfig{Enabled: false}, store)
	scan := &models.ScanResult{
		Items: []models.ManagedItem{
			{
				Node:           "Axis",
				TargetType:     models.TargetDocker,
				Name:           "auth",
				CurrentVersion: "1.0",
				CritCount:      1,
				Vulnerabilities: []models.Vulnerability{
					{ID: "CVE-2026-0001", Severity: models.SeverityCritical},
				},
			},
		},
	}
	cnt, err := disabled.NotifyScanFindings(ctx, scan)
	if err != nil || cnt != 0 {
		t.Fatalf("expected 0 count and nil err when disabled, got cnt=%d err=%v", cnt, err)
	}
	sent, _ := store.HasAlertBeenSent(ctx, "Axis:cve:docker:auth:CVE-2026-0001")
	if sent {
		t.Fatal("disabled alerter must NOT record alert as sent")
	}

	// 2. Reject CRLF in email addresses and strip CRLF from Subject fields
	badCfgAlerter := NewAlerter(config.EmailConfig{
		Enabled:   true,
		SMTPHost:  "smtp.example.com",
		SMTPPort:  587,
		FromEmail: "from@example.com\r\nBcc: evil@attacker.com",
		ToEmail:   "to@example.com",
	}, store)
	if err := badCfgAlerter.SendTestEmail(ctx); err == nil {
		t.Fatal("expected error when FromEmail contains CRLF")
	}

	var capturedMsg string
	enabled := NewAlerter(config.EmailConfig{
		Enabled:   true,
		SMTPHost:  "smtp.example.com",
		SMTPPort:  587,
		FromEmail: "from@example.com",
		ToEmail:   "to@example.com",
	}, store)
	enabled.sendMailFunc = func(ctx context.Context, cfg config.EmailConfig, addr string, a smtp.Auth, from string, to []string, msg []byte) error {
		capturedMsg = string(msg)
		return nil
	}
	if err := enabled.NotifyDeadManRollback(ctx, "svc\r\nBcc: x@y.com", "1.0\nEvil: 1", "2.0", "reason"); err != nil {
		t.Fatal(err)
	}
	headers := strings.SplitN(capturedMsg, "\r\n\r\n", 2)[0]
	if strings.Contains(headers, "\nBcc:") || strings.Contains(headers, "\nEvil:") || strings.Contains(headers, "\rBcc:") {
		t.Fatalf("CRLF header injection created extra header line:\n%s", headers)
	}

	// 3. loginAuth rejects non-TLS connections
	la := &loginAuth{username: "u", password: "p", host: "smtp.example.com"}
	if _, _, err := la.Start(&smtp.ServerInfo{Name: "smtp.example.com", TLS: false}); err == nil {
		t.Fatal("expected loginAuth.Start to reject unencrypted TLS=false server")
	}
}
