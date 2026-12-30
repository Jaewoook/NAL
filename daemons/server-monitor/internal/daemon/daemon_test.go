package daemon

import (
	"context"
	"errors"
	"io"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jaewoook/server-monitor/internal/alert"
	"github.com/jaewoook/server-monitor/internal/config"
	"github.com/jaewoook/server-monitor/internal/detector"
	"github.com/jaewoook/server-monitor/internal/digest"
	"github.com/jaewoook/server-monitor/internal/heartbeat"
	"github.com/jaewoook/server-monitor/internal/models"
	"github.com/jaewoook/server-monitor/internal/notifier"
	"github.com/jaewoook/server-monitor/internal/version"
)

type mockCollector struct {
	metrics *models.SystemMetrics
	err     error
	calls   atomic.Int32
}

func (m *mockCollector) Collect() (*models.SystemMetrics, error) {
	m.calls.Add(1)
	if m.err != nil {
		return nil, m.err
	}
	return m.metrics, nil
}

type mockChannel struct {
	name   string
	alerts []*models.Alert
}

func (m *mockChannel) Name() string { return m.name }
func (m *mockChannel) Send(a *models.Alert) error {
	m.alerts = append(m.alerts, a)
	return nil
}

type roundTripFunc func(req *http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(req *http.Request) (*http.Response, error) {
	return f(req)
}

func TestDaemonSingleStepSpikeAlert(t *testing.T) {
	cfg := config.DefaultConfig()
	cfg.Server.Name = "test-host"
	cfg.CPU.Spike.Enabled = true
	cfg.CPU.Spike.ThresholdPercent = 80.0
	cfg.CPU.Spike.SustainedSeconds = 1 // 1 count in detector for quick trigger

	coll := &mockCollector{
		metrics: &models.SystemMetrics{
			Timestamp:     time.Now(),
			CPUPercent:    95.0,
			MemoryPercent: 40.0,
			DiskPercent:   50.0,
		},
	}

	det := detector.New(cfg)
	cooldowns := map[string]time.Duration{
		detector.RuleCPUSpike: 10 * time.Minute,
	}
	mgr := alert.NewManager(cfg.Server.Name, cooldowns, true)
	ch := &mockChannel{name: "mock"}
	disp := notifier.NewDispatcher(ch)

	d, err := New(cfg,
		WithCollector(coll),
		WithDetector(det),
		WithAlertManager(mgr),
		WithDispatcher(disp),
	)
	if err != nil {
		t.Fatalf("failed to create daemon: %v", err)
	}

	ctx := context.Background()
	// Step 1: breach count 1 -> triggers spike
	if err := d.Step(ctx); err != nil {
		t.Fatalf("unexpected step error: %v", err)
	}

	if len(ch.alerts) != 1 {
		t.Fatalf("expected 1 alert dispatched, got %d", len(ch.alerts))
	}
	if ch.alerts[0].MetricName != detector.RuleCPUSpike {
		t.Errorf("expected CPU alert %s, got %s", detector.RuleCPUSpike, ch.alerts[0].MetricName)
	}
	if ch.alerts[0].Level != models.AlertLevelCritical {
		t.Errorf("expected Critical alert level, got %s", ch.alerts[0].Level)
	}
}

func TestDaemonStepWithNilDispatcher(t *testing.T) {
	cfg := config.DefaultConfig()
	cfg.CPU.Spike.Enabled = true
	cfg.CPU.Spike.ThresholdPercent = 80.0
	cfg.CPU.Spike.SustainedSeconds = 1
	cfg.Digest.Enabled = true
	cfg.Digest.IntervalHours = 1

	coll := &mockCollector{
		metrics: &models.SystemMetrics{
			Timestamp:     time.Now(),
			CPUPercent:    95.0,
			MemoryPercent: 40.0,
			DiskPercent:   50.0,
		},
	}

	det := detector.New(cfg)
	cooldowns := map[string]time.Duration{
		detector.RuleCPUSpike: 10 * time.Minute,
	}
	mgr := alert.NewManager(cfg.Server.Name, cooldowns, true)
	dig := digest.New(cfg.Server.Name, 1*time.Hour)
	dig.Reset()

	d, err := New(cfg,
		WithCollector(coll),
		WithDetector(det),
		WithAlertManager(mgr),
		WithDigest(dig),
		WithDispatcher(nil),
	)
	if err != nil {
		t.Fatalf("failed to create daemon: %v", err)
	}

	// Should not panic when alerts and digest are produced with nil dispatcher
	if err := d.Step(context.Background()); err != nil {
		t.Fatalf("unexpected step error with nil dispatcher: %v", err)
	}
}

func TestDaemonStepCollectorErrorGraceful(t *testing.T) {
	cfg := config.DefaultConfig()
	cfg.Heartbeat.Enabled = true
	cfg.Heartbeat.URL = "http://heartbeat.local/ping"

	coll := &mockCollector{
		err: errors.New("hardware sensor unavailable"),
	}

	var heartbeatCount int32
	hb := heartbeat.New(cfg.Heartbeat.URL, 60*time.Second)
	hb.SetTransport(roundTripFunc(func(req *http.Request) (*http.Response, error) {
		atomic.AddInt32(&heartbeatCount, 1)
		return &http.Response{
			StatusCode: http.StatusOK,
			Body:       io.NopCloser(strings.NewReader("ok")),
			Header:     make(http.Header),
		}, nil
	}))

	d, err := New(cfg,
		WithCollector(coll),
		WithHeartbeat(hb),
	)
	if err != nil {
		t.Fatalf("failed to create daemon: %v", err)
	}

	// Should not return an error or panic; collector failure should be logged and heartbeat should still tick
	err = d.Step(context.Background())
	if err != nil {
		t.Fatalf("Step() should handle collector error gracefully, got: %v", err)
	}

	if atomic.LoadInt32(&heartbeatCount) != 1 {
		t.Errorf("expected heartbeat to tick despite collector error, got %d pings", atomic.LoadInt32(&heartbeatCount))
	}
}

func TestDaemonDigestExecution(t *testing.T) {
	cfg := config.DefaultConfig()
	cfg.Digest.Enabled = true
	cfg.Digest.IntervalHours = 24

	coll := &mockCollector{
		metrics: &models.SystemMetrics{
			Timestamp:     time.Now(),
			CPUPercent:    20.0,
			MemoryPercent: 30.0,
			DiskPercent:   40.0,
			UptimeSeconds: 3600,
		},
	}

	ch := &mockChannel{name: "mock"}
	disp := notifier.NewDispatcher(ch)

	dig := digest.New(cfg.Server.Name, 24*time.Hour)
	// Reset so it ticks on first step
	dig.Reset()

	d, err := New(cfg,
		WithCollector(coll),
		WithDispatcher(disp),
		WithDigest(dig),
	)
	if err != nil {
		t.Fatalf("failed to create daemon: %v", err)
	}

	err = d.Step(context.Background())
	if err != nil {
		t.Fatalf("unexpected step error: %v", err)
	}

	if len(ch.alerts) != 1 {
		t.Fatalf("expected 1 digest alert dispatched, got %d", len(ch.alerts))
	}
	if ch.alerts[0].Title != "System Health Digest" {
		t.Errorf("expected digest title, got %s", ch.alerts[0].Title)
	}
}

func TestDaemonRunCancellation(t *testing.T) {
	cfg := config.DefaultConfig()
	cfg.Server.CheckIntervalSeconds = 1

	coll := &mockCollector{
		metrics: &models.SystemMetrics{
			Timestamp:     time.Now(),
			CPUPercent:    10.0,
			MemoryPercent: 20.0,
			DiskPercent:   30.0,
		},
	}

	d, err := New(cfg, WithCollector(coll))
	if err != nil {
		t.Fatalf("failed to create daemon: %v", err)
	}
	// override interval for rapid test
	d.interval = 10 * time.Millisecond

	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()

	done := make(chan error, 1)
	go func() {
		done <- d.Run(ctx)
	}()

	select {
	case err := <-done:
		if err != nil {
			t.Errorf("expected clean nil exit on context cancel, got: %v", err)
		}
	case <-time.After(500 * time.Millisecond):
		t.Fatalf("daemon did not terminate within timeout")
	}
}

func TestDaemonStartupAndShutdownNotifications(t *testing.T) {
	cfg := config.DefaultConfig()
	cfg.Server.Name = "prod-server"
	cfg.Server.CheckIntervalSeconds = 1
	cfg.Alerting.NotifyOnStartup = true
	cfg.Alerting.NotifyOnShutdown = true

	coll := &mockCollector{
		metrics: &models.SystemMetrics{
			Timestamp:     time.Now(),
			CPUPercent:    15.0,
			MemoryPercent: 45.0,
			DiskPercent:   60.0,
			UptimeSeconds: 7200,
		},
	}

	ch := &mockChannel{name: "mock"}
	disp := notifier.NewDispatcher(ch)

	d, err := New(cfg, WithCollector(coll), WithDispatcher(disp))
	if err != nil {
		t.Fatalf("failed to create daemon: %v", err)
	}
	d.interval = 10 * time.Millisecond

	ctx, cancel := context.WithCancel(context.Background())

	done := make(chan error, 1)
	go func() {
		done <- d.Run(ctx)
	}()

	// Wait briefly for startup notification
	time.Sleep(30 * time.Millisecond)

	// Trigger clean shutdown
	cancel()

	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("expected clean exit, got: %v", err)
		}
	case <-time.After(500 * time.Millisecond):
		t.Fatalf("daemon did not terminate within timeout")
	}

	if len(ch.alerts) < 2 {
		t.Fatalf("expected at least 2 alerts (startup and shutdown), got %d", len(ch.alerts))
	}

	startupAlert := ch.alerts[0]
	if !strings.Contains(startupAlert.Title, "Server Monitor Online") {
		t.Errorf("expected startup alert title, got: %s", startupAlert.Title)
	}
	if !strings.Contains(startupAlert.Message, "Version: "+version.Current()) {
		t.Errorf("expected version in startup message, got: %s", startupAlert.Message)
	}
	if !strings.Contains(startupAlert.Message, "Uptime: 2h 0m 0s") {
		t.Errorf("expected uptime in startup message, got: %s", startupAlert.Message)
	}
	if startupAlert.Level != models.AlertLevelResolved {
		t.Errorf("expected Resolved level for startup, got: %s", startupAlert.Level)
	}

	shutdownAlert := ch.alerts[len(ch.alerts)-1]
	if !strings.Contains(shutdownAlert.Title, "Server Monitor Shutting Down") {
		t.Errorf("expected shutdown alert title, got: %s", shutdownAlert.Title)
	}
	if !strings.Contains(shutdownAlert.Message, "termination signal") {
		t.Errorf("expected termination message, got: %s", shutdownAlert.Message)
	}
	if shutdownAlert.Level != models.AlertLevelWarning {
		t.Errorf("expected Warning level for shutdown, got: %s", shutdownAlert.Level)
	}
}

