// Package metricsapi provides the shared metrics JSON contract, an opt-in
// authenticated HTTP server (/metrics and opt-in POST /purge) for peer hosts,
// and an authenticated HTTP client used by the Slack listener to query peers
// and trigger configured disk purges.
package metricsapi

import (
	"context"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/jaewoook/server-monitor/internal/collector"
	"github.com/jaewoook/server-monitor/internal/config"
	"github.com/jaewoook/server-monitor/internal/diskpurge"
	"github.com/jaewoook/server-monitor/internal/models"
)

const (
	// MetricsPath is the HTTP route serving point-in-time host metrics.
	MetricsPath = "/metrics"
	// PurgePath is the opt-in HTTP route triggering a configured disk purge.
	PurgePath = "/purge"
	// DefaultListenAddr is the safe loopback default bind address.
	DefaultListenAddr = "127.0.0.1:9109"
	// MaxResponseBytes bounds the peer JSON response body size.
	MaxResponseBytes = 256 * 1024

	defaultCollectTimeout    = 10 * time.Second
	defaultFetchTimeout      = 15 * time.Second
	defaultPurgeFetchTimeout = 150 * time.Second
	purgeWriteDeadlineBuffer = 30 * time.Second
	defaultShutdownGrace     = 5 * time.Second
	defaultMaxConcurrent     = 4
	serverReadHeaderTime     = 5 * time.Second
	serverReadTimeout        = 10 * time.Second
	serverWriteTimeout       = 15 * time.Second
	serverIdleTimeout        = 60 * time.Second
	serverMaxHeaderBytes     = 64 * 1024
)

// DiskPayload is the stable JSON wire contract for one mounted filesystem
// inside Payload.
type DiskPayload struct {
	MountPoint     string  `json:"mount_point"`
	Device         string  `json:"device,omitempty"`
	Fstype         string  `json:"fstype,omitempty"`
	TotalBytes     uint64  `json:"total_bytes"`
	UsedBytes      uint64  `json:"used_bytes"`
	AvailableBytes uint64  `json:"available_bytes"`
	PurgeableBytes *uint64 `json:"purgeable_bytes,omitempty"`
	UsedPercent    float64 `json:"used_percent"`
}

// Payload is the machine-readable contract shared by the `metrics` CLI
// subcommand, the authenticated HTTP `/metrics` endpoint, and the Slack
// status listener. Field names are stable API: peers may run different builds.
type Payload struct {
	Hostname           string        `json:"hostname"`
	Timestamp          string        `json:"timestamp"`
	CPUPercent         float64       `json:"cpu_percent"`
	CPUFailed          bool          `json:"cpu_failed,omitempty"`
	MemoryPercent      float64       `json:"memory_percent"`
	MemoryUsedBytes    uint64        `json:"memory_used_bytes,omitempty"`
	MemoryTotalBytes   uint64        `json:"memory_total_bytes,omitempty"`
	MemoryFailed       bool          `json:"memory_failed,omitempty"`
	DiskPercent        float64       `json:"disk_percent"`
	DiskMountPoint     string        `json:"disk_mount_point,omitempty"`
	DiskUsedBytes      uint64        `json:"disk_used_bytes,omitempty"`
	DiskTotalBytes     uint64        `json:"disk_total_bytes,omitempty"`
	DiskAvailableBytes uint64        `json:"disk_available_bytes,omitempty"`
	DiskPurgeableBytes *uint64       `json:"disk_purgeable_bytes,omitempty"`
	DiskFailed         bool          `json:"disk_failed,omitempty"`
	Disks              []DiskPayload `json:"disks,omitempty"`
	CPUTempCelsius     float64       `json:"cpu_temp_celsius,omitempty"`
	HasCPUTemp         bool          `json:"has_cpu_temp"`
	GPUTempCelsius     float64       `json:"gpu_temp_celsius,omitempty"`
	HasGPUTemp         bool          `json:"has_gpu_temp"`
	GPUPercent         float64       `json:"gpu_percent,omitempty"`
	HasGPUUtil         bool          `json:"has_gpu_util"`
	GPUFailed          bool          `json:"gpu_failed,omitempty"`
	UptimeSeconds      uint64        `json:"uptime_seconds"`
	Load1              float64       `json:"load_1"`
	Load5              float64       `json:"load_5"`
	Load15             float64       `json:"load_15"`
}

