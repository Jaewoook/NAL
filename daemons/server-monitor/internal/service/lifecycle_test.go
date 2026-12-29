package service

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestStatusServiceLaunchdRunning(t *testing.T) {
	tmpDir := t.TempDir()
	plistPath := filepath.Join(tmpDir, "com.servermonitor.plist")
	if err := os.WriteFile(plistPath, []byte("<plist></plist>"), 0644); err != nil {
		t.Fatal(err)
	}

	SetCommandRunner(func(name string, args ...string) ([]byte, error) {
		if name == "launchctl" && len(args) >= 2 && args[0] == "print" {
			output := `
gui/501/server-monitor = {
	state = running
	pid = 12345
	path = ` + plistPath + `
	stdout path = /tmp/server-monitor.log
	stderr path = /tmp/server-monitor.err
}
`
			return []byte(output), nil
		}
		if name == "ps" {
			output := "%CPU %MEM RSS ELAPSED\n 0.5 0.2 25600 01:23:45\n"
			return []byte(output), nil
		}
		return nil, errors.New("unexpected command")
	})
	defer SetCommandRunner(nil)

	res, err := StatusService("launchd", "server-monitor", plistPath)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	if !strings.Contains(res, "Active (running)") {
		t.Errorf("expected running state, got: %s", res)
	}
	if !strings.Contains(res, "PID:         12345") {
		t.Errorf("expected PID 12345, got: %s", res)
	}
	if !strings.Contains(res, "25.0 MB RSS") {
		t.Errorf("expected 25.0 MB RSS, got: %s", res)
	}
	if !strings.Contains(res, "01:23:45") {
		t.Errorf("expected uptime, got: %s", res)
	}
	if !strings.Contains(res, "/tmp/server-monitor.log") {
		t.Errorf("expected stdout log path, got: %s", res)
	}
}

func TestStatusServiceLaunchdStopped(t *testing.T) {
	tmpDir := t.TempDir()
	plistPath := filepath.Join(tmpDir, "com.servermonitor.plist")
	if err := os.WriteFile(plistPath, []byte("<plist></plist>"), 0644); err != nil {
		t.Fatal(err)
	}

	SetCommandRunner(func(name string, args ...string) ([]byte, error) {
		return nil, errors.New("service not found")
	})
	defer SetCommandRunner(nil)

	res, err := StatusService("launchd", "server-monitor", plistPath)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	if !strings.Contains(res, "Installed (stopped / not loaded)") {
		t.Errorf("expected stopped / not loaded state, got: %s", res)
	}
}

func TestStatusServiceLaunchdNotInstalled(t *testing.T) {
	SetCommandRunner(func(name string, args ...string) ([]byte, error) {
		return nil, errors.New("service not found")
	})
	defer SetCommandRunner(nil)

	res, err := StatusService("launchd", "server-monitor", "/non/existent/path/plist.plist")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	if !strings.Contains(res, "Not installed") {
		t.Errorf("expected not installed state, got: %s", res)
	}
}

func TestStopServiceLaunchd(t *testing.T) {
	commandsRun := []string{}

	SetCommandRunner(func(name string, args ...string) ([]byte, error) {
		commandsRun = append(commandsRun, name+" "+strings.Join(args, " "))
		if name == "launchctl" && args[0] == "print" {
			if strings.Contains(strings.Join(commandsRun, ","), "bootout") {
				return nil, errors.New("not loaded")
			}
			return []byte("state = running\npid = 9999\n"), nil
		}
		return []byte("ok"), nil
	})
	defer SetCommandRunner(nil)

	msg, err := StopService("launchd", "server-monitor", "/tmp/test.plist")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !strings.Contains(msg, "Successfully stopped server-monitor service") {
		t.Errorf("expected stop message, got: %s", msg)
	}

	bootoutFound := false
	for _, cmd := range commandsRun {
		if strings.Contains(cmd, "launchctl bootout") {
			bootoutFound = true
			break
		}
	}
	if !bootoutFound {
		t.Errorf("expected launchctl bootout command to be run, got: %v", commandsRun)
	}
}

func TestUninstallServiceLaunchd(t *testing.T) {
	tmpDir := t.TempDir()
	plistPath := filepath.Join(tmpDir, "com.servermonitor.plist")
	if err := os.WriteFile(plistPath, []byte("<plist></plist>"), 0644); err != nil {
		t.Fatal(err)
	}

	SetCommandRunner(func(name string, args ...string) ([]byte, error) {
		return []byte("ok"), nil
	})
	defer SetCommandRunner(nil)

	msg, err := UninstallService("launchd", "server-monitor", plistPath)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !strings.Contains(msg, "Successfully stopped and uninstalled server-monitor service") {
		t.Errorf("expected uninstall message, got: %s", msg)
	}

	if _, err := os.Stat(plistPath); !os.IsNotExist(err) {
		t.Errorf("expected plist file to be removed from disk")
	}
}