func TestDaemonTemperatureAlert(t *testing.T) {
	cfg := config.DefaultConfig()
	cfg.Server.Name = "test-host"
	cfg.Health.Temperature.Enabled = true
	cfg.Health.Temperature.CPUThresholdCelsius = 75.0
	cfg.Health.Temperature.SustainedSeconds = 1
	cfg.Server.CheckIntervalSeconds = 1

	coll := &mockCollector{
		metrics: &models.SystemMetrics{
			Timestamp:      time.Now(),
			CPUPercent:     10.0,
			MemoryPercent:  20.0,
			DiskPercent:    30.0,
			HasCPUTemp:     true,
			CPUTempCelsius: 82.5,
		},
	}

	d, err := New(cfg, WithCollector(coll))
	if err != nil {
		t.Fatalf("failed to create daemon: %v", err)
	}

	ch := &mockChannel{name: "test-chan"}
	disp := notifier.NewDispatcher(ch)
	d.dispatcher = disp

	ctx := context.Background()
	if err := d.Step(ctx); err != nil {
		t.Fatalf("step failed: %v", err)
	}

	if len(ch.alerts) != 1 {
		t.Fatalf("expected 1 temperature alert, got %d", len(ch.alerts))
	}
	if ch.alerts[0].Title != "[test-host] CPU Temperature Alert" {
		t.Errorf("expected title '[test-host] CPU Temperature Alert', got %q", ch.alerts[0].Title)
	}
	if !strings.Contains(ch.alerts[0].Message, "82.5°C") {
		t.Errorf("expected 82.5°C in alert message, got %q", ch.alerts[0].Message)
	}
	if ch.alerts[0].Unit != "°C" {
		t.Errorf("expected alert unit '°C', got %q", ch.alerts[0].Unit)
	}
}

