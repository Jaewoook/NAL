package scanner

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestDaemonScanner_InstalledUnitWithoutRuntimeState(t *testing.T) {
	home := t.TempDir()
	unit := filepath.Join(home, ".config", "systemd", "user", "security-hub-agent.service")
	if err := os.MkdirAll(filepath.Dir(unit), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(unit, []byte("[Service]\nExecStart=/usr/bin/true\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name, output, want string
	}{
		{"manager unavailable", "", "unknown"},
		{"unit not loaded", "LoadState=not-found\nActiveState=inactive\n", "stopped"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			scanner := NewDaemonScanner(t.TempDir(), &fakeRunner{handler: func(_ string, args ...string) ([]byte, error) {
				if args[0] == "show" {
					return []byte("LoadState=not-found\nActiveState=inactive\n"), nil
				}
				return []byte(tc.output), errors.New("systemctl returned an error")
			}})
			scanner.homeDir, scanner.systemRoot = home, t.TempDir()
			if got := scanner.systemdServiceStatus(context.Background(), filepath.Base(unit)); got != tc.want {
				t.Fatalf("status for installed user unit = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestDaemonScanner_LaunchdTransition(t *testing.T) {
	scanner := NewDaemonScanner(t.TempDir(), &fakeRunner{handler: func(name string, args ...string) ([]byte, error) {
		if name == "launchctl" && strings.HasPrefix(args[1], "system/") {
			return []byte("system/test = {\n\tstate = spawn scheduled\n}"), nil
		}
		return nil, errors.New("query failed")
	}})
	if got := scanner.launchdServiceStatus(context.Background(), "test"); got != "unknown" {
		t.Fatalf("status for a transitioning service = %q, want unknown", got)
	}
}

type deadlineCheckingRunner struct {
	t      *testing.T
	probes int
}

func (r *deadlineCheckingRunner) Run(ctx context.Context, name string, _ ...string) ([]byte, error) {
	if name == "launchctl" || name == "systemctl" {
		r.probes++
		deadline, ok := ctx.Deadline()
		if !ok || time.Until(deadline) > 3*time.Second {
			r.t.Error("service-manager probe has no short deadline")
		}
	}
	return nil, errors.New("query failed")
}

func TestDaemonScanner_HostServiceProbeDeadline(t *testing.T) {
	for _, goos := range []string{"darwin", "linux"} {
		t.Run(goos, func(t *testing.T) {
			runner := &deadlineCheckingRunner{t: t}
			scanner := NewDaemonScanner(t.TempDir(), runner)
			scanner.goos, scanner.homeDir, scanner.systemRoot = goos, "", t.TempDir()
			scanner.scanHostServices(context.Background())
			if runner.probes == 0 {
				t.Fatal("no service-manager probes ran")
			}
		})
	}
}

func TestDaemonScanner_LaunchdTopLevelState(t *testing.T) {
	for _, tc := range []struct{ name, detail, want string }{
		{"space-indented service", "    state = running\n", "running"},
		{"nested state only", "\tproperties = {\n\t\tstate = running\n\t}\n", "unknown"},
		{"nested state before service state", "    other = {\n        state = not running\n    }\n    state = running\n", "running"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			scanner := NewDaemonScanner(t.TempDir(), &fakeRunner{handler: func(_ string, _ ...string) ([]byte, error) {
				return []byte("system/test = {\n" + tc.detail + "}\n"), nil
			}})
			if got := scanner.launchdScopeStatus(context.Background(), "test", []string{"system"}, func() bool { return false }); got != tc.want {
				t.Fatalf("status = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestDaemonScanner_LaunchdStoppedInOnlyOneDomain(t *testing.T) {
	scanner := NewDaemonScanner(t.TempDir(), &fakeRunner{handler: func(_ string, args ...string) ([]byte, error) {
		if args[1] == "gui/501/test" {
			return []byte("gui/501/test = {\n\tstate = not running\n}"), nil
		}
		return nil, errors.New("permission denied")
	}})
	if got := scanner.launchdScopeStatus(context.Background(), "test", []string{"gui/501", "user/501"}, func() bool { return false }); got != "unknown" {
		t.Fatalf("status with a stopped service and an unverified domain = %q, want unknown", got)
	}
}

func TestDaemonScanner_LaunchdRecognizesOlderMissingServiceErrors(t *testing.T) {
	scanner := NewDaemonScanner(t.TempDir(), &fakeRunner{handler: func(_ string, _ ...string) ([]byte, error) {
		return []byte("could not find specified service\n"), errors.New("exit status 113")
	}})
	if got := scanner.launchdScopeStatus(context.Background(), "test", []string{"system"}, func() bool { return true }); got != "stopped" {
		t.Fatalf("status for an installed service with a known unloaded response = %q, want stopped", got)
	}
}