func cloneUint64Ptr(p *uint64) *uint64 {
	if p == nil {
		return nil
	}
	return new(*p)
}

// FromSystemMetrics converts collected SystemMetrics into a JSON Payload.
func FromSystemMetrics(hostname string, m *models.SystemMetrics) Payload {
	if m == nil {
		return Payload{Hostname: hostname}
	}
	var disks []DiskPayload
	if len(m.Disks) > 0 {
		disks = make([]DiskPayload, len(m.Disks))
		for i, d := range m.Disks {
			disks[i] = DiskPayload{
				MountPoint:     d.MountPoint,
				Device:         d.Device,
				Fstype:         d.Fstype,
				TotalBytes:     d.TotalBytes,
				UsedBytes:      d.UsedBytes,
				AvailableBytes: d.AvailableBytes,
				PurgeableBytes: cloneUint64Ptr(d.PurgeableBytes),
				UsedPercent:    d.UsedPercent,
			}
		}
	}
	return Payload{
		Hostname:           hostname,
		Timestamp:          m.Timestamp.Format(time.RFC3339),
		CPUPercent:         m.CPUPercent,
		CPUFailed:          m.CPUFailed,
		MemoryPercent:      m.MemoryPercent,
		MemoryUsedBytes:    m.MemoryUsedBytes,
		MemoryTotalBytes:   m.MemoryTotalBytes,
		MemoryFailed:       m.MemoryFailed,
		DiskPercent:        m.DiskPercent,
		DiskMountPoint:     m.DiskMountPoint,
		DiskUsedBytes:      m.DiskUsedBytes,
		DiskTotalBytes:     m.DiskTotalBytes,
		DiskAvailableBytes: m.DiskAvailableBytes,
		DiskPurgeableBytes: cloneUint64Ptr(m.DiskPurgeableBytes),
		DiskFailed:         m.DiskFailed,
		Disks:              disks,
		CPUTempCelsius:     m.CPUTempCelsius,
		HasCPUTemp:         m.HasCPUTemp,
		GPUTempCelsius:     m.GPUTempCelsius,
		HasGPUTemp:         m.HasGPUTemp,
		GPUPercent:         m.GPUPercent,
		HasGPUUtil:         m.HasGPUUtil,
		GPUFailed:          m.GPUFailed,
		UptimeSeconds:      m.UptimeSeconds,
		Load1:              m.Load1,
		Load5:              m.Load5,
		Load15:             m.Load15,
	}
}

// CollectorFunc collects point-in-time status metrics for the local host.
type CollectorFunc func(ctx context.Context) (*models.SystemMetrics, error)

// HandlerOption customizes NewHandler construction (primarily for tests).
type HandlerOption func(*handlerConfig)

type handlerConfig struct {
	collect        CollectorFunc
	collectTimeout time.Duration
	maxConcurrent  int
	purgeRunner    *diskpurge.Runner
	logger         *log.Logger
}

// WithCollector overrides the status metrics collector used by NewHandler.
func WithCollector(fn CollectorFunc) HandlerOption {
	return func(c *handlerConfig) { c.collect = fn }
}

// WithCollectTimeout overrides the per-request collection timeout.
func WithCollectTimeout(d time.Duration) HandlerOption {
	return func(c *handlerConfig) { c.collectTimeout = d }
}

// WithMaxConcurrent overrides the maximum number of concurrent metric scrapes.
func WithMaxConcurrent(n int) HandlerOption {
	return func(c *handlerConfig) { c.maxConcurrent = n }
}

// WithPurgeRunner attaches an opt-in diskpurge.Runner to serve POST /purge.
func WithPurgeRunner(r *diskpurge.Runner) HandlerOption {
	return func(c *handlerConfig) { c.purgeRunner = r }
}

// WithLogger routes operational warnings to l. Auth tokens are never logged.
func WithLogger(l *log.Logger) HandlerOption {
	return func(c *handlerConfig) { c.logger = l }
}