func TestDaemonStartupReusesInitialMetrics(t *testing.T) {
	cfg := config.DefaultConfig()
	cfg.Server.Name = "reuse-host"
	cfg.Alerting.NotifyOnStartup = true
	cfg.Alerting.NotifyOnShutdown = false

	coll := &mockCollector{
		metrics: &models.SystemMetrics{
			Timestamp:     time.Now(),
			CPUPercent:    12.0,
			MemoryPercent: 34.0,
			DiskPercent:   56.0,
			UptimeSeconds: 600,
		},
	}

	ch := &mockChannel{name: "mock"}
	d, err := New(cfg, WithCollector(coll), WithDispatcher(notifier.NewDispatcher(ch)))
	if err != nil {
		t.Fatalf("failed to create daemon: %v", err)
	}
	// Long interval so only the initial startup step runs before cancel
	d.interval = time.Hour

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- d.Run(ctx) }()

	time.Sleep(25 * time.Millisecond)
	cancel()
	if err := <-done; err != nil {
		t.Fatalf("unexpected Run error: %v", err)
	}

	if got := coll.calls.Load(); got != 1 {
		t.Errorf("expected exactly 1 Collect() call on startup (reused by startup notification), got %d", got)
	}
	if len(ch.alerts) != 1 || !strings.Contains(ch.alerts[0].Message, "CPU: 12.0%") {
		t.Errorf("expected startup notification with reused metrics, got %+v", ch.alerts)
	}
}

