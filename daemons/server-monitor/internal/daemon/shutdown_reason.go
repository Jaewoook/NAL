package daemon

import (
	"context"
	"os/exec"
	"runtime"
	"strings"
	"time"
)

const shutdownProbeTimeout = 1 * time.Second

// ShutdownReason describes why the daemon is exiting cleanly.
type ShutdownReason string

const (
	// ShutdownReasonDaemonStop indicates a normal daemon stop/restart or an
	// environment where host-level shutdown state cannot be confirmed.
	ShutdownReasonDaemonStop ShutdownReason = "daemon_stop"
	// ShutdownReasonHostShutdown indicates the host OS is powering off or halting.
	ShutdownReasonHostShutdown ShutdownReason = "host_shutdown"
	// ShutdownReasonHostReboot indicates the host OS is rebooting.
	ShutdownReasonHostReboot ShutdownReason = "host_reboot"
)

// ShutdownReasonDetector probes the host environment during graceful exit to
// distinguish a normal machine shutdown/reboot from a manual daemon stop.
type ShutdownReasonDetector interface {
	Detect(ctx context.Context) ShutdownReason
}

// ShutdownReasonDetectorFunc adapts a function to ShutdownReasonDetector.
type ShutdownReasonDetectorFunc func(ctx context.Context) ShutdownReason

// Detect implements ShutdownReasonDetector.
func (f ShutdownReasonDetectorFunc) Detect(ctx context.Context) ShutdownReason {
	if f == nil {
		return ShutdownReasonDaemonStop
	}
	return f(ctx)
}

type probeCommandRunner func(ctx context.Context, name string, args ...string) ([]byte, error)

type osShutdownDetector struct {
	goos         string
	run          probeCommandRunner
	probeTimeout time.Duration
}

func defaultProbeCommandRunner(ctx context.Context, name string, args ...string) ([]byte, error) {
	return exec.CommandContext(ctx, name, args...).Output()
}

func newOSShutdownDetector() *osShutdownDetector {
	return &osShutdownDetector{
		goos:         runtime.GOOS,
		run:          defaultProbeCommandRunner,
		probeTimeout: shutdownProbeTimeout,
	}
}

func (d *osShutdownDetector) Detect(ctx context.Context) ShutdownReason {
	if d == nil || d.run == nil || d.goos != "linux" {
		return ShutdownReasonDaemonStop
	}
	if ctx == nil {
		ctx = context.Background()
	}

	probeTimeout := d.probeTimeout
	if probeTimeout <= 0 {
		probeTimeout = shutdownProbeTimeout
	}
	probeCtx, cancel := context.WithTimeout(ctx, probeTimeout)
	defer cancel()

	// `systemctl is-system-running` prints "stopping" and exits with status 1
	// while systemd is shutting down or rebooting the host.
	out, _ := d.run(probeCtx, "systemctl", "is-system-running")
	if strings.TrimSpace(string(out)) != "stopping" {
		return ShutdownReasonDaemonStop
	}

	jobsOut, err := d.run(probeCtx, "systemctl", "list-jobs", "--no-legend")
	if err == nil && isSystemdRebootJob(string(jobsOut)) {
		return ShutdownReasonHostReboot
	}
	return ShutdownReasonHostShutdown
}

func isSystemdRebootJob(output string) bool {
	for _, line := range strings.Split(output, "\n") {
		fields := strings.Fields(line)
		if len(fields) < 3 {
			continue
		}
		unit, jobType := fields[1], fields[2]
		if jobType != "start" {
			continue
		}
		if unit == "reboot.target" || unit == "kexec.target" {
			return true
		}
	}
	return false
}
