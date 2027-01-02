package notifier

import (
	"bytes"
	"embed"
	"fmt"
	htmltemplate "html/template"
	"net/url"
	"path"
	"sort"
	"strings"
	texttemplate "text/template"
	"time"
	"unicode/utf8"

	"github.com/jaewoook/security-hub/internal/models"
)

//go:embed templates/*.tmpl
var alertTemplateFS embed.FS

var (
	scanAlertTextTmpl     = texttemplate.Must(texttemplate.ParseFS(alertTemplateFS, "templates/scan_alert.txt.tmpl"))
	scanAlertHTMLTmpl     = htmltemplate.Must(htmltemplate.ParseFS(alertTemplateFS, "templates/scan_alert.html.tmpl"))
	rollbackAlertTextTmpl = texttemplate.Must(texttemplate.ParseFS(alertTemplateFS, "templates/rollback_alert.txt.tmpl"))
	rollbackAlertHTMLTmpl = htmltemplate.Must(htmltemplate.ParseFS(alertTemplateFS, "templates/rollback_alert.html.tmpl"))
	testAlertTextTmpl     = texttemplate.Must(texttemplate.ParseFS(alertTemplateFS, "templates/test_alert.txt.tmpl"))
	testAlertHTMLTmpl     = htmltemplate.Must(htmltemplate.ParseFS(alertTemplateFS, "templates/test_alert.html.tmpl"))
)

const (
	priorityCriticalCVE = 1
	priorityHighCVE     = 2
	priorityEoLExpired  = 3
	priorityLinkage     = 4
	priorityEoLExpiring = 5

	maxMetaRunes = 80
)

type findingKind string

const (
	findingKindCVE     findingKind = "cve"
	findingKindEoL     findingKind = "eol"
	findingKindLinkage findingKind = "linkage"
)

type alertFinding struct {
	Fingerprint string
	AlertType   string
	Kind        findingKind
	Node        string
	TargetType  models.TargetType
	Priority    int
	Severity    models.Severity
	EoLStatus   models.EoLStatus

	SeverityTone string // "crit", "warn", "rose"
	BadgeText    string
	Component    string
	Version      string
	Target       string
	RefLabel     string
	RefURL       string
	Meta         string
}

type hostFindingGroup struct {
	Node        string
	MinPriority int
	Findings    []alertFinding
}

type scanAlertData struct {
	Preheader       string
	ScannedAtLabel  string
	ScopeMeta       string
	CritCVECount    int
	HighCVECount    int
	EoLCount        int
	EoLExpiredCount int
	LinkageCount    int
	DashboardURL    string
	HostGroups      []hostFindingGroup
}

type rollbackAlertData struct {
	Preheader       string
	ServiceName     string
	RevertedTo      string
	AttemptedTarget string
	Reason          string
	TimestampLabel  string
	DashboardURL    string
}

type testAlertData struct {
	ToEmail      string
	SentAtLabel  string
	DashboardURL string
}

func sanitizeHTTPURL(raw string) string {
	s := strings.TrimSpace(raw)
	if s == "" || strings.ContainsAny(s, "\r\n\x00") {
		return ""
	}
	u, err := url.Parse(s)
	if err != nil {
		return ""
	}
	scheme := strings.ToLower(u.Scheme)
	if (scheme != "http" && scheme != "https") || u.Hostname() == "" || u.User != nil {
		return ""
	}
	return u.String()
}

func sanitizeDashboardURL(raw string) string {
	valid := sanitizeHTTPURL(raw)
	if valid == "" {
		return ""
	}
	return strings.TrimRight(valid, "/")
}

func truncateSingleLine(raw string, maxRunes int) string {
	s := strings.Join(strings.Fields(strings.TrimSpace(raw)), " ")
	if s == "" || maxRunes <= 0 || utf8.RuneCountInString(s) <= maxRunes {
		return s
	}
	runes := []rune(s)
	if maxRunes <= 3 {
		return string(runes[:maxRunes])
	}
	return strings.TrimRight(string(runes[:maxRunes-3]), " ,;:-") + "..."
}

