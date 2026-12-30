package diskpurge

import (
	"context"
	"errors"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/jaewoook/server-monitor/internal/config"
)

func basePurgeConfig() *config.Config {
	cfg := config.DefaultConfig()
	cfg.Server.Name = "axis"
	cfg.Health.Disk.MountPoint = "/"
	cfg.Health.Disk.Purge = config.DiskPurgeConfig{
		Enabled:         true,
		Command:         []string{"/usr/bin/tmutil", "thinlocalsnapshots", "/System/Volumes/Data", "100000000000", "4"},
		TimeoutSeconds:  60,
		CooldownMinutes: 5,
	}
	return cfg
}

func TestRunnerNotConfigured(t *testing.T) {
	t.Run("disabled by default", func(t *testing.T) {
		cfg := config.DefaultConfig()
		cfg.Server.Name = "axis"
		r := NewRunner(cfg)
		if r.Enabled() {
			t.Fatal("expected Enabled() to be false by default")
		}
		res := r.Run(context.Background())
		if res.Status != StatusNotConfigured || res.Hostname != "axis" {
			t.Fatalf("unexpected result: %+v", res)
		}
	})

	t.Run("enabled without command", func(t *testing.T) {
		cfg := basePurgeConfig()
		cfg.Health.Disk.Purge.Command = nil
		r := NewRunner(cfg)
		if r.Enabled() {
			t.Fatal("expected Enabled() to be false when command is empty")
		}
		res := r.Run(context.Background())
		if res.Status != StatusNotConfigured {
			t.Fatalf("status = %q, want %q", res.Status, StatusNotConfigured)
		}
	})

	t.Run("enabled with blank executable", func(t *testing.T) {
		cfg := basePurgeConfig()
		cfg.Health.Disk.Purge.Command = []string{"   "}
		r := NewRunner(cfg)
		if r.Enabled() {
			t.Fatal("expected Enabled() to be false for blank executable")
		}
		res := r.Run(context.Background())
		if res.Status != StatusNotConfigured {
			t.Fatalf("status = %q, want %q", res.Status, StatusNotConfigured)
		}
	})
}

func TestRunnerSuccessComputesFreedSpace(t *testing.T) {
	const gib = uint64(1024 * 1024 * 1024)
	now := time.Date(2026, 12, 30, 2, 0, 0, 0, time.UTC)
	calls := 0
	var gotArgv []string

	r := NewRunner(basePurgeConfig(),
		WithClock(func() time.Time { return now }),
		WithDiskUsage(func(_ context.Context, mp string) (*DiskSnapshot, error) {
			calls++
			if mp != "/" {
				t.Errorf("mountPoint = %q, want /", mp)
			}
			if calls == 1 {
				return &DiskSnapshot{
					MountPoint:     "/",
					TotalBytes:     228 * gib,
					UsedBytes:      206 * gib,
					AvailableBytes: 22 * gib,
					UsedPercent:    90.35,
				}, nil
			}
			return &DiskSnapshot{
				MountPoint:     "/",
				TotalBytes:     228 * gib,
				UsedBytes:      170 * gib,
				AvailableBytes: 58 * gib,
				UsedPercent:    74.56,
			}, nil
		}),
		WithCommandExec(func(_ context.Context, argv []string) (string, int, error) {
			gotArgv = argv
			now = now.Add(1500 * time.Millisecond)
			return "Thinned local snapshots:\ncom.apple.TimeMachine.2026-12-22-160108.local\n", 0, nil
		}),
	)

	res := r.Run(context.Background())
	if res.Status != StatusOK {
		t.Fatalf("status = %q, want %q (msg=%q)", res.Status, StatusOK, res.Message)
	}
	if res.ExitCode == nil || *res.ExitCode != 0 {
		t.Errorf("exit code = %v, want 0", res.ExitCode)
	}
	if res.DurationMs != 1500 {
		t.Errorf("duration_ms = %d, want 1500", res.DurationMs)
	}
	if res.FreedBytes != int64(36*gib) {
		t.Errorf("freed_bytes = %d, want %d", res.FreedBytes, int64(36*gib))
	}
	if res.Before == nil || res.After == nil {
		t.Fatalf("expected before/after snapshots, got before=%v after=%v", res.Before, res.After)
	}
	if len(gotArgv) != 5 || gotArgv[0] != "/usr/bin/tmutil" {
		t.Errorf("unexpected argv: %v", gotArgv)
	}
	if !strings.Contains(res.Output, "Thinned local snapshots") {
		t.Errorf("output = %q", res.Output)
	}
}

