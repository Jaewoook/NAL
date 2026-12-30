// Package slackcommands implements the opt-in Slack slash-command feature:
// `/server-monitor ram|disk|usage|temperature|purge [axis|atlas]` answered with
// private (ephemeral) replies from the host running the Socket Mode listener.
//
// Security model:
//   - Slack text never becomes a shell command or HTTP destination. Hosts are
//     resolved only from operator-configured peer names; remote peers are
//     queried via authenticated HTTP requests to operator-configured URLs with
//     redirects disabled, and disk purge runs only operator-configured YAML argv.
//   - Replies are ephemeral and scoped to the configured workspace (team_id)
//     and, when configured, allow-listed users and channels.
//   - Slack credentials, peer auth tokens, and response URLs are never logged.
package slackcommands

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"math"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/jaewoook/server-monitor/internal/collector"
	"github.com/jaewoook/server-monitor/internal/config"
	"github.com/jaewoook/server-monitor/internal/diskpurge"
	"github.com/jaewoook/server-monitor/internal/metricsapi"
	"github.com/jaewoook/server-monitor/internal/models"
)

const (
	// defaultResponseTimeout bounds a single deferred reply delivery.
	defaultResponseTimeout = 10 * time.Second
	// defaultPeerTimeout bounds one peer metrics fetch.
	defaultPeerTimeout = 15 * time.Second
	// defaultPeerPurgeTimeout bounds one peer POST /purge request.
	defaultPeerPurgeTimeout = 150 * time.Second
	// localCollectTimeout bounds the local metrics collection.
	localCollectTimeout = 10 * time.Second
	// localPurgeTimeoutBuffer extends the local purge context beyond the
	// command timeout so before/after disk snapshots can complete cleanly.
	localPurgeTimeoutBuffer = 30 * time.Second
	// maxSlackDisksPerHost bounds rendered disk entries per host so a peer with
	// many mounts cannot overflow Slack message limits.
	maxSlackDisksPerHost = 10
	// maxSlackPurgeDetailRunes caps sanitized failure output included in a Slack reply.
	maxSlackPurgeDetailRunes = 240
)

// hostResult is one host's outcome: exactly one of Metrics/Err is meaningful.
type hostResult struct {
	DisplayName string
	Metrics     *metricsapi.Payload
	Err         error
}

// hostPurgeResult is one host's purge outcome.
type hostPurgeResult struct {
	DisplayName string
	Result      *diskpurge.Result
	Err         error
}

// LocalMetricsFunc gathers this host's metrics.
type LocalMetricsFunc func(ctx context.Context) (*metricsapi.Payload, error)

// PeerFetcher fetches one peer's metrics over the configured HTTP metrics endpoint.
type PeerFetcher func(ctx context.Context, peer config.SlackSocketPeerConfig) (*metricsapi.Payload, error)

// LocalPurgeFunc executes the local host's configured disk purge command.
type LocalPurgeFunc func(ctx context.Context) (*diskpurge.Result, error)

// PeerPurger triggers a peer's authenticated HTTP POST /purge endpoint.
type PeerPurger func(ctx context.Context, peer config.SlackSocketPeerConfig) (*diskpurge.Result, error)

// Responder delivers a private reply for a slash command invocation.
type Responder func(ctx context.Context, channelID, userID, text string) error

// Handler processes slash command invocations.
type Handler struct {
	localName         string
	commandName       string
	teamID            string
	allowedUsers      []string
	allowedChans      []string
	peers             []config.SlackSocketPeerConfig
	peerTimeout       time.Duration
	peerPurgeTimeout  time.Duration
	localPurgeTimeout time.Duration
	httpTransport     http.RoundTripper

	collectLocal LocalMetricsFunc
	fetchPeer    PeerFetcher
	purgeLocal   LocalPurgeFunc
	purgePeer    PeerPurger
	purgeRunner  *diskpurge.Runner
	logger       *log.Logger
}

// Option customizes Handler construction.
type Option func(*Handler)

// WithLocalMetrics overrides the local metrics source (used in tests).
func WithLocalMetrics(fn LocalMetricsFunc) Option {
	return func(h *Handler) { h.collectLocal = fn }
}

// WithPeerFetcher overrides the peer metrics fetcher (used in tests).
func WithPeerFetcher(fn PeerFetcher) Option {
	return func(h *Handler) { h.fetchPeer = fn }
}

