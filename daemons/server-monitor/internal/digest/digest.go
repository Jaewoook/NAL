package digest

import (
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/jaewoook/server-monitor/internal/models"
	"github.com/jaewoook/server-monitor/internal/version"
)

// Engine generates periodic aliveness health summary alerts.
type Engine struct {
	mu       sync.Mutex
	hostname string
	interval time.Duration
	lastTick time.Time
}

// New creates a new digest Engine with the specified hostname and interval.
func New(hostname string, interval time.Duration) *Engine {
	if interval <= 0 {
		interval = 24 * time.Hour
	}
	return &Engine{
		hostname: hostname,
		interval: interval,
	}
}

// Hostname returns the engine's configured hostname.
func (e *Engine) Hostname() string {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.hostname
}

// Interval returns the engine's digest interval.
func (e *Engine) Interval() time.Duration {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.interval
}

// LastTick returns the timestamp of the last generated digest.
func (e *Engine) LastTick() time.Time {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.lastTick
}

// SetLastTick sets the last digest timestamp (e.g. to suppress startup digest).
func (e *Engine) SetLastTick(t time.Time) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.lastTick = t
}

// Reset clears the last tick timestamp.
func (e *Engine) Reset() {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.lastTick = time.Time{}
}

// FormatUptime formats seconds into a human-readable duration string.
func FormatUptime(seconds uint64) string {
	return models.FormatUptime(seconds)
}

// BuildDigest formats a clean health summary Alert without updating internal tick state.
func (e *Engine) BuildDigest(now time.Time, m *models.SystemMetrics) (*models.Alert, error) {
	if m == nil {
		return nil, errors.New("metrics cannot be nil")
	}
	if now.IsZero() {
		now = time.Now()
	}

	e.mu.Lock()
	hostname := e.hostname
	e.mu.Unlock()

	tempLines := ""
	if m.HasCPUTemp {
		tempLines += fmt.Sprintf("• CPU Temp: %.1f°C\n", m.CPUTempCelsius)
	}
	if m.HasGPUTemp {
		tempLines += fmt.Sprintf("• GPU Temp: %.1f°C\n", m.GPUTempCelsius)
	}

	diskLines := formatDigestDiskLines(m)

	msg := fmt.Sprintf(
		"Periodic System Health Digest\n"+
			"• Version: %s\n"+
			"• CPU: %.1f%%\n"+
			"%s"+
			"• Memory: %.1f%%\n"+
			"%s"+
			"• Load Averages: %.2f (1m), %.2f (5m), %.2f (15m)\n"+
			"• Uptime: %s\n"+
			"• Status: All systems operational",
		version.Current(),
		m.CPUPercent,
		tempLines,
		m.MemoryPercent,
		diskLines,
		m.Load1,
		m.Load5,
		m.Load15,
		FormatUptime(m.UptimeSeconds),
	)

	alert := &models.Alert{
		Title:        "System Health Digest",
		Message:      msg,
		Level:        models.AlertLevelInfo,
		MetricName:   "System",
		CurrentValue: m.CPUPercent,
		Timestamp:    now,
		Hostname:     hostname,
		TopProcesses: m.TopProcesses,
	}

	return alert, nil
}

// IsDue reports whether the digest interval has elapsed at now without
// advancing lastTick. Callers can use this to lazily collect expensive
// diagnostics (such as multi-mount disk scans) only when a digest will emit.
func (e *Engine) IsDue(now time.Time) bool {
	if now.IsZero() {
		now = time.Now()
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.lastTick.IsZero() || now.Sub(e.lastTick) >= e.interval
}

// Tick evaluates whether the digest interval has elapsed.
// If elapsed (or on first tick), it updates lastTick and returns the formatted Alert.
// If before the interval, it returns (nil, nil).
func (e *Engine) Tick(now time.Time, m *models.SystemMetrics) (*models.Alert, error) {
	if m == nil {
		return nil, errors.New("metrics cannot be nil")
	}
	if now.IsZero() {
		now = time.Now()
	}

	e.mu.Lock()
	if !e.lastTick.IsZero() && now.Sub(e.lastTick) < e.interval {
		e.mu.Unlock()
		return nil, nil
	}
	e.lastTick = now
	e.mu.Unlock()

	return e.BuildDigest(now, m)
}

func formatDigestDiskLines(m *models.SystemMetrics) string {
	var sb strings.Builder
	if m.DiskFailed {
		if m.DiskMountPoint != "" {
			fmt.Fprintf(&sb, "• Disk (%s): unavailable (collection failed)\n", m.DiskMountPoint)
		} else {
			fmt.Fprintln(&sb, "• Disk: unavailable (collection failed)")
		}
		for _, d := range m.Disks {
			fmt.Fprintf(&sb, "  - %s: %.1f%% (%s / %s, %s free)\n",
				d.MountPoint, d.UsedPercent,
				models.FormatBytes(d.UsedBytes),
				models.FormatBytes(d.TotalBytes),
				models.FormatBytes(d.AvailableBytes))
		}
		return sb.String()
	}

	primaryIdx := models.PrimaryDiskIndex(m.Disks, m.DiskMountPoint, m.DiskTotalBytes)
	if m.DiskTotalBytes > 0 {
		if m.DiskMountPoint != "" {
			fmt.Fprintf(&sb, "• Disk: %.1f%% (%s: %s / %s, %s free)\n",
				m.DiskPercent, m.DiskMountPoint,
				models.FormatBytes(m.DiskUsedBytes),
				models.FormatBytes(m.DiskTotalBytes),
				models.FormatBytes(m.DiskAvailableBytes))
		} else {
			fmt.Fprintf(&sb, "• Disk: %.1f%% (%s / %s, %s free)\n",
				m.DiskPercent,
				models.FormatBytes(m.DiskUsedBytes),
				models.FormatBytes(m.DiskTotalBytes),
				models.FormatBytes(m.DiskAvailableBytes))
		}
	} else {
		fmt.Fprintf(&sb, "• Disk: %.1f%%\n", m.DiskPercent)
	}

	for i, d := range m.Disks {
		if m.DiskTotalBytes > 0 && i == primaryIdx {
			continue
		}
		if len(m.Disks) == 1 && m.DiskTotalBytes > 0 && m.DiskMountPoint == "" {
			continue
		}
		fmt.Fprintf(&sb, "  - %s: %.1f%% (%s / %s, %s free)\n",
			d.MountPoint, d.UsedPercent,
			models.FormatBytes(d.UsedBytes),
			models.FormatBytes(d.TotalBytes),
			models.FormatBytes(d.AvailableBytes))
	}
	return sb.String()
}