func pluralize(n int, singular, plural string) string {
	if n == 1 {
		return fmt.Sprintf("1 %s", singular)
	}
	return fmt.Sprintf("%d %s", n, plural)
}

func singularOrPlural(n int, singular, plural string) string {
	if n == 1 {
		return singular
	}
	return plural
}

func formatAlertTimestamp(ts time.Time) string {
	return ts.UTC().Format("2006-01-02 15:04 UTC")
}

func formatItemVersion(item models.ManagedItem) string {
	cur := strings.TrimSpace(item.CurrentVersion)
	res := strings.TrimSpace(item.ResolvedVersion)
	if cur == "" {
		return res
	}
	if res != "" && res != cur {
		return fmt.Sprintf("%s / %s", cur, res)
	}
	return cur
}

func latestVersionIfNewer(item models.ManagedItem) string {
	latest := strings.TrimSpace(item.LatestVersion)
	cur := strings.TrimSpace(item.CurrentVersion)
	res := strings.TrimSpace(item.ResolvedVersion)
	if latest == "" || latest == cur || (res != "" && latest == res) {
		return ""
	}
	return latest
}

func newCVEFinding(fp string, item models.ManagedItem, v models.Vulnerability) alertFinding {
	priority := priorityHighCVE
	tone := "warn"
	badge := "HIGH CVE"
	if v.Severity == models.SeverityCritical {
		priority = priorityCriticalCVE
		tone = "crit"
		badge = "CRITICAL CVE"
	}

	fixedVer := strings.TrimSpace(v.FixedVersion)
	meta := ""
	if fixedVer != "" {
		meta = truncateSingleLine("Fix "+fixedVer, maxMetaRunes)
	} else if latest := latestVersionIfNewer(item); latest != "" {
		meta = truncateSingleLine("Latest "+latest, maxMetaRunes)
	}

	return alertFinding{
		Fingerprint:  fp,
		AlertType:    "cve",
		Kind:         findingKindCVE,
		Node:         strings.TrimSpace(item.Node),
		TargetType:   item.TargetType,
		Priority:     priority,
		Severity:     v.Severity,
		SeverityTone: tone,
		BadgeText:    badge,
		Component:    item.Name,
		Version:      formatItemVersion(item),
		Target:       strings.TrimSpace(string(item.TargetType)),
		RefLabel:     strings.TrimSpace(v.ID),
		RefURL:       sanitizeHTTPURL(v.URL),
		Meta:         meta,
	}
}

func formatEoLRef(item models.ManagedItem) string {
	product := strings.TrimSpace(item.EoL.Product)
	cycle := strings.TrimSpace(item.EoL.Cycle)
	switch {
	case product != "" && cycle != "":
		return product + " " + cycle
	case product != "" && !strings.EqualFold(product, item.Name):
		return product
	case cycle != "":
		return cycle
	default:
		return ""
	}
}

func formatEoLMeta(eol models.EoLInfo) string {
	if eolDate := strings.TrimSpace(eol.EoLDate); eolDate != "" {
		switch {
		case eol.DaysRemaining < 0:
			return fmt.Sprintf("EoL %s (%dd ago)", eolDate, -eol.DaysRemaining)
		case eol.DaysRemaining == 0:
			return fmt.Sprintf("EoL %s (today)", eolDate)
		default:
			return fmt.Sprintf("EoL %s (%dd left)", eolDate, eol.DaysRemaining)
		}
	}
	if msg := truncateSingleLine(eol.Message, maxMetaRunes); msg != "" {
		return msg
	}
	if eol.Status == models.EoLExpired {
		return "Expired"
	}
	return "Expiring soon"
}