// WithLocalPurger overrides the local disk purge executor (used in tests).
func WithLocalPurger(fn LocalPurgeFunc) Option {
	return func(h *Handler) { h.purgeLocal = fn }
}

// WithPeerPurger overrides the remote peer disk purge caller (used in tests).
func WithPeerPurger(fn PeerPurger) Option {
	return func(h *Handler) { h.purgePeer = fn }
}

// WithPurgeRunner attaches a shared diskpurge.Runner so Slack commands and the
// HTTP API share serialization and cooldown state.
func WithPurgeRunner(r *diskpurge.Runner) Option {
	return func(h *Handler) { h.purgeRunner = r }
}

// WithHTTPTransport configures the HTTP transport used by the default peer
// metrics fetcher (primarily for hermetic tests).
func WithHTTPTransport(rt http.RoundTripper) Option {
	return func(h *Handler) { h.httpTransport = rt }
}

// WithLogger routes operational diagnostics to logger. The logger receives
// only host aliases, command kinds, and errors — never Slack credentials,
// peer auth tokens, user IDs, or response URLs.
func WithLogger(l *log.Logger) Option {
	return func(h *Handler) { h.logger = l }
}

// NewHandler builds a Handler from configuration.
func NewHandler(cfg *config.Config, opts ...Option) *Handler {
	sc := cfg.Notifications.Commands
	peerTimeout := time.Duration(sc.PeerTimeoutSec) * time.Second
	if peerTimeout <= 0 {
		peerTimeout = defaultPeerTimeout
	}
	peerPurgeTimeout := time.Duration(sc.PeerPurgeTimeoutSec) * time.Second
	if peerPurgeTimeout <= 0 {
		peerPurgeTimeout = defaultPeerPurgeTimeout
	}
	h := &Handler{
		localName:        cfg.Server.Name,
		commandName:      sc.Command.Name,
		teamID:           sc.TeamID,
		allowedUsers:     sc.AllowedUsers,
		allowedChans:     sc.AllowedChans,
		peers:            sc.Peers,
		peerTimeout:      peerTimeout,
		peerPurgeTimeout: peerPurgeTimeout,
		collectLocal:     defaultLocalMetrics(cfg),
	}
	for _, opt := range opts {
		opt(h)
	}
	if h.purgeRunner == nil {
		h.purgeRunner = diskpurge.NewRunner(cfg)
	}
	h.localPurgeTimeout = h.purgeRunner.Timeout() + localPurgeTimeoutBuffer
	if h.fetchPeer == nil {
		h.fetchPeer = defaultPeerFetcher(h.peerTimeout, h.httpTransport)
	}
	if h.purgeLocal == nil {
		runner := h.purgeRunner
		h.purgeLocal = func(ctx context.Context) (*diskpurge.Result, error) {
			res := runner.Run(ctx)
			return &res, nil
		}
	}
	if h.purgePeer == nil {
		h.purgePeer = defaultPeerPurger(h.peerPurgeTimeout, h.httpTransport)
	}
	return h
}

func (h *Handler) logf(format string, args ...any) {
	if h.logger != nil {
		h.logger.Printf(format, args...)
	}
}

func defaultLocalMetrics(cfg *config.Config) LocalMetricsFunc {
	coll := collector.New(0, cfg.Health.Disk.MountPoint)
	coll.SetCPUSampleInterval(200 * time.Millisecond)
	return func(ctx context.Context) (*metricsapi.Payload, error) {
		m, err := coll.CollectStatusContext(ctx)
		if m == nil {
			return nil, errors.New("local metric collection produced no metrics")
		}
		payload := metricsapi.FromSystemMetrics(cfg.Server.Name, m)
		// Subsystem failures still yield partial metrics; only a fully nil
		// result is a hard error. Surface joined errors for logging.
		if err != nil {
			return &payload, fmt.Errorf("partial local metrics: %w", err)
		}
		return &payload, nil
	}
}

// defaultPeerFetcher queries a peer's authenticated HTTP /metrics endpoint.
// Peer URLs and auth tokens always come from operator YAML, never Slack.
func defaultPeerFetcher(timeout time.Duration, transport http.RoundTripper) PeerFetcher {
	client := metricsapi.NewClient(timeout, transport)
	return func(ctx context.Context, peer config.SlackSocketPeerConfig) (*metricsapi.Payload, error) {
		pctx, cancel := context.WithTimeout(ctx, timeout)
		defer cancel()
		return metricsapi.Fetch(pctx, client, peer.URL, peer.AuthToken)
	}
}