func TestSystemdLifecycle(t *testing.T) {
	commandsRun := []string{}
	SetCommandRunner(func(name string, args ...string) ([]byte, error) {
		for _, arg := range args {
			if arg == "--now" {
				t.Fatalf("unexpected --now flag passed to %s: %v", name, args)
			}
		}
		commandsRun = append(commandsRun, name+" "+strings.Join(args, " "))
		if name == "systemctl" && args[0] == "status" {
			return []byte("Active: active (running)"), nil
		}
		return []byte("ok"), nil
	})
	defer SetCommandRunner(nil)

	if _, err := StartService("systemd", "server-monitor", ""); err != nil {
		t.Errorf("unexpected error starting systemd: %v", err)
	}
	if _, err := StopService("systemd", "server-monitor", ""); err != nil {
		t.Errorf("unexpected error stopping systemd: %v", err)
	}
	if _, err := RestartService("systemd", "server-monitor", ""); err != nil {
		t.Errorf("unexpected error restarting systemd: %v", err)
	}
	status, err := StatusService("systemd", "server-monitor", "")
	if err != nil {
		t.Errorf("unexpected error checking status systemd: %v", err)
	}
	if !strings.Contains(status, "active (running)") {
		t.Errorf("expected status output, got: %s", status)
	}

	wantCommands := []string{
		"systemctl start server-monitor.service",
		"systemctl stop server-monitor.service",
		"systemctl restart server-monitor.service",
		"systemctl status server-monitor.service",
	}
	if len(commandsRun) != len(wantCommands) {
		t.Fatalf("unexpected systemctl calls (%d): %v", len(commandsRun), commandsRun)
	}
	for i, want := range wantCommands {
		if commandsRun[i] != want {
			t.Fatalf("command[%d] = %q, want %q (all: %v)", i, commandsRun[i], want, commandsRun)
		}
	}
}

func TestSystemdSynologyDSMDefaultUnitPathAndUninstall(t *testing.T) {
	linuxRoot := t.TempDir()
	gotLinux := defaultSystemdUnitPathForRoot(linuxRoot, "server-monitor")
	wantLinux := filepath.Join(linuxRoot, "etc", "systemd", "system", "server-monitor.service")
	if gotLinux != wantLinux {
		t.Fatalf("standard linux unit path = %q, want %q", gotLinux, wantLinux)
	}

	dsmRoot := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dsmRoot, "etc"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dsmRoot, "etc", "synoinfo.conf"), []byte("unique=\"synology_v1000_925+\"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	gotDSM := defaultSystemdUnitPathForRoot(dsmRoot, "server-monitor")
	wantDSM := filepath.Join(dsmRoot, "etc", "systemd", "system", "server-monitor.service")
	if gotDSM != wantDSM {
		t.Fatalf("Synology DSM unit path = %q, want %q", gotDSM, wantDSM)
	}

	if err := os.MkdirAll(filepath.Dir(wantDSM), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(wantDSM, []byte("[Unit]\nDescription=test\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	var uninstallCalls []string
	backend := &systemdBackend{
		run: func(name string, args ...string) ([]byte, error) {
			for _, arg := range args {
				if arg == "--now" {
					t.Fatalf("unexpected --now flag passed to %s: %v", name, args)
				}
			}
			uninstallCalls = append(uninstallCalls, name+" "+strings.Join(args, " "))
			return []byte("ok"), nil
		},
		systemRoot: dsmRoot,
	}
	msg, err := backend.Uninstall("server-monitor", "")
	if err != nil {
		t.Fatalf("Uninstall on DSM failed: %v", err)
	}
	if !strings.Contains(msg, wantDSM) {
		t.Fatalf("expected uninstall message to mention %q, got %q", wantDSM, msg)
	}
	if _, err := os.Stat(wantDSM); !os.IsNotExist(err) {
		t.Fatalf("expected DSM unit file %q to be removed", wantDSM)
	}
	wantUninstallCalls := []string{
		"systemctl stop server-monitor.service",
		"systemctl disable server-monitor.service",
		"systemctl daemon-reload",
	}
	if len(uninstallCalls) != len(wantUninstallCalls) {
		t.Fatalf("unexpected uninstall systemctl calls (%d): %v", len(uninstallCalls), uninstallCalls)
	}
	for i, want := range wantUninstallCalls {
		if uninstallCalls[i] != want {
			t.Fatalf("uninstall call[%d] = %q, want %q (all: %v)", i, uninstallCalls[i], want, uninstallCalls)
		}
	}
}

func TestQueryLaunchd_HeadlessUserFallback(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("skipping non-root user test as root")
	}

	SetCommandRunner(func(name string, args ...string) ([]byte, error) {
		if name == "launchctl" && len(args) >= 2 && args[0] == "print" {
			target := args[1]
			if strings.HasPrefix(target, "gui/") {
				return nil, errors.New("Could not find service (domain not active in headless SSH)")
			}
			if strings.HasPrefix(target, "user/") {
				output := "state = running\npid = 54321\n"
				return []byte(output), nil
			}
		}
		if name == "ps" {
			return []byte("%CPU %MEM RSS ELAPSED\n 0.1 0.1 10240 00:05:00\n"), nil
		}
		return nil, errors.New("unexpected command")
	})
	defer SetCommandRunner(nil)

	res, err := StatusService("launchd", "server-monitor", "")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !strings.Contains(res, "Active (running)") {
		t.Errorf("expected running state from user/<uid> fallback, got: %s", res)
	}
	if !strings.Contains(res, "PID:         54321") {
		t.Errorf("expected PID 54321 from user/<uid> fallback, got: %s", res)
	}
}