func newEoLFinding(fp string, item models.ManagedItem) alertFinding {
	priority := priorityEoLExpiring
	tone := "warn"
	badge := "EOL EXPIRING"
	if item.EoL.Status == models.EoLExpired {
		priority = priorityEoLExpired
		tone = "crit"
		badge = "EOL EXPIRED"
	}

	return alertFinding{
		Fingerprint:  fp,
		AlertType:    "eol",
		Kind:         findingKindEoL,
		Node:         strings.TrimSpace(item.Node),
		TargetType:   item.TargetType,
		Priority:     priority,
		EoLStatus:    item.EoL.Status,
		SeverityTone: tone,
		BadgeText:    badge,
		Component:    item.Name,
		Version:      formatItemVersion(item),
		Target:       strings.TrimSpace(string(item.TargetType)),
		RefLabel:     formatEoLRef(item),
		Meta:         formatEoLMeta(item.EoL),
	}
}

func summarizeLinkageDetails(raw string) string {
	normalized := strings.ReplaceAll(raw, "\r\n", "\n")
	normalized = strings.ReplaceAll(normalized, "\r", "\n")
	var lines []string
	skippingWarnings := true
	for _, line := range strings.Split(normalized, "\n") {
		trimmed := strings.TrimSpace(line)
		if trimmed == "" {
			continue
		}
		if skippingWarnings && strings.HasPrefix(strings.ToLower(trimmed), "warning:") {
			continue
		}
		skippingWarnings = false
		lines = append(lines, trimmed)
	}
	if len(lines) == 0 {
		return ""
	}

	// Compact multi-line Homebrew "Missing libraries:" / "Broken libraries:" sections into library basenames.
	if len(lines) > 1 && strings.HasSuffix(lines[0], ":") {
		items := make([]string, 0, len(lines)-1)
		for _, line := range lines[1:] {
			if strings.HasSuffix(line, ":") {
				continue
			}
			items = append(items, line)
		}
		if len(items) == 0 {
			return truncateSingleLine(lines[0], maxMetaRunes)
		}
		labels := make([]string, 0, 2)
		for i := 0; i < len(items) && i < 2; i++ {
			entry := items[i]
			if strings.HasPrefix(entry, "/") {
				entry = path.Base(entry)
			}
			labels = append(labels, entry)
		}
		summary := strings.Join(labels, ", ")
		if len(items) > 2 {
			summary += fmt.Sprintf(" (+%d more)", len(items)-2)
		}
		lowerHeader := strings.ToLower(lines[0])
		switch {
		case strings.HasPrefix(lowerHeader, "missing"):
			summary = "Missing " + summary
		case strings.HasPrefix(lowerHeader, "broken"):
			summary = "Broken " + summary
		}
		return truncateSingleLine(summary, maxMetaRunes)
	}

	return truncateSingleLine(lines[0], maxMetaRunes)
}

func newLinkageFinding(fp string, item models.ManagedItem) alertFinding {
	badge := "BROKEN LINKAGE"
	if item.TargetType == models.TargetApt {
		badge = "BROKEN DEPENDENCY"
	}

	meta := summarizeLinkageDetails(item.LinkageDetails)
	if meta == "" {
		if latest := latestVersionIfNewer(item); latest != "" {
			meta = truncateSingleLine("Latest "+latest, maxMetaRunes)
		}
	}

	return alertFinding{
		Fingerprint:  fp,
		AlertType:    "linkage",
		Kind:         findingKindLinkage,
		Node:         strings.TrimSpace(item.Node),
		TargetType:   item.TargetType,
		Priority:     priorityLinkage,
		SeverityTone: "rose",
		BadgeText:    badge,
		Component:    item.Name,
		Version:      formatItemVersion(item),
		Target:       strings.TrimSpace(string(item.TargetType)),
		Meta:         meta,
	}
}

type findingCounts struct {
	total       int
	critCVE     int
	highCVE     int
	eolExpired  int
	eolExpiring int
	brewLinkage int
	aptLinkage  int
}

