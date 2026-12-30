// Package diskpurge executes operator-configured disk space reclamation commands
// with bounded concurrency, cooldown protection, execution timeouts, and
// before/after disk usage measurement.
//
// Security model:
//   - Commands are executed directly via exec.CommandContext without a shell.
//   - Only operator-controlled YAML configuration (health.disk.purge.command)
//     may define the command argv; external callers (Slack, HTTP peers) can
//     never pass arguments or override the command.
package diskpurge

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"math"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/shirou/gopsutil/v4/disk"

	"github.com/jaewoook/server-monitor/internal/config"
)

const (
	// StatusOK indicates the purge command ran and exited with code 0.
	StatusOK = "ok"
	// StatusNotConfigured indicates disk purge is disabled or has no command configured.
	StatusNotConfigured = "not_configured"
	// StatusCooldown indicates a previous purge ran too recently.
	StatusCooldown = "cooldown"
	// StatusBusy indicates another purge is currently running on this host.
	StatusBusy = "busy"
	// StatusFailed indicates the purge command failed or timed out.
	StatusFailed = "failed"

	// DefaultTimeout is the fallback execution timeout when unset.
	DefaultTimeout = 120 * time.Second
	// DefaultCooldown is the fallback cooldown between purge runs.
	DefaultCooldown = 5 * time.Minute
	// MaxOutputBytes caps combined stdout/stderr captured from the purge command.
	MaxOutputBytes = 4 * 1024

	snapshotTimeout = 5 * time.Second
	execWaitDelay   = 5 * time.Second
)

// DiskSnapshot captures disk usage for the configured mount point.
type DiskSnapshot struct {
	MountPoint     string  `json:"mount_point"`
	TotalBytes     uint64  `json:"total_bytes"`
	UsedBytes      uint64  `json:"used_bytes"`
	AvailableBytes uint64  `json:"available_bytes"`
	UsedPercent    float64 `json:"used_percent"`
}

// Result is the machine-readable outcome of a disk purge request, shared across
// local execution, the authenticated HTTP POST /purge endpoint, CLI output, and
// Slack slash-command replies.
type Result struct {
	Hostname              string        `json:"hostname"`
	Status                string        `json:"status"`
	MountPoint            string        `json:"mount_point,omitempty"`
	StartedAt             string        `json:"started_at,omitempty"`
	DurationMs            int64         `json:"duration_ms,omitempty"`
	Before                *DiskSnapshot `json:"before,omitempty"`
	After                 *DiskSnapshot `json:"after,omitempty"`
	FreedBytes            int64         `json:"freed_bytes,omitempty"`
	ExitCode              *int          `json:"exit_code,omitempty"`
	CooldownRemainingSecs int           `json:"cooldown_remaining_seconds,omitempty"`
	Message               string        `json:"message,omitempty"`
	Output                string        `json:"output,omitempty"`
}

// DiskUsageFunc collects disk usage for mountPoint.
type DiskUsageFunc func(ctx context.Context, mountPoint string) (*DiskSnapshot, error)

// CommandExecFunc runs an argv command without a shell and returns captured
// combined output, exit code, and any execution error.
type CommandExecFunc func(ctx context.Context, argv []string) (output string, exitCode int, err error)

// Option customizes Runner behavior (primarily for tests).
type Option func(*Runner)

// WithDiskUsage overrides disk usage collection.
func WithDiskUsage(fn DiskUsageFunc) Option {
	return func(r *Runner) { r.diskUsage = fn }
}

// WithCommandExec overrides external command execution.
func WithCommandExec(fn CommandExecFunc) Option {
	return func(r *Runner) { r.execCmd = fn }
}

// WithClock overrides the wall clock used for timestamps and cooldown tracking.
func WithClock(fn func() time.Time) Option {
	return func(r *Runner) { r.now = fn }
}

// Runner serializes and executes opt-in disk purge commands on a single host.
type Runner struct {
	hostname   string
	mountPoint string
	enabled    bool
	command    []string
	timeout    time.Duration
	cooldown   time.Duration

	diskUsage DiskUsageFunc
	execCmd   CommandExecFunc
	now       func() time.Time

	mu      sync.Mutex
	running bool
	lastRun time.Time
}