// defaultPeerPurger calls a peer's authenticated HTTP POST /purge endpoint.
// Peer URLs and auth tokens always come from operator YAML, never Slack.
func defaultPeerPurger(timeout time.Duration, transport http.RoundTripper) PeerPurger {
	client := metricsapi.NewClient(timeout, transport)
	return func(ctx context.Context, peer config.SlackSocketPeerConfig) (*diskpurge.Result, error) {
		pctx, cancel := context.WithTimeout(ctx, timeout)
		defer cancel()
		return metricsapi.TriggerPurge(pctx, client, peer.URL, peer.AuthToken)
	}
}

// Invocation is a slash command request from Slack.
type Invocation struct {
	TeamID    string
	ChannelID string
	UserID    string
	Command   string
	Text      string
}

// Handle validates the invocation scope, gathers metrics or triggers opt-in
// disk purges concurrently, and delivers a private reply via respond. It always
// attempts a reply when the invocation is authorized; delivery failures are
// logged, not returned.
func (h *Handler) Handle(ctx context.Context, inv Invocation, respond Responder) {
	if ctx == nil {
		ctx = context.Background()
	}
	if !h.authorized(inv) {
		h.logf("[slack-commands] rejected command %q from unauthorized scope", h.commandName)
		return
	}

	kind, hostFilter, err := parseSubcommand(inv.Text)
	if err != nil {
		h.reply(ctx, inv, respond, h.usageText())
		return
	}

	if kind == "purge" {
		results := h.runPurge(ctx, hostFilter)
		h.reply(ctx, inv, respond, formatPurgeResults(results))
		return
	}

	results := h.gather(ctx, hostFilter)
	h.reply(ctx, inv, respond, formatStatus(kind, results))
}

// authorized enforces workspace and allow-list scope. Empty allow-lists mean
// "any authenticated member of the configured workspace".
func (h *Handler) authorized(inv Invocation) bool {
	if h.teamID != "" && inv.TeamID != h.teamID {
		return false
	}
	if len(h.allowedUsers) > 0 && !containsFold(h.allowedUsers, inv.UserID) {
		return false
	}
	if len(h.allowedChans) > 0 && !containsFold(h.allowedChans, inv.ChannelID) {
		return false
	}
	return true
}

func containsFold(list []string, want string) bool {
	for _, v := range list {
		if strings.EqualFold(v, want) {
			return true
		}
	}
	return false
}

func (h *Handler) usageText() string {
	cmd := h.commandName
	if cmd == "" {
		cmd = "/server-monitor"
	}
	return fmt.Sprintf("Usage: `%s ram|disk|usage|temperature|purge [axis|atlas]`", cmd)
}

var errInvalidSubcommand = errors.New("invalid status subcommand")

// hostTokenPattern is a conservative allow-list for the optional host token:
// letters, digits, hyphens, underscores, and dots only. Anything else (shell
// metacharacters, flags, URLs) is rejected as a usage error before any host
// resolution happens.
func isSafeHostToken(s string) bool {
	if s == "" || len(s) > 64 {
		return false
	}
	for _, r := range s {
		switch {
		case r >= 'a' && r <= 'z',
			r >= 'A' && r <= 'Z',
			r >= '0' && r <= '9',
			r == '-', r == '_', r == '.':
		default:
			return false
		}
	}
	return true
}

// parseSubcommand parses the free-form Slack `text` argument into a metric
// kind and optional host filter. Host filters must match a configured peer
// name; unknown or malformed tokens are rejected as usage errors, never
// executed.
func parseSubcommand(text string) (kind string, hostFilter string, err error) {
	fields := strings.Fields(text)
	if len(fields) == 0 {
		return "", "", errInvalidSubcommand
	}
	switch strings.ToLower(fields[0]) {
	case "ram", "disk", "usage", "temperature", "purge":
		kind = strings.ToLower(fields[0])
	default:
		return "", "", errInvalidSubcommand
	}
	if len(fields) > 2 {
		return "", "", errInvalidSubcommand
	}
	if len(fields) == 2 {
		if !isSafeHostToken(fields[1]) {
			return "", "", errInvalidSubcommand
		}
		hostFilter = strings.ToLower(fields[1])
	}
	return kind, hostFilter, nil
}