func countFindings(findings []alertFinding) findingCounts {
	var c findingCounts
	c.total = len(findings)
	for _, f := range findings {
		switch f.Kind {
		case findingKindCVE:
			if f.Severity == models.SeverityCritical {
				c.critCVE++
			} else {
				c.highCVE++
			}
		case findingKindEoL:
			if f.EoLStatus == models.EoLExpired {
				c.eolExpired++
			} else {
				c.eolExpiring++
			}
		case findingKindLinkage:
			if f.TargetType == models.TargetApt {
				c.aptLinkage++
			} else {
				c.brewLinkage++
			}
		}
	}
	return c
}

func buildScanAlertSubject(c findingCounts, namedNodes []string) string {
	cveTotal := c.critCVE + c.highCVE
	eolTotal := c.eolExpired + c.eolExpiring
	linkageTotal := c.brewLinkage + c.aptLinkage

	categories := 0
	if cveTotal > 0 {
		categories++
	}
	if eolTotal > 0 {
		categories++
	}
	if linkageTotal > 0 {
		categories++
	}

	var headline string
	if categories == 1 {
		switch {
		case cveTotal > 0:
			switch {
			case c.critCVE > 0 && c.highCVE == 0:
				headline = pluralize(c.critCVE, "Critical CVE", "Critical CVEs")
			case c.highCVE > 0 && c.critCVE == 0:
				headline = pluralize(c.highCVE, "High CVE", "High CVEs")
			default:
				headline = fmt.Sprintf("%s (%d Critical, %d High)", pluralize(cveTotal, "CVE", "CVEs"), c.critCVE, c.highCVE)
			}
		case eolTotal > 0:
			switch {
			case c.eolExpired > 0 && c.eolExpiring == 0:
				headline = pluralize(c.eolExpired, "Expired EoL Issue", "Expired EoL Issues")
			case c.eolExpiring > 0 && c.eolExpired == 0:
				headline = pluralize(c.eolExpiring, "Expiring EoL Warning", "Expiring EoL Warnings")
			default:
				headline = fmt.Sprintf("%s (%d Expired, %d Expiring)", pluralize(eolTotal, "EoL Issue", "EoL Issues"), c.eolExpired, c.eolExpiring)
			}
		default:
			if c.brewLinkage == 0 {
				headline = pluralize(c.aptLinkage, "Broken Dependency", "Broken Dependencies")
			} else {
				headline = pluralize(linkageTotal, "Broken Linkage Issue", "Broken Linkage Issues")
			}
		}
	} else {
		var parts []string
		if cveTotal > 0 {
			switch {
			case c.critCVE > 0 && c.highCVE == 0:
				parts = append(parts, pluralize(c.critCVE, "Critical CVE", "Critical CVEs"))
			case c.highCVE > 0 && c.critCVE == 0:
				parts = append(parts, pluralize(c.highCVE, "High CVE", "High CVEs"))
			default:
				parts = append(parts, pluralize(cveTotal, "CVE", "CVEs"))
			}
		}
		if eolTotal > 0 {
			parts = append(parts, fmt.Sprintf("%d EoL", eolTotal))
		}
		if linkageTotal > 0 {
			if c.brewLinkage == 0 {
				parts = append(parts, fmt.Sprintf("%d Broken %s", c.aptLinkage, singularOrPlural(c.aptLinkage, "Dependency", "Dependencies")))
			} else {
				parts = append(parts, fmt.Sprintf("%d Broken Linkage", linkageTotal))
			}
		}
		headline = fmt.Sprintf("%s (%s)", pluralize(c.total, "Finding", "Findings"), strings.Join(parts, ", "))
	}

	hostSuffix := ""
	switch len(namedNodes) {
	case 0:
		hostSuffix = ""
	case 1:
		hostSuffix = " on " + sanitizeEmailHeader(namedNodes[0])
	case 2:
		hostSuffix = fmt.Sprintf(" across %s, %s", sanitizeEmailHeader(namedNodes[0]), sanitizeEmailHeader(namedNodes[1]))
	default:
		hostSuffix = fmt.Sprintf(" across %d Nodes", len(namedNodes))
	}

	return sanitizeEmailHeader("[NAL Security Alert] " + headline + hostSuffix)
}