func defaultCollector(cfg *config.Config) CollectorFunc {
	diskMount := "/"
	if cfg != nil && cfg.Health.Disk.MountPoint != "" {
		diskMount = cfg.Health.Disk.MountPoint
	}
	coll := collector.New(0, diskMount)
	coll.SetCPUSampleInterval(200 * time.Millisecond)
	return coll.CollectStatusContext
}

// NewHandler builds an http.Handler serving GET /metrics (and opt-in POST /purge)
// with constant-time Bearer token authentication. It returns an error if authToken is blank.
func NewHandler(hostname, authToken string, opts ...HandlerOption) (http.Handler, error) {
	handler, _, err := newHandlerWithConfig(hostname, authToken, opts...)
	return handler, err
}

func newHandlerWithConfig(hostname, authToken string, opts ...HandlerOption) (http.Handler, handlerConfig, error) {
	token := strings.TrimSpace(authToken)
	if token == "" {
		return nil, handlerConfig{}, errors.New("metrics_api requires a non-empty auth_token")
	}

	hc := handlerConfig{
		collect:        defaultCollector(nil),
		collectTimeout: defaultCollectTimeout,
		maxConcurrent:  defaultMaxConcurrent,
	}
	for _, opt := range opts {
		opt(&hc)
	}
	if hc.collect == nil {
		hc.collect = defaultCollector(nil)
	}
	if hc.collectTimeout <= 0 {
		hc.collectTimeout = defaultCollectTimeout
	}
	if hc.maxConcurrent <= 0 {
		hc.maxConcurrent = defaultMaxConcurrent
	}

	logf := func(format string, args ...any) {
		if hc.logger != nil {
			hc.logger.Printf(format, args...)
		}
	}

	sem := make(chan struct{}, hc.maxConcurrent)

	mux := http.NewServeMux()
	mux.HandleFunc(MetricsPath, func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			w.Header().Set("Allow", http.MethodGet)
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		if !authorizeBearer(r.Header.Get("Authorization"), token) {
			w.Header().Set("WWW-Authenticate", `Bearer realm="server-monitor"`)
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}

		select {
		case sem <- struct{}{}:
			defer func() { <-sem }()
		default:
			w.Header().Set("Retry-After", "1")
			http.Error(w, "too many concurrent metrics requests", http.StatusServiceUnavailable)
			return
		}

		cctx, cancel := context.WithTimeout(r.Context(), hc.collectTimeout)
		defer cancel()

		metrics, collectErr := hc.collect(cctx)
		if collectErr != nil {
			logf("[metrics-api] warning: partial metric collection: %v", collectErr)
		}
		if metrics == nil {
			http.Error(w, "failed to collect metrics", http.StatusServiceUnavailable)
			return
		}

		payload := FromSystemMetrics(hostname, metrics)
		body, err := json.Marshal(payload)
		if err != nil {
			logf("[metrics-api] failed to encode metrics: %v", err)
			http.Error(w, "failed to encode metrics", http.StatusInternalServerError)
			return
		}

		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Cache-Control", "no-store")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write(body)
	})

	mux.HandleFunc(PurgePath, func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			w.Header().Set("Allow", http.MethodPost)
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		if !authorizeBearer(r.Header.Get("Authorization"), token) {
			w.Header().Set("WWW-Authenticate", `Bearer realm="server-monitor"`)
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}

		// Discard any client-supplied body without parsing; purge commands are
		// strictly defined by local operator YAML, never by remote callers.
		if r.Body != nil {
			_, _ = io.Copy(io.Discard, io.LimitReader(r.Body, 4096))
		}

		purgeTimeout := diskpurge.DefaultTimeout
		if hc.purgeRunner != nil {
			purgeTimeout = hc.purgeRunner.Timeout()
		}
		rc := http.NewResponseController(w)
		_ = rc.SetWriteDeadline(time.Now().Add(purgeTimeout + purgeWriteDeadlineBuffer))

		var res diskpurge.Result
		if hc.purgeRunner == nil {
			res = diskpurge.Result{
				Hostname: hostname,
				Status:   diskpurge.StatusNotConfigured,
				Message:  "disk purge is not enabled on this host",
			}
		} else {
			res = hc.purgeRunner.Run(r.Context())
		}
		logf("[metrics-api] disk purge finished: status=%s duration=%dms", res.Status, res.DurationMs)

		body, err := json.Marshal(res)
		if err != nil {
			logf("[metrics-api] failed to encode purge result: %v", err)
			http.Error(w, "failed to encode purge result", http.StatusInternalServerError)
			return
		}

		statusCode := purgeHTTPStatus(res.Status)
		if res.Status == diskpurge.StatusCooldown && res.CooldownRemainingSecs > 0 {
			w.Header().Set("Retry-After", strconv.Itoa(res.CooldownRemainingSecs))
		}
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Cache-Control", "no-store")
		w.WriteHeader(statusCode)
		_, _ = w.Write(body)
	})

	return mux, hc, nil
}