// targets returns the ordered host set for a filter: the local host always
// participates under its configured name, peers by their configured names.
func (h *Handler) targets(hostFilter string) (local bool, peers []config.SlackSocketPeerConfig) {
	if hostFilter == "" {
		return true, h.peers
	}
	localName := strings.ToLower(h.localName)
	if hostFilter == localName || hostFilter == strings.TrimPrefix(localName, "nal-") {
		return true, nil
	}
	for _, p := range h.peers {
		if strings.EqualFold(hostFilter, p.Name) {
			return false, []config.SlackSocketPeerConfig{p}
		}
	}
	return false, nil
}

// gather collects metrics for all targets concurrently.
func (h *Handler) gather(ctx context.Context, hostFilter string) []hostResult {
	local, peers := h.targets(hostFilter)
	if !local && len(peers) == 0 {
		return []hostResult{{
			DisplayName: hostFilter,
			Err:         fmt.Errorf("unknown host %q (not a configured host)", hostFilter),
		}}
	}

	total := len(peers)
	if local {
		total++
	}
	results := make([]hostResult, total)
	var wg sync.WaitGroup

	i := 0
	if local {
		results[i] = hostResult{DisplayName: h.localName}
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			lctx, cancel := context.WithTimeout(ctx, localCollectTimeout)
			defer cancel()
			m, err := h.collectLocal(lctx)
			results[idx].Metrics = m
			results[idx].Err = err
		}(i)
		i++
	}
	for _, p := range peers {
		results[i] = hostResult{DisplayName: p.Name}
		wg.Add(1)
		go func(idx int, peer config.SlackSocketPeerConfig) {
			defer wg.Done()
			pctx, cancel := context.WithTimeout(ctx, h.peerTimeout)
			defer cancel()
			m, err := h.fetchPeer(pctx, peer)
			results[idx].Metrics = m
			results[idx].Err = err
			if err != nil {
				h.logf("[slack-commands] peer %q fetch failed: %v", peer.Name, err)
			}
		}(i, p)
		i++
	}

	wg.Wait()
	return results
}

// runPurge triggers disk purge concurrently across the targeted hosts.
func (h *Handler) runPurge(ctx context.Context, hostFilter string) []hostPurgeResult {
	local, peers := h.targets(hostFilter)
	if !local && len(peers) == 0 {
		return []hostPurgeResult{{
			DisplayName: hostFilter,
			Err:         fmt.Errorf("unknown host %q (not a configured host)", hostFilter),
		}}
	}

	total := len(peers)
	if local {
		total++
	}
	results := make([]hostPurgeResult, total)
	var wg sync.WaitGroup

	i := 0
	if local {
		results[i] = hostPurgeResult{DisplayName: h.localName}
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			lctx, cancel := context.WithTimeout(ctx, h.localPurgeTimeout)
			defer cancel()
			res, err := h.purgeLocal(lctx)
			results[idx].Result = res
			results[idx].Err = err
			if err != nil {
				h.logf("[slack-commands] local purge failed: %v", err)
			} else if res != nil {
				h.logf("[slack-commands] local purge finished: status=%s duration=%dms", res.Status, res.DurationMs)
			}
		}(i)
		i++
	}
	for _, p := range peers {
		results[i] = hostPurgeResult{DisplayName: p.Name}
		wg.Add(1)
		go func(idx int, peer config.SlackSocketPeerConfig) {
			defer wg.Done()
			pctx, cancel := context.WithTimeout(ctx, h.peerPurgeTimeout)
			defer cancel()
			res, err := h.purgePeer(pctx, peer)
			results[idx].Result = res
			results[idx].Err = err
			if err != nil {
				h.logf("[slack-commands] peer %q purge failed: %v", peer.Name, err)
			} else if res != nil {
				h.logf("[slack-commands] peer %q purge finished: status=%s duration=%dms", peer.Name, res.Status, res.DurationMs)
			}
		}(i, p)
		i++
	}

	wg.Wait()
	return results
}

func formatPurgeResults(results []hostPurgeResult) string {
	var sb strings.Builder
	sb.WriteString("*Disk purge*\n")
	for _, r := range results {
		sb.WriteString(formatPurgeHostSection(r))
		sb.WriteString("\n")
	}
	return strings.TrimRight(sb.String(), "\n")
}