func TestRunnerCooldownAndExpiry(t *testing.T) {
	now := time.Date(2026, 12, 30, 2, 0, 0, 0, time.UTC)
	execCalls := 0

	r := NewRunner(basePurgeConfig(),
		WithClock(func() time.Time { return now }),
		WithDiskUsage(func(context.Context, string) (*DiskSnapshot, error) {
			return &DiskSnapshot{MountPoint: "/", TotalBytes: 100, UsedBytes: 50, AvailableBytes: 50, UsedPercent: 50}, nil
		}),
		WithCommandExec(func(context.Context, []string) (string, int, error) {
			execCalls++
			return "ok", 0, nil
		}),
	)

	first := r.Run(context.Background())
	if first.Status != StatusOK {
		t.Fatalf("first status = %q, want ok", first.Status)
	}

	now = now.Add(2 * time.Minute)
	second := r.Run(context.Background())
	if second.Status != StatusCooldown {
		t.Fatalf("second status = %q, want cooldown", second.Status)
	}
	if second.CooldownRemainingSecs != 180 {
		t.Errorf("remaining = %d, want 180", second.CooldownRemainingSecs)
	}
	if execCalls != 1 {
		t.Errorf("command executed during cooldown: calls=%d", execCalls)
	}

	now = now.Add(3 * time.Minute)
	third := r.Run(context.Background())
	if third.Status != StatusOK {
		t.Fatalf("third status = %q, want ok after cooldown", third.Status)
	}
	if execCalls != 2 {
		t.Errorf("execCalls = %d, want 2", execCalls)
	}
}

func TestRunnerZeroCooldownAllowsImmediateRerun(t *testing.T) {
	cfg := basePurgeConfig()
	cfg.Health.Disk.Purge.CooldownMinutes = 0
	execCalls := 0

	r := NewRunner(cfg,
		WithDiskUsage(func(context.Context, string) (*DiskSnapshot, error) {
			return &DiskSnapshot{MountPoint: "/", TotalBytes: 100, UsedBytes: 50, AvailableBytes: 50, UsedPercent: 50}, nil
		}),
		WithCommandExec(func(context.Context, []string) (string, int, error) {
			execCalls++
			return "ok", 0, nil
		}),
	)

	if res := r.Run(context.Background()); res.Status != StatusOK {
		t.Fatalf("first status = %q", res.Status)
	}
	if res := r.Run(context.Background()); res.Status != StatusOK {
		t.Fatalf("second status = %q, want ok with zero cooldown", res.Status)
	}
	if execCalls != 2 {
		t.Errorf("execCalls = %d, want 2", execCalls)
	}
}

func TestRunnerConcurrentExecutionReturnsBusy(t *testing.T) {
	entered := make(chan struct{})
	release := make(chan struct{})

	r := NewRunner(basePurgeConfig(),
		WithDiskUsage(func(context.Context, string) (*DiskSnapshot, error) {
			return &DiskSnapshot{MountPoint: "/", TotalBytes: 100, UsedBytes: 50, AvailableBytes: 50, UsedPercent: 50}, nil
		}),
		WithCommandExec(func(context.Context, []string) (string, int, error) {
			close(entered)
			<-release
			return "done", 0, nil
		}),
	)

	var wg sync.WaitGroup
	var first Result
	wg.Add(1)
	go func() {
		defer wg.Done()
		first = r.Run(context.Background())
	}()

	<-entered
	second := r.Run(context.Background())
	if second.Status != StatusBusy {
		t.Fatalf("concurrent status = %q, want %q", second.Status, StatusBusy)
	}

	close(release)
	wg.Wait()
	if first.Status != StatusOK {
		t.Fatalf("first status = %q, want ok", first.Status)
	}
}

func TestRunnerFailureAndTimeout(t *testing.T) {
	t.Run("non-zero exit code still reports before/after", func(t *testing.T) {
		r := NewRunner(basePurgeConfig(),
			WithDiskUsage(func(context.Context, string) (*DiskSnapshot, error) {
				return &DiskSnapshot{MountPoint: "/", TotalBytes: 1000, UsedBytes: 900, AvailableBytes: 100, UsedPercent: 90}, nil
			}),
			WithCommandExec(func(context.Context, []string) (string, int, error) {
				return "permission denied", 2, errors.New("exit status 2")
			}),
		)
		res := r.Run(context.Background())
		if res.Status != StatusFailed {
			t.Fatalf("status = %q, want failed", res.Status)
		}
		if res.ExitCode == nil || *res.ExitCode != 2 {
			t.Errorf("exit code = %v, want 2", res.ExitCode)
		}
		if !strings.Contains(res.Message, "code 2") {
			t.Errorf("message = %q", res.Message)
		}
		if res.Before == nil || res.After == nil {
			t.Error("expected before and after snapshots on failure")
		}
	})

	t.Run("command timeout", func(t *testing.T) {
		cfg := basePurgeConfig()
		cfg.Health.Disk.Purge.TimeoutSeconds = 1
		r := NewRunner(cfg,
			WithDiskUsage(func(context.Context, string) (*DiskSnapshot, error) {
				return &DiskSnapshot{MountPoint: "/", TotalBytes: 1000, UsedBytes: 900, AvailableBytes: 100, UsedPercent: 90}, nil
			}),
			WithCommandExec(func(ctx context.Context, _ []string) (string, int, error) {
				<-ctx.Done()
				return "", -1, ctx.Err()
			}),
		)
		r.timeout = 20 * time.Millisecond
		res := r.Run(context.Background())
		if res.Status != StatusFailed || !strings.Contains(res.Message, "timed out") {
			t.Fatalf("expected timeout failure, got %+v", res)
		}
	})
}