func purgeHTTPStatus(status string) int {
	switch status {
	case diskpurge.StatusOK:
		return http.StatusOK
	case diskpurge.StatusNotConfigured:
		return http.StatusNotImplemented
	case diskpurge.StatusBusy:
		return http.StatusConflict
	case diskpurge.StatusCooldown:
		return http.StatusTooManyRequests
	default:
		return http.StatusInternalServerError
	}
}

// Run starts the opt-in authenticated HTTP /metrics server and blocks until
// ctx is canceled or the server exits with an error.
func Run(ctx context.Context, cfg *config.Config, logger *log.Logger, opts ...HandlerOption) error {
	if cfg == nil || !cfg.MetricsAPI.Enabled {
		return errors.New("metrics_api is not enabled")
	}
	if ctx == nil {
		ctx = context.Background()
	}

	allOpts := make([]HandlerOption, 0, len(opts)+3)
	allOpts = append(allOpts,
		WithCollector(defaultCollector(cfg)),
		WithPurgeRunner(diskpurge.NewRunner(cfg)),
		WithLogger(logger),
	)
	allOpts = append(allOpts, opts...)

	handler, hc, err := newHandlerWithConfig(cfg.Server.Name, cfg.MetricsAPI.AuthToken, allOpts...)
	if err != nil {
		return err
	}

	if ctx.Err() != nil {
		return nil
	}

	listenAddr := strings.TrimSpace(cfg.MetricsAPI.ListenAddr)
	if listenAddr == "" {
		listenAddr = DefaultListenAddr
	}

	ln, err := net.Listen("tcp", listenAddr)
	if err != nil {
		return fmt.Errorf("metrics_api listen on %q failed: %w", listenAddr, err)
	}

	srv := &http.Server{
		Handler:           handler,
		BaseContext:       func(net.Listener) context.Context { return ctx },
		ReadHeaderTimeout: serverReadHeaderTime,
		ReadTimeout:       serverReadTimeout,
		WriteTimeout:      serverWriteTimeout,
		IdleTimeout:       serverIdleTimeout,
		MaxHeaderBytes:    serverMaxHeaderBytes,
	}

	if logger != nil {
		purgeActive := hc.purgeRunner != nil && hc.purgeRunner.Enabled()
		if purgeActive {
			logger.Printf("[metrics-api] serving authenticated %s and %s on %s", MetricsPath, PurgePath, ln.Addr().String())
		} else {
			logger.Printf("[metrics-api] serving authenticated %s on %s", MetricsPath, ln.Addr().String())
			if cfg.Health.Disk.Purge.Enabled {
				logger.Printf("[metrics-api] warning: health.disk.purge.enabled is true but no purge command is configured; %s will return not_configured", PurgePath)
			}
		}
	}

	errCh := make(chan error, 1)
	go func() {
		if serveErr := srv.Serve(ln); serveErr != nil && !errors.Is(serveErr, http.ErrServerClosed) {
			errCh <- serveErr
			return
		}
		errCh <- nil
	}()

	select {
	case <-ctx.Done():
		shutdownCtx, cancel := context.WithTimeout(context.Background(), defaultShutdownGrace)
		defer cancel()
		if shutdownErr := srv.Shutdown(shutdownCtx); shutdownErr != nil {
			_ = srv.Close()
		}
		return <-errCh
	case serveErr := <-errCh:
		return serveErr
	}
}