func buildScanAlertData(findings []alertFinding, scannedAt time.Time, dashboardURL string) (string, scanAlertData) {
	type groupAccum struct {
		node     string
		hasName  bool
		findings []alertFinding
	}
	byKey := make(map[string]*groupAccum)
	for _, f := range findings {
		rawNode := strings.TrimSpace(f.Node)
		displayNode := rawNode
		hasName := rawNode != ""
		key := ""
		if hasName {
			key = "named:" + strings.ToLower(rawNode)
		} else {
			displayNode = "Local"
		}
		acc, ok := byKey[key]
		if !ok {
			acc = &groupAccum{node: displayNode, hasName: hasName}
			byKey[key] = acc
		}
		acc.findings = append(acc.findings, f)
	}

	type sortedGroup struct {
		group   hostFindingGroup
		hasName bool
	}
	sortedGroups := make([]sortedGroup, 0, len(byKey))
	for _, acc := range byKey {
		sort.Slice(acc.findings, func(i, j int) bool {
			a, b := acc.findings[i], acc.findings[j]
			if a.Priority != b.Priority {
				return a.Priority < b.Priority
			}
			if a.BadgeText != b.BadgeText {
				return a.BadgeText < b.BadgeText
			}
			if al, bl := strings.ToLower(a.Component), strings.ToLower(b.Component); al != bl {
				return al < bl
			}
			if a.RefLabel != b.RefLabel {
				return a.RefLabel < b.RefLabel
			}
			return a.Fingerprint < b.Fingerprint
		})

		sortedGroups = append(sortedGroups, sortedGroup{
			group: hostFindingGroup{
				Node:        acc.node,
				MinPriority: acc.findings[0].Priority,
				Findings:    acc.findings,
			},
			hasName: acc.hasName,
		})
	}

	sort.Slice(sortedGroups, func(i, j int) bool {
		if sortedGroups[i].group.MinPriority != sortedGroups[j].group.MinPriority {
			return sortedGroups[i].group.MinPriority < sortedGroups[j].group.MinPriority
		}
		if li, lj := strings.ToLower(sortedGroups[i].group.Node), strings.ToLower(sortedGroups[j].group.Node); li != lj {
			return li < lj
		}
		return sortedGroups[i].hasName && !sortedGroups[j].hasName
	})

	groups := make([]hostFindingGroup, 0, len(sortedGroups))
	hostLabels := make([]string, 0, len(sortedGroups))
	for _, sg := range sortedGroups {
		groups = append(groups, sg.group)
		if sg.hasName || len(sortedGroups) > 1 {
			hostLabels = append(hostLabels, sg.group.Node)
		}
	}

	totals := countFindings(findings)
	subject := buildScanAlertSubject(totals, hostLabels)
	scannedAtLabel := formatAlertTimestamp(scannedAt)

	var scopeMeta string
	switch len(hostLabels) {
	case 0:
		scopeMeta = pluralize(totals.total, "finding", "findings")
	case 1:
		scopeMeta = fmt.Sprintf("%s · %s", pluralize(totals.total, "finding", "findings"), hostLabels[0])
	case 2:
		scopeMeta = fmt.Sprintf("%s · %s, %s", pluralize(totals.total, "finding", "findings"), hostLabels[0], hostLabels[1])
	default:
		scopeMeta = fmt.Sprintf("%s · %d hosts", pluralize(totals.total, "finding", "findings"), len(hostLabels))
	}

	preheader := strings.TrimPrefix(subject, "[NAL Security Alert] ")

	return subject, scanAlertData{
		Preheader:       preheader,
		ScannedAtLabel:  scannedAtLabel,
		ScopeMeta:       scopeMeta,
		CritCVECount:    totals.critCVE,
		HighCVECount:    totals.highCVE,
		EoLCount:        totals.eolExpired + totals.eolExpiring,
		EoLExpiredCount: totals.eolExpired,
		LinkageCount:    totals.brewLinkage + totals.aptLinkage,
		DashboardURL:    sanitizeDashboardURL(dashboardURL),
		HostGroups:      groups,
	}
}