func TestDefaultCommandExecAndOutputTruncation(t *testing.T) {
	out, code, err := defaultCommandExec(context.Background(), []string{"/bin/echo", "hello-purge"})
	if err != nil || code != 0 || strings.TrimSpace(out) != "hello-purge" {
		t.Fatalf("defaultCommandExec = (%q, %d, %v)", out, code, err)
	}

	buf := &limitedBuffer{limit: 10}
	_, _ = buf.Write([]byte("0123456789extra"))
	got := buf.String()
	if !strings.HasPrefix(got, "0123456789") || !strings.Contains(got, "truncated") {
		t.Errorf("limitedBuffer.String() = %q", got)
	}
}

func TestSignedByteDeltaHandlesDecrease(t *testing.T) {
	if got := signedByteDelta(500, 300); got != -200 {
		t.Errorf("signedByteDelta(500, 300) = %d, want -200", got)
	}
	if got := signedByteDelta(300, 500); got != 200 {
		t.Errorf("signedByteDelta(300, 500) = %d, want 200", got)
	}
}

func TestRunnerPreCanceledContextDoesNotTriggerCooldown(t *testing.T) {
	execCalls := 0
	r := NewRunner(basePurgeConfig(),
		WithDiskUsage(func(context.Context, string) (*DiskSnapshot, error) {
			return &DiskSnapshot{MountPoint: "/", TotalBytes: 100, UsedBytes: 50, AvailableBytes: 50, UsedPercent: 50}, nil
		}),
		WithCommandExec(func(context.Context, []string) (string, int, error) {
			execCalls++
			return "ok", 0, nil
		}),
	)

	canceledCtx, cancel := context.WithCancel(context.Background())
	cancel()

	res1 := r.Run(canceledCtx)
	if res1.Status != StatusFailed || !strings.Contains(res1.Message, "canceled before execution") {
		t.Fatalf("unexpected pre-canceled result: %+v", res1)
	}
	if execCalls != 0 {
		t.Fatalf("execCmd should not run for pre-canceled context, calls=%d", execCalls)
	}

	// Next valid call must not be blocked by cooldown.
	res2 := r.Run(context.Background())
	if res2.Status != StatusOK || execCalls != 1 {
		t.Fatalf("expected subsequent run to succeed without cooldown, got %+v (calls=%d)", res2, execCalls)
	}
}

func TestRunnerParentContextTimeoutDistinctFromCommandTimeout(t *testing.T) {
	cfg := basePurgeConfig()
	cfg.Health.Disk.Purge.TimeoutSeconds = 60

	r := NewRunner(cfg,
		WithDiskUsage(func(context.Context, string) (*DiskSnapshot, error) {
			return &DiskSnapshot{MountPoint: "/", TotalBytes: 100, UsedBytes: 50, AvailableBytes: 50, UsedPercent: 50}, nil
		}),
		WithCommandExec(func(ctx context.Context, _ []string) (string, int, error) {
			<-ctx.Done()
			return "", -1, ctx.Err()
		}),
	)

	parentCtx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()

	res := r.Run(parentCtx)
	if res.Status != StatusFailed {
		t.Fatalf("status = %q, want failed", res.Status)
	}
	if res.Message != "purge request timed out" {
		t.Errorf("message = %q, want %q (must not misattribute to 1m0s command timeout)", res.Message, "purge request timed out")
	}
}

func TestRunnerTrimsExecutableWhitespace(t *testing.T) {
	cfg := basePurgeConfig()
	cfg.Health.Disk.Purge.Command = []string{"  /bin/echo  ", "  kept-arg  "}
	var gotArgv []string

	r := NewRunner(cfg,
		WithDiskUsage(func(context.Context, string) (*DiskSnapshot, error) {
			return &DiskSnapshot{MountPoint: "/", TotalBytes: 100, UsedBytes: 50, AvailableBytes: 50, UsedPercent: 50}, nil
		}),
		WithCommandExec(func(_ context.Context, argv []string) (string, int, error) {
			gotArgv = argv
			return "ok", 0, nil
		}),
	)

	res := r.Run(context.Background())
	if res.Status != StatusOK {
		t.Fatalf("status = %q, want ok", res.Status)
	}
	if len(gotArgv) != 2 || gotArgv[0] != "/bin/echo" || gotArgv[1] != "  kept-arg  " {
		t.Errorf("unexpected argv: %#v", gotArgv)
	}
}