func authorizeBearer(headerVal, expectedToken string) bool {
	if expectedToken == "" {
		return false
	}
	parts := strings.SplitN(strings.TrimSpace(headerVal), " ", 2)
	if len(parts) != 2 || !strings.EqualFold(parts[0], "Bearer") {
		return false
	}
	provided := strings.TrimSpace(parts[1])
	return subtle.ConstantTimeCompare([]byte(provided), []byte(expectedToken)) == 1
}

// noRedirect blocks HTTP redirects so Bearer credentials are never forwarded
// to another destination.
func noRedirect(*http.Request, []*http.Request) error {
	return http.ErrUseLastResponse
}

// NewClient builds an HTTP client suitable for polling authenticated peer
// /metrics endpoints. Redirects are disabled to prevent token leakage.
func NewClient(timeout time.Duration, transport http.RoundTripper) *http.Client {
	return &http.Client{
		Timeout:       timeout,
		Transport:     transport,
		CheckRedirect: noRedirect,
	}
}

// Fetch queries a peer's authenticated HTTP /metrics endpoint and decodes its
// Payload. authToken is never included in returned errors.
func Fetch(ctx context.Context, client *http.Client, rawURL, authToken string) (*Payload, error) {
	if ctx == nil {
		ctx = context.Background()
	}

	trimmedURL := strings.TrimSpace(rawURL)
	if trimmedURL == "" {
		return nil, errors.New("peer metrics URL is not configured")
	}
	parsed, err := url.Parse(trimmedURL)
	if err != nil || (parsed.Scheme != "http" && parsed.Scheme != "https") || parsed.Host == "" || parsed.User != nil {
		return nil, errors.New("invalid peer metrics URL (must be http:// or https:// without embedded credentials)")
	}

	token := strings.TrimSpace(authToken)
	if token == "" {
		return nil, errors.New("peer auth_token is not configured")
	}

	httpClient := NewClient(defaultFetchTimeout, nil)
	if client != nil {
		cloned := *client
		if cloned.CheckRedirect == nil {
			cloned.CheckRedirect = noRedirect
		}
		httpClient = &cloned
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, parsed.String(), nil)
	if err != nil {
		return nil, fmt.Errorf("could not build metrics request: %s", redactToken(err.Error(), token))
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Accept", "application/json")

	resp, err := httpClient.Do(req)
	if err != nil {
		if isTimeoutError(ctx, err) {
			return nil, errors.New("metrics request timed out")
		}
		return nil, fmt.Errorf("metrics request failed: %s", redactToken(err.Error(), token))
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
		switch {
		case resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden:
			return nil, fmt.Errorf("metrics endpoint rejected authentication (HTTP %d)", resp.StatusCode)
		case resp.StatusCode >= 300 && resp.StatusCode < 400:
			return nil, fmt.Errorf("metrics endpoint redirected unexpectedly (HTTP %d)", resp.StatusCode)
		default:
			return nil, fmt.Errorf("metrics endpoint returned HTTP %d", resp.StatusCode)
		}
	}

	body, err := io.ReadAll(io.LimitReader(resp.Body, MaxResponseBytes+1))
	if err != nil {
		if isTimeoutError(ctx, err) {
			return nil, errors.New("metrics request timed out")
		}
		return nil, fmt.Errorf("failed to read metrics response: %s", redactToken(err.Error(), token))
	}
	if len(body) > MaxResponseBytes {
		return nil, errors.New("peer metrics output too large")
	}

	var payload Payload
	if err := json.Unmarshal(body, &payload); err != nil {
		return nil, fmt.Errorf("peer returned invalid metrics JSON: %v", err)
	}
	return &payload, nil
}

// PurgeURLFromMetricsURL derives the peer's POST /purge endpoint URL from its
// configured /metrics URL so operators do not need to duplicate host URLs.
func PurgeURLFromMetricsURL(rawURL string) (string, error) {
	trimmedURL := strings.TrimSpace(rawURL)
	if trimmedURL == "" {
		return "", errors.New("peer URL is not configured")
	}
	parsed, err := url.Parse(trimmedURL)
	if err != nil || (parsed.Scheme != "http" && parsed.Scheme != "https") || parsed.Host == "" || parsed.User != nil {
		return "", errors.New("invalid peer URL (must be http:// or https:// without embedded credentials)")
	}
	parsed.RawQuery = ""
	parsed.Fragment = ""
	parsed.RawPath = ""

	p := strings.TrimRight(parsed.Path, "/")
	switch {
	case strings.HasSuffix(p, PurgePath):
		parsed.Path = p
	case strings.HasSuffix(p, MetricsPath):
		parsed.Path = strings.TrimSuffix(p, MetricsPath) + PurgePath
	case p == "":
		parsed.Path = PurgePath
	default:
		parsed.Path = p + PurgePath
	}
	return parsed.String(), nil
}

// TriggerPurge calls a peer's authenticated HTTP POST /purge endpoint (derived
// from its configured /metrics URL) and returns its structured diskpurge.Result.
// authToken is never included in returned errors.
func TriggerPurge(ctx context.Context, client *http.Client, metricsOrPurgeURL, authToken string) (*diskpurge.Result, error) {
	if ctx == nil {
		ctx = context.Background()
	}

	targetURL, err := PurgeURLFromMetricsURL(metricsOrPurgeURL)
	if err != nil {
		return nil, err
	}

	token := strings.TrimSpace(authToken)
	if token == "" {
		return nil, errors.New("peer auth_token is not configured")
	}

	httpClient := NewClient(defaultPurgeFetchTimeout, nil)
	if client != nil {
		cloned := *client
		if cloned.CheckRedirect == nil {
			cloned.CheckRedirect = noRedirect
		}
		httpClient = &cloned
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, targetURL, nil)
	if err != nil {
		return nil, fmt.Errorf("could not build purge request: %s", redactToken(err.Error(), token))
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Accept", "application/json")

	resp, err := httpClient.Do(req)
	if err != nil {
		if isTimeoutError(ctx, err) {
			return nil, errors.New("purge request timed out")
		}
		return nil, fmt.Errorf("purge request failed: %s", redactToken(err.Error(), token))
	}
	defer resp.Body.Close()

	switch {
	case resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden:
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
		return nil, fmt.Errorf("purge endpoint rejected authentication (HTTP %d)", resp.StatusCode)
	case resp.StatusCode >= 300 && resp.StatusCode < 400:
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
		return nil, fmt.Errorf("purge endpoint redirected unexpectedly (HTTP %d)", resp.StatusCode)
	case resp.StatusCode == http.StatusNotFound:
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
		return nil, fmt.Errorf("purge endpoint not supported by peer (HTTP %d)", resp.StatusCode)
	}

	body, err := io.ReadAll(io.LimitReader(resp.Body, MaxResponseBytes+1))
	if err != nil {
		if isTimeoutError(ctx, err) {
			return nil, errors.New("purge request timed out")
		}
		return nil, fmt.Errorf("failed to read purge response: %s", redactToken(err.Error(), token))
	}
	if len(body) > MaxResponseBytes {
		return nil, errors.New("peer purge output too large")
	}

	switch resp.StatusCode {
	case http.StatusOK,
		http.StatusConflict,
		http.StatusTooManyRequests,
		http.StatusInternalServerError,
		http.StatusNotImplemented:
		var result diskpurge.Result
		if err := json.Unmarshal(body, &result); err == nil && result.Status != "" {
			return &result, nil
		}
		if resp.StatusCode == http.StatusOK {
			return nil, errors.New("peer returned invalid purge JSON")
		}
	}

	return nil, fmt.Errorf("purge endpoint returned HTTP %d", resp.StatusCode)
}

func isTimeoutError(ctx context.Context, err error) bool {
	if errors.Is(ctx.Err(), context.DeadlineExceeded) || errors.Is(err, context.DeadlineExceeded) {
		return true
	}
	var netErr net.Error
	return errors.As(err, &netErr) && netErr.Timeout()
}

func redactToken(msg, token string) string {
	if token == "" || !strings.Contains(msg, token) {
		return msg
	}
	return strings.ReplaceAll(msg, token, "[redacted]")
}