func formatPurgeHostSection(r hostPurgeResult) string {
	var sb strings.Builder
	fmt.Fprintf(&sb, "*%s*\n", escapeSlack(r.DisplayName))

	if r.Result == nil {
		msg := "purge failed"
		if r.Err != nil {
			msg = r.Err.Error()
		}
		fmt.Fprintf(&sb, "  • Error: %s\n", sanitizeSlackInline(stripTokens(msg)))
		return sb.String()
	}

	res := r.Result
	switch res.Status {
	case diskpurge.StatusOK:
		fmt.Fprintf(&sb, "  • Status: completed (%s)\n", formatPurgeDuration(res.DurationMs))
		writePurgeDiskDelta(&sb, res, true)
	case diskpurge.StatusNotConfigured:
		sb.WriteString("  • Status: not configured\n")
	case diskpurge.StatusBusy:
		sb.WriteString("  • Status: already running\n")
	case diskpurge.StatusCooldown:
		if res.CooldownRemainingSecs > 0 {
			fmt.Fprintf(&sb, "  • Status: in cooldown (%s remaining)\n", models.FormatUptime(uint64(res.CooldownRemainingSecs)))
		} else {
			sb.WriteString("  • Status: in cooldown\n")
		}
	default:
		reason := sanitizeSlackInline(stripTokens(res.Message))
		if reason == "" {
			reason = "command failed"
		}
		if res.DurationMs > 0 {
			fmt.Fprintf(&sb, "  • Status: failed (%s, %s)\n", reason, formatPurgeDuration(res.DurationMs))
		} else {
			fmt.Fprintf(&sb, "  • Status: failed (%s)\n", reason)
		}
		writePurgeDiskDelta(&sb, res, false)
		if detail := sanitizePurgeDetail(res.Output); detail != "" {
			fmt.Fprintf(&sb, "  • Details: %s\n", detail)
		}
	}
	return sb.String()
}

func isValidSnapshot(s *diskpurge.DiskSnapshot) bool {
	return s != nil && s.TotalBytes > 0 && !math.IsNaN(s.UsedPercent) && !math.IsInf(s.UsedPercent, 0)
}

func writePurgeDiskDelta(sb *strings.Builder, res *diskpurge.Result, showUnavailable bool) {
	mount := sanitizeSlackInline(res.MountPoint)
	if mount == "" && res.After != nil {
		mount = sanitizeSlackInline(res.After.MountPoint)
	}
	if mount == "" && res.Before != nil {
		mount = sanitizeSlackInline(res.Before.MountPoint)
	}
	if mount == "" {
		mount = "/"
	}

	beforeOK := isValidSnapshot(res.Before)
	afterOK := isValidSnapshot(res.After)
	if beforeOK && afterOK {
		fmt.Fprintf(sb, "  • Disk (%s): %.1f%% → %.1f%% (%s, %s free)\n",
			mount,
			res.Before.UsedPercent,
			res.After.UsedPercent,
			formatFreedDelta(res.FreedBytes),
			models.FormatBytes(res.After.AvailableBytes),
		)
		return
	}
	if afterOK {
		fmt.Fprintf(sb, "  • Disk (%s): %.1f%% (%s free)\n",
			mount,
			res.After.UsedPercent,
			models.FormatBytes(res.After.AvailableBytes),
		)
		return
	}
	if showUnavailable {
		fmt.Fprintf(sb, "  • Disk (%s): %s\n", mount, unavailableText)
	}
}

func formatFreedDelta(delta int64) string {
	switch {
	case delta > 0:
		return fmt.Sprintf("%s freed", models.FormatBytes(uint64(delta)))
	case delta == 0:
		return "0 B freed"
	case delta == math.MinInt64:
		return fmt.Sprintf("-%s net", models.FormatBytes(uint64(math.MaxInt64)))
	default:
		return fmt.Sprintf("-%s net", models.FormatBytes(uint64(-delta)))
	}
}

func formatPurgeDuration(ms int64) string {
	if ms < 0 {
		ms = 0
	}
	if ms < 1000 {
		return fmt.Sprintf("%dms", ms)
	}
	if ms < 60_000 {
		return fmt.Sprintf("%.1fs", float64(ms)/1000.0)
	}
	return models.FormatUptime(uint64(ms / 1000))
}

func sanitizePurgeDetail(raw string) string {
	cleaned := sanitizeSlackInline(stripTokens(raw))
	if cleaned == "" {
		return ""
	}
	runes := []rune(cleaned)
	if len(runes) > maxSlackPurgeDetailRunes {
		return string(runes[:maxSlackPurgeDetailRunes]) + "..."
	}
	return cleaned
}

