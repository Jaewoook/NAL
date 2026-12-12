// Package slackcommands implements the opt-in Slack slash-command status
// feature: `/server-monitor ram|usage|temperature [axis|atlas]` answered with
// private (ephemeral) replies from the host running the Socket Mode listener.
//
// Security model:
//   - Slack text never becomes a shell command or SSH destination. Hosts are
//     resolved only from operator-configured peer names; the only remote
//     execution is the fixed, read-only metrics command over a configured SSH
//     alias with BatchMode and strict host-key checking.
//   - Replies are ephemeral and scoped to the configured workspace (team_id)
//     and, when configured, allow-listed users and channels.
//   - Slack credentials and response URLs are never logged.
package slackcommands

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"os/exec"
	"strings"
	"sync"
	"time"

	"github.com/jaewoook/server-monitor/internal/collector"
	"github.com/jaewoook/server-monitor/internal/config"
	"github.com/jaewoook/server-monitor/internal/models"
)

const (
	// defaultResponseTimeout bounds a single deferred reply delivery.
	defaultResponseTimeout = 10 * time.Second
	// defaultPeerTimeout bounds one peer metrics fetch.
	defaultPeerTimeout = 15 * time.Second
	// localCollectTimeout bounds the local metrics collection.
	localCollectTimeout = 10 * time.Second
	// maxPeerOutputBytes bounds remote JSON output we are willing to parse.
	maxPeerOutputBytes = 256 * 1024
)

// Fixed, read-only metrics command executed on configured peer hosts. It is a
// compile-time constant; Slack text is never interpolated into it.
const fixedPeerMetricsCommand = `if [ -x "$HOME/repos/NAL/daemons/server-monitor/server-monitor" ]; then exec "$HOME/repos/NAL/daemons/server-monitor/server-monitor" metrics; fi; exec server-monitor metrics`

// hostMetrics mirrors cmd/server-monitor's metricsPayload JSON contract.
type hostMetrics struct {
	Hostname         string  `json:"hostname"`
	Timestamp        string  `json:"timestamp"`
	CPUPercent       float64 `json:"cpu_percent"`
	CPUFailed        bool    `json:"cpu_failed,omitempty"`
	MemoryPercent    float64 `json:"memory_percent"`
	MemoryUsedBytes  uint64  `json:"memory_used_bytes,omitempty"`
	MemoryTotalBytes uint64  `json:"memory_total_bytes,omitempty"`
	MemoryFailed     bool    `json:"memory_failed,omitempty"`
	CPUTempCelsius   float64 `json:"cpu_temp_celsius,omitempty"`
	HasCPUTemp       bool    `json:"has_cpu_temp"`
	GPUTempCelsius   float64 `json:"gpu_temp_celsius,omitempty"`
	HasGPUTemp       bool    `json:"has_gpu_temp"`
	GPUPercent       float64 `json:"gpu_percent,omitempty"`
	HasGPUUtil       bool    `json:"has_gpu_util"`
	GPUFailed        bool    `json:"gpu_failed,omitempty"`
	UptimeSeconds    uint64  `json:"uptime_seconds"`
	Load1            float64 `json:"load_1"`
	Load5            float64 `json:"load_5"`
	Load15           float64 `json:"load_15"`
}

// hostResult is one host's outcome: exactly one of Metrics/Err is meaningful.
type hostResult struct {
	DisplayName string
	Metrics     *hostMetrics
	Err         error
}

// LocalMetricsFunc gathers this host's metrics.
type LocalMetricsFunc func(ctx context.Context) (*hostMetrics, error)

// PeerFetcher fetches one peer's metrics over the trusted SSH path.
type PeerFetcher func(ctx context.Context, sshHost string) (*hostMetrics, error)

// Responder delivers a private reply for a slash command invocation.
type Responder func(ctx context.Context, channelID, userID, text string) error