// NewRunner constructs a Runner from daemon configuration.
func NewRunner(cfg *config.Config, opts ...Option) *Runner {
	r := &Runner{
		hostname:   "server",
		mountPoint: "/",
		timeout:    DefaultTimeout,
		cooldown:   DefaultCooldown,
		diskUsage:  defaultDiskUsage,
		execCmd:    defaultCommandExec,
		now:        time.Now,
	}
	if cfg != nil {
		if strings.TrimSpace(cfg.Server.Name) != "" {
			r.hostname = cfg.Server.Name
		}
		if mp := strings.TrimSpace(cfg.Health.Disk.MountPoint); mp != "" {
			r.mountPoint = filepath.Clean(mp)
		}
		p := cfg.Health.Disk.Purge
		r.enabled = p.Enabled
		if len(p.Command) > 0 {
			r.command = append([]string(nil), p.Command...)
			r.command[0] = strings.TrimSpace(r.command[0])
		}
		if p.TimeoutSeconds > 0 {
			r.timeout = time.Duration(p.TimeoutSeconds) * time.Second
		}
		if p.CooldownMinutes >= 0 {
			r.cooldown = time.Duration(p.CooldownMinutes) * time.Minute
		}
	}
	for _, opt := range opts {
		opt(r)
	}
	if r.diskUsage == nil {
		r.diskUsage = defaultDiskUsage
	}
	if r.execCmd == nil {
		r.execCmd = defaultCommandExec
	}
	if r.now == nil {
		r.now = time.Now
	}
	return r
}

// Enabled reports whether disk purge is explicitly opted in and has a non-empty command.
func (r *Runner) Enabled() bool {
	if r == nil || !r.enabled || len(r.command) == 0 {
		return false
	}
	return strings.TrimSpace(r.command[0]) != ""
}

// Timeout returns the configured per-execution command timeout.
func (r *Runner) Timeout() time.Duration {
	if r == nil || r.timeout <= 0 {
		return DefaultTimeout
	}
	return r.timeout
}

// Run executes the configured disk purge command, measuring disk usage before
// and after execution. It never panics and always returns a structured Result.
func (r *Runner) Run(ctx context.Context) Result {
	if r == nil {
		return Result{
			Status:  StatusNotConfigured,
			Message: "disk purge is not configured",
		}
	}
	if ctx == nil {
		ctx = context.Background()
	}

	if !r.enabled {
		return Result{
			Hostname:   r.hostname,
			Status:     StatusNotConfigured,
			MountPoint: r.mountPoint,
			Message:    "disk purge is not enabled on this host",
		}
	}
	if len(r.command) == 0 || strings.TrimSpace(r.command[0]) == "" {
		return Result{
			Hostname:   r.hostname,
			Status:     StatusNotConfigured,
			MountPoint: r.mountPoint,
			Message:    "disk purge is enabled but no command is configured",
		}
	}
	if err := ctx.Err(); err != nil {
		msg := "purge request canceled before execution"
		if errors.Is(err, context.DeadlineExceeded) {
			msg = "purge request timed out before execution"
		}
		return Result{
			Hostname:   r.hostname,
			Status:     StatusFailed,
			MountPoint: r.mountPoint,
			Message:    msg,
		}
	}

	r.mu.Lock()
	if r.running {
		r.mu.Unlock()
		return Result{
			Hostname:   r.hostname,
			Status:     StatusBusy,
			MountPoint: r.mountPoint,
			Message:    "a disk purge is already in progress",
		}
	}
	startTime := r.now()
	if r.cooldown > 0 && !r.lastRun.IsZero() {
		elapsed := startTime.Sub(r.lastRun)
		if elapsed < r.cooldown {
			rem := r.cooldown - elapsed
			remSecs := int(math.Ceil(rem.Seconds()))
			if remSecs < 1 {
				remSecs = 1
			}
			r.mu.Unlock()
			return Result{
				Hostname:              r.hostname,
				Status:                StatusCooldown,
				MountPoint:            r.mountPoint,
				CooldownRemainingSecs: remSecs,
				Message:               fmt.Sprintf("disk purge is in cooldown (%ds remaining)", remSecs),
			}
		}
	}
	r.running = true
	r.mu.Unlock()

	executed := false
	defer func() {
		r.mu.Lock()
		r.running = false
		if executed {
			r.lastRun = r.now()
		}
		r.mu.Unlock()
	}()

	res := Result{
		Hostname:   r.hostname,
		MountPoint: r.mountPoint,
		StartedAt:  startTime.UTC().Format(time.RFC3339),
	}

	beforeCtx, beforeCancel := context.WithTimeout(ctx, snapshotTimeout)
	before, beforeErr := r.diskUsage(beforeCtx, r.mountPoint)
	beforeCancel()
	if beforeErr == nil && before != nil {
		res.Before = before
	}

	if err := ctx.Err(); err != nil {
		res.Status = StatusFailed
		if errors.Is(err, context.DeadlineExceeded) {
			res.Message = "purge request timed out before execution"
		} else {
			res.Message = "purge request canceled before execution"
		}
		return res
	}

	executed = true
	cmdCtx, cmdCancel := context.WithTimeout(ctx, r.timeout)
	output, exitCode, execErr := r.execCmd(cmdCtx, append([]string(nil), r.command...))
	parentErr := ctx.Err()
	cmdTimedOut := errors.Is(cmdCtx.Err(), context.DeadlineExceeded) && parentErr == nil
	cmdCancel()

	res.DurationMs = r.now().Sub(startTime).Milliseconds()
	if res.DurationMs < 0 {
		res.DurationMs = 0
	}
	res.Output = strings.TrimSpace(output)

	// Measure post-purge disk usage with a fresh bounded context so a timed-out
	// command still reports the resulting filesystem state. Skip when the caller
	// explicitly canceled (e.g. daemon shutdown) so shutdown is never delayed.
	if !errors.Is(parentErr, context.Canceled) {
		afterCtx, afterCancel := context.WithTimeout(context.Background(), snapshotTimeout)
		after, afterErr := r.diskUsage(afterCtx, r.mountPoint)
		afterCancel()
		if afterErr == nil && after != nil {
			res.After = after
		}
		if res.Before != nil && res.After != nil {
			res.FreedBytes = signedByteDelta(res.Before.AvailableBytes, res.After.AvailableBytes)
		}
	}

	if execErr != nil {
		res.Status = StatusFailed
		if exitCode >= 0 {
			code := exitCode
			res.ExitCode = &code
		}
		switch {
		case cmdTimedOut:
			res.Message = fmt.Sprintf("purge command timed out after %s", r.timeout)
		case errors.Is(parentErr, context.DeadlineExceeded):
			res.Message = "purge request timed out"
		case errors.Is(parentErr, context.Canceled):
			res.Message = "purge command canceled"
		case exitCode > 0:
			res.Message = fmt.Sprintf("purge command exited with code %d", exitCode)
		default:
			res.Message = fmt.Sprintf("purge command failed: %v", execErr)
		}
		return res
	}

	code := 0
	res.ExitCode = &code
	res.Status = StatusOK
	return res
}