type panickingCollector struct{}

func (panickingCollector) Collect() (*models.SystemMetrics, error) {
	panic("simulated collector panic")
}

func TestDaemonStepPanicRecovery(t *testing.T) {
	cfg := config.DefaultConfig()
	d, err := New(cfg, WithCollector(panickingCollector{}))
	if err != nil {
		t.Fatalf("failed to create daemon: %v", err)
	}

	// Must recover cleanly instead of crashing the process
	if err := d.Step(context.Background()); err != nil {
		t.Fatalf("unexpected error after panic recovery: %v", err)
	}
}

type flakyChannel struct {
	name   string
	fail   bool
	alerts []*models.Alert
}

func (f *flakyChannel) Name() string { return f.name }
func (f *flakyChannel) Send(a *models.Alert) error {
	if f.fail {
		return errors.New("network down")
	}
	f.alerts = append(f.alerts, a)
	return nil
}

func TestDaemonResetsCooldownWhenAllChannelsFail(t *testing.T) {
	cfg := config.DefaultConfig()
	cfg.CPU.Spike.Enabled = true
	cfg.CPU.Spike.ThresholdPercent = 80.0
	cfg.CPU.Spike.SustainedSeconds = 1
	cfg.CPU.Spike.CooldownMinutes = 30

	coll := &mockCollector{
		metrics: &models.SystemMetrics{
			Timestamp:     time.Now(),
			CPUPercent:    95.0,
			MemoryPercent: 30.0,
			DiskPercent:   40.0,
		},
	}

	ch := &flakyChannel{name: "flaky", fail: true}
	d, err := New(cfg, WithCollector(coll), WithDispatcher(notifier.NewDispatcher(ch)))
	if err != nil {
		t.Fatalf("failed to create daemon: %v", err)
	}

	// Step 1: all channels fail -> track schedules bounded retry (60s) instead of burning 30m cooldown
	_ = d.Step(context.Background())
	if len(ch.alerts) != 0 {
		t.Fatalf("expected 0 delivered alerts on failure, got %d", len(ch.alerts))
	}

	// Step 2: 5s later -> throttled so prolonged outages do not thrash every tick
	ch.fail = false
	coll.metrics.Timestamp = coll.metrics.Timestamp.Add(5 * time.Second)
	_ = d.Step(context.Background())
	if len(ch.alerts) != 0 {
		t.Fatalf("expected retry to be throttled before backoff window, got %d", len(ch.alerts))
	}

	// Step 3: 60s after initial failure (well before 30m cooldown) -> alert is retried and delivered
	coll.metrics.Timestamp = coll.metrics.Timestamp.Add(55 * time.Second)
	_ = d.Step(context.Background())
	if len(ch.alerts) != 1 {
		t.Fatalf("expected alert to be retried and delivered after 60s backoff, got %d", len(ch.alerts))
	}
}

