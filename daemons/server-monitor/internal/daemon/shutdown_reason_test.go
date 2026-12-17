package daemon

import (
	"context"
	"errors"
	"testing"
)

func TestOSShutdownDetectorLinux(t *testing.T) {
	tests := []struct {
		name     string
		stateOut string
		stateErr error
		jobsOut  string
		jobsErr  error
		want     ShutdownReason
	}{
		{
			name:     "systemd stopping with poweroff target",
			stateOut: "stopping\n",
			stateErr: errors.New("exit status 1"),
			jobsOut:  "42 poweroff.target start waiting\n43 server-monitor.service stop running\n",
			want:     ShutdownReasonHostShutdown,
		},
		{
			name:     "systemd stopping with halt target",
			stateOut: "stopping\n",
			stateErr: errors.New("exit status 1"),
			jobsOut:  "12 halt.target start waiting\n",
			want:     ShutdownReasonHostShutdown,
		},
		{
			name:     "systemd stopping with reboot target",
			stateOut: "stopping\n",
			stateErr: errors.New("exit status 1"),
			jobsOut:  "99 reboot.target start waiting\n100 server-monitor.service stop running\n",
			want:     ShutdownReasonHostReboot,
		},
		{
			name:     "systemd stopping with kexec target",
			stateOut: "stopping\n",
			stateErr: errors.New("exit status 1"),
			jobsOut:  "77 kexec.target start waiting\n",
			want:     ShutdownReasonHostReboot,
		},
		{
			name:     "systemd stopping but list-jobs fails defaults to host shutdown",
			stateOut: "stopping\n",
			stateErr: errors.New("exit status 1"),
			jobsErr:  errors.New("bus unavailable"),
			want:     ShutdownReasonHostShutdown,
		},
		{
			name:     "systemd running indicates manual daemon stop",
			stateOut: "running\n",
			want:     ShutdownReasonDaemonStop,
		},
		{
			name:     "systemd degraded indicates manual daemon stop",
			stateOut: "degraded\n",
			stateErr: errors.New("exit status 1"),
			want:     ShutdownReasonDaemonStop,
		},
		{
			name:     "systemctl unavailable falls back to daemon stop",
			stateErr: errors.New("executable file not found"),
			want:     ShutdownReasonDaemonStop,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			det := &osShutdownDetector{
				goos: "linux",
				run: func(_ context.Context, name string, args ...string) ([]byte, error) {
					if name != "systemctl" || len(args) == 0 {
						t.Fatalf("unexpected probe command: %s %v", name, args)
					}
					switch args[0] {
					case "is-system-running":
						return []byte(tt.stateOut), tt.stateErr
					case "list-jobs":
						return []byte(tt.jobsOut), tt.jobsErr
					default:
						t.Fatalf("unexpected systemctl subcommand: %v", args)
						return nil, nil
					}
				},
			}

			got := det.Detect(context.Background())
			if got != tt.want {
				t.Errorf("Detect() = %q, want %q", got, tt.want)
			}
		})
	}
}

func TestOSShutdownDetectorDarwinDoesNotInvokeSystemctl(t *testing.T) {
	called := false
	det := &osShutdownDetector{
		goos: "darwin",
		run: func(_ context.Context, name string, args ...string) ([]byte, error) {
			called = true
			return nil, nil
		},
	}

	got := det.Detect(context.Background())
	if got != ShutdownReasonDaemonStop {
		t.Errorf("Detect() on darwin = %q, want %q", got, ShutdownReasonDaemonStop)
	}
	if called {
		t.Errorf("expected darwin detector not to invoke systemctl")
	}
}

func TestShutdownReasonDetectorFunc(t *testing.T) {
	var nilFn ShutdownReasonDetectorFunc
	if got := nilFn.Detect(context.Background()); got != ShutdownReasonDaemonStop {
		t.Errorf("nil func Detect() = %q, want %q", got, ShutdownReasonDaemonStop)
	}

	fn := ShutdownReasonDetectorFunc(func(context.Context) ShutdownReason {
		return ShutdownReasonHostShutdown
	})
	if got := fn.Detect(context.Background()); got != ShutdownReasonHostShutdown {
		t.Errorf("func Detect() = %q, want %q", got, ShutdownReasonHostShutdown)
	}
}