func TestLimitedBufferUTF8Truncation(t *testing.T) {
	// Each Hangul syllable is 3 bytes; limit=7 splits the 3rd rune mid-sequence.
	buf := &limitedBuffer{limit: 7}
	_, _ = buf.Write([]byte("가나다라마"))
	got := buf.String()
	if !utf8.ValidString(got) {
		t.Errorf("truncated output is not valid UTF-8: %q", got)
	}
	if !strings.HasPrefix(got, "가나") || !strings.Contains(got, "truncated") {
		t.Errorf("unexpected truncated output: %q", got)
	}
}

func TestDefaultCommandExecKillsProcessGroupOnTimeout(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("unix process group test")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 80*time.Millisecond)
	defer cancel()

	start := time.Now()
	_, _, err := defaultCommandExec(ctx, []string{"/bin/sh", "-c", "sleep 30 & wait"})
	elapsed := time.Since(start)
	if err == nil {
		t.Fatal("expected timeout error")
	}
	if elapsed > 2*time.Second {
		t.Fatalf("process group cancellation took too long (%v); grandchild likely survived", elapsed)
	}
}

func TestRunnerNormalizesMountPointWhitespace(t *testing.T) {
	cfg := basePurgeConfig()
	cfg.Health.Disk.MountPoint = "  /Volumes/Data/  "
	var seenMounts []string

	r := NewRunner(cfg,
		WithDiskUsage(func(_ context.Context, mp string) (*DiskSnapshot, error) {
			seenMounts = append(seenMounts, mp)
			return &DiskSnapshot{MountPoint: mp, TotalBytes: 100, UsedBytes: 50, AvailableBytes: 50, UsedPercent: 50}, nil
		}),
		WithCommandExec(func(context.Context, []string) (string, int, error) {
			return "ok", 0, nil
		}),
	)

	res := r.Run(context.Background())
	if res.Status != StatusOK || res.MountPoint != "/Volumes/Data" {
		t.Fatalf("unexpected result: %+v", res)
	}
	for _, mp := range seenMounts {
		if mp != "/Volumes/Data" {
			t.Errorf("unnormalized mount passed to diskUsage: %q", mp)
		}
	}
}

func TestRunnerCanceledDuringBeforeSnapshotDoesNotTriggerCooldown(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	execCalls := 0
	diskCalls := 0

	r := NewRunner(basePurgeConfig(),
		WithDiskUsage(func(_ context.Context, mp string) (*DiskSnapshot, error) {
			diskCalls++
			if diskCalls == 1 {
				cancel()
				return nil, context.Canceled
			}
			return &DiskSnapshot{MountPoint: mp, TotalBytes: 100, UsedBytes: 50, AvailableBytes: 50, UsedPercent: 50}, nil
		}),
		WithCommandExec(func(context.Context, []string) (string, int, error) {
			execCalls++
			return "ok", 0, nil
		}),
	)

	res1 := r.Run(ctx)
	if res1.Status != StatusFailed || !strings.Contains(res1.Message, "canceled before execution") {
		t.Fatalf("unexpected result on before-snapshot cancel: %+v", res1)
	}
	if execCalls != 0 {
		t.Fatalf("execCmd ran despite cancel during before snapshot: calls=%d", execCalls)
	}

	// Next valid call must not be blocked by cooldown.
	res2 := r.Run(context.Background())
	if res2.Status != StatusOK || execCalls != 1 {
		t.Fatalf("expected subsequent run to succeed without cooldown, got %+v (calls=%d)", res2, execCalls)
	}
}

func TestRunnerCanceledParentSkipsAfterSnapshot(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	diskCalls := 0

	r := NewRunner(basePurgeConfig(),
		WithDiskUsage(func(_ context.Context, mp string) (*DiskSnapshot, error) {
			diskCalls++
			return &DiskSnapshot{MountPoint: mp, TotalBytes: 100, UsedBytes: 50, AvailableBytes: 50, UsedPercent: 50}, nil
		}),
		WithCommandExec(func(cmdCtx context.Context, _ []string) (string, int, error) {
			cancel()
			<-cmdCtx.Done()
			return "", -1, cmdCtx.Err()
		}),
	)

	res := r.Run(ctx)
	if res.Status != StatusFailed || res.Message != "purge command canceled" {
		t.Fatalf("unexpected canceled result: %+v", res)
	}
	if diskCalls != 1 {
		t.Errorf("diskUsage called %d times, want 1 (skip after snapshot on parent cancel)", diskCalls)
	}
	if res.After != nil {
		t.Errorf("expected nil After snapshot on parent cancel, got %+v", res.After)
	}
}