func (h *Handler) reply(ctx context.Context, inv Invocation, respond Responder, text string) {
	if respond == nil {
		return
	}
	rctx, cancel := context.WithTimeout(ctx, defaultResponseTimeout)
	defer cancel()
	if err := respond(rctx, inv.ChannelID, inv.UserID, text); err != nil {
		h.logf("[slack-commands] reply delivery failed: %v", err)
	}
}

// formatStatus renders the ephemeral reply body for a metric kind.
func formatStatus(kind string, results []hostResult) string {
	var sb strings.Builder
	switch kind {
	case "ram":
		sb.WriteString("*RAM status*\n")
	case "disk":
		sb.WriteString("*Disk status*\n")
	case "usage":
		sb.WriteString("*Usage status*\n")
	case "temperature":
		sb.WriteString("*Temperature status*\n")
	}
	for _, r := range results {
		sb.WriteString(formatHostSection(kind, r))
		sb.WriteString("\n")
	}
	return strings.TrimRight(sb.String(), "\n")
}

const unavailableText = "_unavailable_"

func formatHostSection(kind string, r hostResult) string {
	var sb strings.Builder
	fmt.Fprintf(&sb, "*%s*\n", escapeSlack(r.DisplayName))

	if r.Metrics == nil {
		msg := "metrics unavailable"
		if r.Err != nil {
			msg = r.Err.Error()
		}
		fmt.Fprintf(&sb, "  • Error: %s\n", escapeSlack(msg))
		return sb.String()
	}
	m := r.Metrics
	if r.Err != nil {
		fmt.Fprintf(&sb, "  • Warning: partial reading (%s)\n", escapeSlack(r.Err.Error()))
	}

	switch kind {
	case "ram":
		fmt.Fprintf(&sb, "  • RAM: %s\n", formatRAM(m))
	case "disk":
		writeDiskLines(&sb, m, false, true)
	case "usage":
		fmt.Fprintf(&sb, "  • CPU: %s\n", formatCPU(m))
		fmt.Fprintf(&sb, "  • RAM: %s\n", formatRAM(m))
		writeDiskLines(&sb, m, true, false)
		fmt.Fprintf(&sb, "  • GPU: %s\n", formatGPUUtil(m))
		if m.UptimeSeconds > 0 {
			fmt.Fprintf(&sb, "  • Uptime: %s\n", models.FormatUptime(m.UptimeSeconds))
		}
	case "temperature":
		fmt.Fprintf(&sb, "  • CPU temp: %s\n", formatCPUTemp(m))
		fmt.Fprintf(&sb, "  • GPU temp: %s\n", formatGPUTemp(m))
	}
	return sb.String()
}

func formatRAM(m *metricsapi.Payload) string {
	if m.MemoryFailed {
		return "error (memory telemetry failed)"
	}
	line := fmt.Sprintf("%.1f%%", m.MemoryPercent)
	if m.MemoryTotalBytes > 0 {
		used := m.MemoryUsedBytes
		line = fmt.Sprintf("%.1f%% (%s / %s)", m.MemoryPercent,
			models.FormatBytes(used), models.FormatBytes(m.MemoryTotalBytes))
	}
	return line
}