func renderScanAlert(findings []alertFinding, scannedAt time.Time, dashboardURL string) (string, string, string, error) {
	subject, data := buildScanAlertData(findings, scannedAt, dashboardURL)

	var textBuf bytes.Buffer
	if err := scanAlertTextTmpl.Execute(&textBuf, data); err != nil {
		return "", "", "", fmt.Errorf("render scan alert text template: %w", err)
	}
	var htmlBuf bytes.Buffer
	if err := scanAlertHTMLTmpl.Execute(&htmlBuf, data); err != nil {
		return "", "", "", fmt.Errorf("render scan alert html template: %w", err)
	}
	return subject, strings.TrimSpace(textBuf.String()) + "\n", strings.TrimSpace(htmlBuf.String()) + "\n", nil
}

func renderRollbackAlert(serviceName, fromVer, toVer, reason string, ts time.Time, dashboardURL string) (string, string, string, error) {
	cleanService := sanitizeEmailHeader(serviceName)
	cleanFrom := sanitizeEmailHeader(fromVer)
	cleanTo := sanitizeEmailHeader(toVer)
	subject := fmt.Sprintf("[NAL ROLLBACK ALERT] %s automatically rolled back to %s", cleanService, cleanFrom)
	cleanReason := truncateSingleLine(reason, 400)
	if cleanReason == "" {
		cleanReason = "Post-update health verification failed"
	}
	tsLabel := formatAlertTimestamp(ts)
	data := rollbackAlertData{
		Preheader:       truncateSingleLine(fmt.Sprintf("%s rolled back to %s (attempted %s)", cleanService, cleanFrom, cleanTo), 160),
		ServiceName:     cleanService,
		RevertedTo:      cleanFrom,
		AttemptedTarget: cleanTo,
		Reason:          cleanReason,
		TimestampLabel:  tsLabel,
		DashboardURL:    sanitizeDashboardURL(dashboardURL),
	}

	var textBuf bytes.Buffer
	if err := rollbackAlertTextTmpl.Execute(&textBuf, data); err != nil {
		return "", "", "", fmt.Errorf("render rollback alert text template: %w", err)
	}
	var htmlBuf bytes.Buffer
	if err := rollbackAlertHTMLTmpl.Execute(&htmlBuf, data); err != nil {
		return "", "", "", fmt.Errorf("render rollback alert html template: %w", err)
	}
	return subject, strings.TrimSpace(textBuf.String()) + "\n", strings.TrimSpace(htmlBuf.String()) + "\n", nil
}

func renderTestAlert(toEmail string, ts time.Time, dashboardURL string) (string, string, string, error) {
	subject := "[NAL Security Hub] Test Notification"
	data := testAlertData{
		ToEmail:      sanitizeEmailHeader(toEmail),
		SentAtLabel:  formatAlertTimestamp(ts),
		DashboardURL: sanitizeDashboardURL(dashboardURL),
	}

	var textBuf bytes.Buffer
	if err := testAlertTextTmpl.Execute(&textBuf, data); err != nil {
		return "", "", "", fmt.Errorf("render test alert text template: %w", err)
	}
	var htmlBuf bytes.Buffer
	if err := testAlertHTMLTmpl.Execute(&htmlBuf, data); err != nil {
		return "", "", "", fmt.Errorf("render test alert html template: %w", err)
	}
	return subject, strings.TrimSpace(textBuf.String()) + "\n", strings.TrimSpace(htmlBuf.String()) + "\n", nil
}