func signedByteDelta(before, after uint64) int64 {
	if after >= before {
		diff := after - before
		if diff > math.MaxInt64 {
			return math.MaxInt64
		}
		return int64(diff)
	}
	diff := before - after
	if diff > math.MaxInt64 {
		return math.MinInt64
	}
	return -int64(diff)
}

func defaultDiskUsage(ctx context.Context, mountPoint string) (*DiskSnapshot, error) {
	u, err := disk.UsageWithContext(ctx, mountPoint)
	if err != nil {
		return nil, err
	}
	if u == nil || u.Total == 0 || math.IsNaN(u.UsedPercent) || math.IsInf(u.UsedPercent, 0) {
		return nil, fmt.Errorf("invalid disk usage reading for %q", mountPoint)
	}
	return &DiskSnapshot{
		MountPoint:     mountPoint,
		TotalBytes:     u.Total,
		UsedBytes:      u.Used,
		AvailableBytes: u.Free,
		UsedPercent:    u.UsedPercent,
	}, nil
}

func defaultCommandExec(ctx context.Context, argv []string) (string, int, error) {
	if len(argv) == 0 || strings.TrimSpace(argv[0]) == "" {
		return "", -1, errors.New("empty command")
	}
	cmd := exec.CommandContext(ctx, argv[0], argv[1:]...)
	cleanup := configureProcessGroup(cmd)
	defer cleanup()
	cmd.WaitDelay = execWaitDelay

	buf := &limitedBuffer{limit: MaxOutputBytes}
	cmd.Stdout = buf
	cmd.Stderr = buf

	err := cmd.Run()
	out := buf.String()
	if err == nil {
		return out, 0, nil
	}
	var exitErr *exec.ExitError
	if errors.As(err, &exitErr) {
		return out, exitErr.ExitCode(), err
	}
	return out, -1, err
}

// limitedBuffer captures up to limit bytes and notes truncation without
// returning write errors to the subprocess.
type limitedBuffer struct {
	mu        sync.Mutex
	buf       bytes.Buffer
	limit     int
	truncated bool
}

func (b *limitedBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	rem := b.limit - b.buf.Len()
	if rem > 0 {
		if len(p) > rem {
			_, _ = b.buf.Write(p[:rem])
			b.truncated = true
		} else {
			_, _ = b.buf.Write(p)
		}
	} else if len(p) > 0 {
		b.truncated = true
	}
	return len(p), nil
}

func (b *limitedBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	raw := b.buf.Bytes()
	if b.truncated {
		raw = trimIncompleteUTF8Tail(raw)
		return strings.TrimRight(string(raw), "\r\n") + "\n... (output truncated)"
	}
	return string(raw)
}

// trimIncompleteUTF8Tail drops any partial multi-byte UTF-8 sequence split by a
// byte-bounded truncation so captured output remains valid UTF-8.
func trimIncompleteUTF8Tail(p []byte) []byte {
	for len(p) > 0 && !utf8.Valid(p) {
		r, size := utf8.DecodeLastRune(p)
		if r != utf8.RuneError || size != 1 {
			break
		}
		p = p[:len(p)-1]
	}
	return p
}