func writeDiskLines(sb *strings.Builder, m *metricsapi.Payload, prefixLabel, includePurgeable bool) {
	validDisks := make([]metricsapi.DiskPayload, 0, len(m.Disks))
	for _, d := range m.Disks {
		mp := sanitizeSlackInline(d.MountPoint)
		if mp == "" || d.TotalBytes == 0 || math.IsNaN(d.UsedPercent) || math.IsInf(d.UsedPercent, 0) {
			continue
		}
		d.MountPoint = mp
		validDisks = append(validDisks, d)
	}

	primaryMount := sanitizeSlackInline(m.DiskMountPoint)
	if m.DiskFailed {
		switch {
		case primaryMount != "" && prefixLabel:
			fmt.Fprintf(sb, "  • Disk (%s): error (disk telemetry failed)\n", primaryMount)
		case primaryMount != "":
			fmt.Fprintf(sb, "  • %s: error (disk telemetry failed)\n", primaryMount)
		default:
			fmt.Fprintf(sb, "  • Disk: error (disk telemetry failed)\n")
		}
		if len(validDisks) == 0 {
			return
		}
	}
	if len(validDisks) > 0 {
		shown := validDisks
		overflow := 0
		if len(validDisks) > maxSlackDisksPerHost {
			shown = validDisks[:maxSlackDisksPerHost]
			overflow = len(validDisks) - maxSlackDisksPerHost
		}
		for _, d := range shown {
			entry := fmt.Sprintf("%.1f%% (%s / %s, %s free)",
				d.UsedPercent,
				models.FormatBytes(d.UsedBytes),
				models.FormatBytes(d.TotalBytes),
				models.FormatBytes(d.AvailableBytes))
			if includePurgeable && d.PurgeableBytes != nil {
				entry += " · " + models.FormatPurgeable(*d.PurgeableBytes)
			}
			if prefixLabel {
				fmt.Fprintf(sb, "  • Disk (%s): %s\n", d.MountPoint, entry)
			} else {
				fmt.Fprintf(sb, "  • %s: %s\n", d.MountPoint, entry)
			}
		}
		if overflow > 0 {
			fmt.Fprintf(sb, "  • _+%d more mount(s)_\n", overflow)
		}
		return
	}
	if m.DiskTotalBytes == 0 && m.DiskPercent == 0 {
		fmt.Fprintf(sb, "  • Disk: %s\n", unavailableText)
		return
	}
	line := fmt.Sprintf("%.1f%%", m.DiskPercent)
	if m.DiskTotalBytes > 0 {
		line = fmt.Sprintf("%.1f%% (%s / %s, %s free)",
			m.DiskPercent,
			models.FormatBytes(m.DiskUsedBytes),
			models.FormatBytes(m.DiskTotalBytes),
			models.FormatBytes(m.DiskAvailableBytes))
		if includePurgeable && m.DiskPurgeableBytes != nil {
			line += " · " + models.FormatPurgeable(*m.DiskPurgeableBytes)
		}
	}
	if primaryMount != "" {
		if prefixLabel {
			fmt.Fprintf(sb, "  • Disk (%s): %s\n", primaryMount, line)
		} else {
			fmt.Fprintf(sb, "  • %s: %s\n", primaryMount, line)
		}
		return
	}
	fmt.Fprintf(sb, "  • Disk: %s\n", line)
}

func formatCPU(m *metricsapi.Payload) string {
	if m.CPUFailed {
		return "error (CPU telemetry failed)"
	}
	return fmt.Sprintf("%.1f%%", m.CPUPercent)
}

func formatGPUUtil(m *metricsapi.Payload) string {
	if m.GPUFailed {
		return "error (GPU telemetry read failed)"
	}
	if !m.HasGPUUtil {
		return unavailableText
	}
	return fmt.Sprintf("%.1f%%", m.GPUPercent)
}

func formatCPUTemp(m *metricsapi.Payload) string {
	if !m.HasCPUTemp {
		return unavailableText
	}
	return fmt.Sprintf("%.1f°C", m.CPUTempCelsius)
}

func formatGPUTemp(m *metricsapi.Payload) string {
	if !m.HasGPUTemp {
		return unavailableText
	}
	return fmt.Sprintf("%.1f°C", m.GPUTempCelsius)
}

// escapeSlack escapes the three characters Slack mrkdwn treats specially.
func escapeSlack(s string) string {
	r := strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;")
	return r.Replace(s)
}

// sanitizeSlackInline collapses newlines and control characters before
// escaping Slack mrkdwn specials so peer-supplied mount paths stay single-line.
func sanitizeSlackInline(s string) string {
	var sb strings.Builder
	sb.Grow(len(s))
	for _, r := range s {
		if r < 0x20 || r == 0x7f {
			sb.WriteByte(' ')
			continue
		}
		sb.WriteRune(r)
	}
	return escapeSlack(strings.TrimSpace(sb.String()))
}

// postJSON posts a JSON payload to a temporary Slack response URL with a
// bounded timeout. The URL is a short-lived credential: it is never logged.
func postJSON(ctx context.Context, client *http.Client, responseURL string, payload any) error {
	body, err := json.Marshal(payload)
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, responseURL, bytes.NewReader(body))
	if err != nil {
		return errors.New("could not create Slack response request")
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := client.Do(req)
	if err != nil {
		return errors.New("request to Slack failed")
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 64*1024))
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return fmt.Errorf("response_url delivery failed (status %d)", resp.StatusCode)
	}
	return nil
}