func TestDaemonShutdownNotificationDistinguishesHostShutdownAndReboot(t *testing.T) {
	tests := []struct {
		name           string
		reason         ShutdownReason
		wantTitle      string
		wantMessageSub string
	}{
		{
			name:           "normal machine shutdown",
			reason:         ShutdownReasonHostShutdown,
			wantTitle:      "[prod-server] Machine Shutting Down",
			wantMessageSub: "Host prod-server is shutting down normally",
		},
		{
			name:           "normal machine reboot",
			reason:         ShutdownReasonHostReboot,
			wantTitle:      "[prod-server] Machine Rebooting",
			wantMessageSub: "Host prod-server is rebooting normally",
		},
		{
			name:           "manual daemon stop",
			reason:         ShutdownReasonDaemonStop,
			wantTitle:      "[prod-server] Server Monitor Shutting Down",
			wantMessageSub: "Daemon received termination signal on prod-server",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cfg := config.DefaultConfig()
			cfg.Server.Name = "prod-server"
			cfg.Server.CheckIntervalSeconds = 1

			coll := &mockCollector{
				metrics: &models.SystemMetrics{
					Timestamp:     time.Now(),
					CPUPercent:    18.5,
					MemoryPercent: 42.0,
					DiskPercent:   55.0,
					UptimeSeconds: 3660,
				},
			}
			ch := &mockChannel{name: "mock"}
			d, err := New(cfg,
				WithCollector(coll),
				WithDispatcher(notifier.NewDispatcher(ch)),
				WithShutdownDetector(ShutdownReasonDetectorFunc(func(context.Context) ShutdownReason {
					return tt.reason
				})),
			)
			if err != nil {
				t.Fatalf("failed to create daemon: %v", err)
			}
			d.interval = time.Hour

			ctx, cancel := context.WithCancel(context.Background())
			done := make(chan error, 1)
			go func() { done <- d.Run(ctx) }()

			time.Sleep(25 * time.Millisecond)
			cancel()

			select {
			case err := <-done:
				if err != nil {
					t.Fatalf("expected clean exit, got: %v", err)
				}
			case <-time.After(500 * time.Millisecond):
				t.Fatalf("daemon did not terminate within timeout")
			}

			if len(ch.alerts) != 1 {
				t.Fatalf("expected 1 shutdown alert (enabled by default), got %d", len(ch.alerts))
			}
			got := ch.alerts[0]
			if got.Title != tt.wantTitle {
				t.Errorf("Title = %q, want %q", got.Title, tt.wantTitle)
			}
			if !strings.Contains(got.Message, tt.wantMessageSub) {
				t.Errorf("Message = %q, want substring %q", got.Message, tt.wantMessageSub)
			}
			if !strings.Contains(got.Message, "Uptime: 1h 1m 0s") {
				t.Errorf("expected cached metrics in shutdown message, got %q", got.Message)
			}
			if got.Level != models.AlertLevelWarning {
				t.Errorf("Level = %q, want %q", got.Level, models.AlertLevelWarning)
			}
		})
	}
}

type diskPopulatingCollector struct {
	metrics       *models.SystemMetrics
	populateCalls int
}