// Handler processes slash command invocations.
type Handler struct {
	localName    string
	commandName  string
	teamID       string
	allowedUsers []string
	allowedChans []string
	peers        []config.SlackSocketPeerConfig
	peerTimeout  time.Duration

	collectLocal LocalMetricsFunc
	fetchPeer    PeerFetcher
	logger       *log.Logger
}

// Option customizes Handler construction.
type Option func(*Handler)

// WithLocalMetrics overrides the local metrics source (used in tests).
func WithLocalMetrics(fn LocalMetricsFunc) Option {
	return func(h *Handler) { h.collectLocal = fn }
}

// WithPeerFetcher overrides the SSH peer fetcher (used in tests).
func WithPeerFetcher(fn PeerFetcher) Option {
	return func(h *Handler) { h.fetchPeer = fn }
}

// WithLogger routes operational diagnostics to logger. The logger receives
// only host aliases, command kinds, and errors — never Slack credentials,
// user IDs, or response URLs.
func WithLogger(l *log.Logger) Option {
	return func(h *Handler) { h.logger = l }
}

// NewHandler builds a Handler from configuration.
func NewHandler(cfg *config.Config, opts ...Option) *Handler {
	sc := cfg.Notifications.Commands
	peerTimeout := time.Duration(sc.SSHTimeoutSec) * time.Second
	if peerTimeout <= 0 {
		peerTimeout = defaultPeerTimeout
	}
	h := &Handler{
		localName:    cfg.Server.Name,
		commandName:  sc.Command.Name,
		teamID:       sc.TeamID,
		allowedUsers: sc.AllowedUsers,
		allowedChans: sc.AllowedChans,
		peers:        sc.Peers,
		peerTimeout:  peerTimeout,
		collectLocal: defaultLocalMetrics(cfg),
		fetchPeer:    defaultPeerFetcher(peerTimeout),
	}
	for _, opt := range opts {
		opt(h)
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
	return func(ctx context.Context) (*hostMetrics, error) {
		m, err := coll.CollectStatusContext(ctx)
		if m == nil {
			return nil, errors.New("local metric collection produced no metrics")
		}
		payload := &hostMetrics{
			Hostname:         cfg.Server.Name,
			Timestamp:        m.Timestamp.Format(time.RFC3339),
			CPUPercent:       m.CPUPercent,
			CPUFailed:        m.CPUFailed,
			MemoryPercent:    m.MemoryPercent,
			MemoryUsedBytes:  m.MemoryUsedBytes,
			MemoryTotalBytes: m.MemoryTotalBytes,
			MemoryFailed:     m.MemoryFailed,
			CPUTempCelsius:   m.CPUTempCelsius,
			HasCPUTemp:       m.HasCPUTemp,
			GPUTempCelsius:   m.GPUTempCelsius,
			HasGPUTemp:       m.HasGPUTemp,
			GPUPercent:       m.GPUPercent,
			HasGPUUtil:       m.HasGPUUtil,
			GPUFailed:        m.GPUFailed,
			UptimeSeconds:    m.UptimeSeconds,
			Load1:            m.Load1,
			Load5:            m.Load5,
			Load15:           m.Load15,
		}
		// Subsystem failures still yield partial metrics; only a fully nil
		// result is a hard error. Surface joined errors for logging.
		if err != nil {
			return payload, fmt.Errorf("partial local metrics: %w", err)
		}
		return payload, nil
	}
}

// defaultPeerFetcher runs the fixed metrics command on a configured SSH host
// alias: noninteractive (BatchMode), strict host-key checking, connect and
// overall timeouts. sshHost always comes from operator YAML, never Slack.
func defaultPeerFetcher(timeout time.Duration) PeerFetcher {
	return func(ctx context.Context, sshHost string) (*hostMetrics, error) {
		ctx, cancel := context.WithTimeout(ctx, timeout)
		defer cancel()

		args := []string{
			"-o", "BatchMode=yes",
			"-o", "StrictHostKeyChecking=yes",
			"-o", "ConnectTimeout=10",
			"--",
			sshHost,
			fixedPeerMetricsCommand,
		}
		cmd := exec.CommandContext(ctx, "ssh", args...)
		var stdout bytes.Buffer
		cmd.Stdout = &stdout
		cmd.WaitDelay = time.Second
		runErr := cmd.Run()
		if runErr != nil {
			if ctx.Err() == context.DeadlineExceeded {
				return nil, fmt.Errorf("ssh timed out after %v", timeout)
			}
			return nil, fmt.Errorf("ssh command failed: %v", runErr)
		}
		out := stdout.Bytes()
		if len(out) > maxPeerOutputBytes {
			return nil, errors.New("peer metrics output too large")
		}
		var payload hostMetrics
		if err := json.Unmarshal(out, &payload); err != nil {
			return nil, fmt.Errorf("peer returned invalid metrics JSON: %v", err)
		}
		return &payload, nil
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

// Handle validates the invocation scope, gathers metrics concurrently, and
// delivers a private reply via respond. It always attempts a reply when the
// invocation is authorized; delivery failures are logged, not returned.
func (h *Handler) Handle(ctx context.Context, inv Invocation, respond Responder) {
	if !h.authorized(inv) {
		h.logf("[slack-commands] rejected command %q from unauthorized scope", h.commandName)
		return
	}

	kind, hostFilter, err := parseSubcommand(inv.Text)
	if err != nil {
		h.reply(ctx, inv, respond, usageText)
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

const usageText = "Usage: `/server-monitor ram|usage|temperature [axis|atlas]`"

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
	case "ram", "usage", "temperature":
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
			m, err := h.fetchPeer(pctx, peer.Host)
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

	if r.Err != nil && r.Metrics == nil {
		fmt.Fprintf(&sb, "  • Error: %s\n", escapeSlack(r.Err.Error()))
		return sb.String()
	}
	m := r.Metrics
	if r.Err != nil {
		fmt.Fprintf(&sb, "  • Warning: partial reading (%s)\n", escapeSlack(r.Err.Error()))
	}

	switch kind {
	case "ram":
		fmt.Fprintf(&sb, "  • RAM: %s\n", formatRAM(m))
	case "usage":
		fmt.Fprintf(&sb, "  • CPU: %s\n", formatCPU(m))
		fmt.Fprintf(&sb, "  • RAM: %s\n", formatRAM(m))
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

func formatRAM(m *hostMetrics) string {
	if m.MemoryFailed {
		return "error (memory telemetry failed)"
	}
	line := fmt.Sprintf("%.1f%%", m.MemoryPercent)
	if m.MemoryTotalBytes > 0 {
		used := m.MemoryUsedBytes
		line = fmt.Sprintf("%.1f%% (%s / %s)", m.MemoryPercent,
			formatBytes(used), formatBytes(m.MemoryTotalBytes))
	}
	return line
}

func formatBytes(bytes uint64) string {
	const unit = 1024
	if bytes < unit {
		return fmt.Sprintf("%d B", bytes)
	}
	div, exp := uint64(unit), 0
	for n := bytes / unit; n >= unit && exp < 5; n /= unit {
		div *= unit
		exp++
	}
	return fmt.Sprintf("%.1f %ciB", float64(bytes)/float64(div), "KMGTPE"[exp])
}

func formatCPU(m *hostMetrics) string {
	if m.CPUFailed {
		return "error (CPU telemetry failed)"
	}
	return fmt.Sprintf("%.1f%%", m.CPUPercent)
}

func formatGPUUtil(m *hostMetrics) string {
	if m.GPUFailed {
		return "error (GPU telemetry read failed)"
	}
	if !m.HasGPUUtil {
		return unavailableText
	}
	return fmt.Sprintf("%.1f%%", m.GPUPercent)
}

func formatCPUTemp(m *hostMetrics) string {
	if !m.HasCPUTemp {
		return unavailableText
	}
	return fmt.Sprintf("%.1f°C", m.CPUTempCelsius)
}

func formatGPUTemp(m *hostMetrics) string {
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