func (c *diskPopulatingCollector) Collect() (*models.SystemMetrics, error) {
	cp := *c.metrics
	return &cp, nil
}

func (c *diskPopulatingCollector) PopulateAllDisks(_ context.Context, m *models.SystemMetrics) {
	c.populateCalls++
	m.Disks = []models.DiskUsage{
		{
			MountPoint:     "/volume2",
			TotalBytes:     8 * 1024 * 1024 * 1024 * 1024,
			UsedBytes:      2 * 1024 * 1024 * 1024 * 1024,
			AvailableBytes: 6 * 1024 * 1024 * 1024 * 1024,
			UsedPercent:    25.0,
		},
		{
			MountPoint:     "/",
			TotalBytes:     100 * 1024 * 1024 * 1024,
			UsedBytes:      40 * 1024 * 1024 * 1024,
			AvailableBytes: 60 * 1024 * 1024 * 1024,
			UsedPercent:    40.0,
		},
	}
}

func TestDaemonPopulatesAllDisksOnlyWhenDigestIsDue(t *testing.T) {
	cfg := config.DefaultConfig()
	cfg.Server.Name = "arca"
	cfg.Digest.Enabled = true
	cfg.Digest.IntervalHours = 24
	cfg.Alerting.NotifyOnStartup = false
	cfg.Alerting.NotifyOnShutdown = false

	coll := &diskPopulatingCollector{
		metrics: &models.SystemMetrics{
			Timestamp:          time.Now(),
			CPUPercent:         10.0,
			MemoryPercent:      30.0,
			DiskPercent:        25.0,
			DiskMountPoint:     "/volume2",
			DiskTotalBytes:     8 * 1024 * 1024 * 1024 * 1024,
			DiskUsedBytes:      2 * 1024 * 1024 * 1024 * 1024,
			DiskAvailableBytes: 6 * 1024 * 1024 * 1024 * 1024,
			UptimeSeconds:      3600,
		},
	}
	ch := &mockChannel{name: "mock"}
	dig := digest.New("arca", 24*time.Hour)
	dig.SetLastTick(time.Now()) // Not due yet

	d, err := New(cfg,
		WithCollector(coll),
		WithDigest(dig),
		WithDispatcher(notifier.NewDispatcher(ch)),
	)
	if err != nil {
		t.Fatalf("failed to create daemon: %v", err)
	}

	// Non-digest tick: must NOT enumerate all disks.
	if err := d.Step(context.Background()); err != nil {
		t.Fatalf("Step failed: %v", err)
	}
	if coll.populateCalls != 0 {
		t.Fatalf("expected 0 PopulateAllDisks calls when digest is not due, got %d", coll.populateCalls)
	}

	// Reset digest so it is due: must populate all disks once and include them in digest.
	dig.Reset()
	if err := d.Step(context.Background()); err != nil {
		t.Fatalf("Step failed: %v", err)
	}
	if coll.populateCalls != 1 {
		t.Fatalf("expected 1 PopulateAllDisks call when digest is due, got %d", coll.populateCalls)
	}
	if len(ch.alerts) != 1 || !strings.Contains(ch.alerts[0].Message, "/: 40.0%") {
		t.Fatalf("expected digest alert to include secondary mount, got: %+v", ch.alerts)
	}
	if cached := d.getLastMetrics(); cached != nil && len(cached.Disks) != 0 {
		t.Errorf("digest disk population must not mutate cached lastMetrics in place, got %+v", cached.Disks)
	}
}

type purgeablePopulatingCollector struct {
	metrics        *models.SystemMetrics
	purgeableBytes uint64
	purgeableCalls int
}

func (c *purgeablePopulatingCollector) Collect() (*models.SystemMetrics, error) {
	cp := *c.metrics
	return &cp, nil
}

func (c *purgeablePopulatingCollector) PopulatePrimaryPurgeable(_ context.Context, m *models.SystemMetrics) {
	c.purgeableCalls++
	m.DiskPurgeableBytes = new(c.purgeableBytes)
}

func TestDaemonPopulatesPurgeableOnlyOnEmittedDiskAlerts(t *testing.T) {
	cfg := config.DefaultConfig()
	cfg.Server.Name = "axis"
	cfg.CPU.Spike.Enabled = false
	cfg.CPU.PlungeDrop.Enabled = false
	cfg.CPU.FloorDrop.Enabled = false
	cfg.Health.Memory.Enabled = false
	cfg.Health.Temperature.Enabled = false
	cfg.Health.Disk.Enabled = true
	cfg.Health.Disk.ThresholdPercent = 85.0
	cfg.Health.Disk.MountPoint = "/"
	cfg.Health.Disk.CooldownMinutes = 60
	cfg.Alerting.NotifyOnRecovery = true
	cfg.Alerting.NotifyOnStartup = false
	cfg.Alerting.NotifyOnShutdown = false
	cfg.Digest.Enabled = false

	coll := &purgeablePopulatingCollector{
		purgeableBytes: 25 << 30,
		metrics: &models.SystemMetrics{
			Timestamp:          time.Now(),
			DiskMountPoint:     "/",
			DiskPercent:        70.0,
			DiskTotalBytes:     100 << 30,
			DiskUsedBytes:      70 << 30,
			DiskAvailableBytes: 30 << 30,
		},
	}
	ch := &mockChannel{name: "mock"}
	d, err := New(cfg, WithCollector(coll), WithDispatcher(notifier.NewDispatcher(ch)))
	if err != nil {
		t.Fatalf("failed to create daemon: %v", err)
	}

	// Normal tick below threshold: must NOT probe purgeable space.
	if err := d.Step(context.Background()); err != nil {
		t.Fatalf("Step failed: %v", err)
	}
	if coll.purgeableCalls != 0 {
		t.Fatalf("expected 0 purgeable probes on healthy tick, got %d", coll.purgeableCalls)
	}

	// First disk breach tick: emits CRITICAL alert and probes purgeable once.
	coll.metrics.Timestamp = coll.metrics.Timestamp.Add(5 * time.Second)
	coll.metrics.DiskPercent = 90.0
	if err := d.Step(context.Background()); err != nil {
		t.Fatalf("Step failed: %v", err)
	}
	if coll.purgeableCalls != 1 || len(ch.alerts) != 1 {
		t.Fatalf("expected 1 probe and 1 alert, got calls=%d alerts=%d", coll.purgeableCalls, len(ch.alerts))
	}
	if ch.alerts[0].Purgeable == nil || ch.alerts[0].Purgeable.Bytes != 25<<30 || ch.alerts[0].Purgeable.MountPoint != "/" {
		t.Fatalf("missing purgeable context on emitted disk alert: %+v", ch.alerts[0])
	}

	// Second breach tick inside cooldown: alert suppressed, so must NOT probe again.
	coll.metrics.Timestamp = coll.metrics.Timestamp.Add(5 * time.Second)
	if err := d.Step(context.Background()); err != nil {
		t.Fatalf("Step failed: %v", err)
	}
	if coll.purgeableCalls != 1 || len(ch.alerts) != 1 {
		t.Fatalf("suppressed cooldown tick should not probe purgeable: calls=%d alerts=%d", coll.purgeableCalls, len(ch.alerts))
	}

	// Recovery tick: emits RESOLVED alert and probes purgeable once more.
	coll.metrics.Timestamp = coll.metrics.Timestamp.Add(5 * time.Second)
	coll.metrics.DiskPercent = 75.0
	coll.purgeableBytes = 5 << 30
	if err := d.Step(context.Background()); err != nil {
		t.Fatalf("Step failed: %v", err)
	}
	if coll.purgeableCalls != 2 || len(ch.alerts) != 2 {
		t.Fatalf("expected 2 probes and 2 alerts on recovery, got calls=%d alerts=%d", coll.purgeableCalls, len(ch.alerts))
	}
	if ch.alerts[1].Level != models.AlertLevelResolved || ch.alerts[1].Purgeable == nil || ch.alerts[1].Purgeable.Bytes != 5<<30 {
		t.Fatalf("missing purgeable context on disk recovery alert: %+v", ch.alerts[1])
	}
}
