package scanner

import (
	"context"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/jaewoook/security-hub/internal/models"
)

type roundTripFunc func(req *http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(req *http.Request) (*http.Response, error) {
	return f(req)
}

type fakeRunner struct {
	handler func(name string, args ...string) ([]byte, error)
}

func (f *fakeRunner) Run(ctx context.Context, name string, args ...string) ([]byte, error) {
	return f.handler(name, args...)
}

func TestBrewCasksAndDaemonSoftwareUpdate(t *testing.T) {
	runner := &fakeRunner{
		handler: func(name string, args ...string) ([]byte, error) {
			cmdLine := name + " " + strings.Join(args, " ")
			switch {
			case strings.Contains(cmdLine, "brew info --json=v2 --installed"):
				return []byte(`{
					"formulae": [],
					"casks": [
						{"token":"orbstack","version":"1.8.0","installed":"1.7.0","deprecated":false}
					]
				}`), nil
			case strings.Contains(cmdLine, "brew outdated --json=v2"):
				return []byte(`{
					"formulae": [],
					"casks": [
						{"name":"orbstack","installed_versions":["1.7.0"],"current_version":"1.8.0"}
					]
				}`), nil
			case strings.Contains(cmdLine, "ollama --version"):
				return []byte("ollama version is 0.4.1"), nil
			case strings.Contains(cmdLine, "sw_vers -productVersion"):
				return []byte("15.1\n"), nil
			case strings.Contains(cmdLine, "softwareupdate -l"):
				return []byte("Software Update found the following new or updated software:\n* Label: macOS Sequoia 15.2-24C101\n"), nil
			default:
				return nil, nil
			}
		},
	}

	bs := NewBrewScanner(runner)
	brewItems, err := bs.ScanBrew(context.Background())
	if err != nil || len(brewItems) != 1 || brewItems[0].Name != "orbstack" || !brewItems[0].Outdated {
		t.Fatalf("expected outdated cask orbstack 1.7.0->1.8.0, got err=%v items=%+v", err, brewItems)
	}

	ds := NewDaemonScanner(t.TempDir(), runner)
	dItems, err := ds.ScanDaemonsAndOS(context.Background())
	if err != nil {
		t.Fatalf("ScanDaemonsAndOS failed: %v", err)
	}
	var macOutdated bool
	for _, it := range dItems {
		if it.Name == "ollama" {
			t.Fatalf("expected ollama to be omitted from daemon list, got %+v", it)
		}
		if it.TargetType == models.TargetMacOS && it.Outdated {
			macOutdated = true
		}
	}
	if !macOutdated {
		t.Fatalf("expected macOS (15.1->15.2) marked outdated, got %+v", dItems)
	}
}

func TestDaemonScanner_ServerMonitorInstalledRunningStoppedAndNotInstalled(t *testing.T) {
	daemonsDir := t.TempDir()
	smDir := filepath.Join(daemonsDir, "server-monitor")
	if err := os.MkdirAll(smDir, 0o755); err != nil {
		t.Fatal(err)
	}
	smBin := filepath.Join(smDir, "server-monitor")
	if err := os.WriteFile(smBin, []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}

	cases := []struct {
		name              string
		statusOut         string
		versionOut        string
		versionErr        error
		wantPresent       bool
		wantVersion       string
		wantServiceStatus string
	}{
		{
			name:              "launchd running",
			statusOut:         "● server-monitor (macOS launchd)\n   State:       Active (running)\n   PID:         1234\n",
			versionOut:        "2026-11-27.16.17\n",
			wantPresent:       true,
			wantVersion:       "2026-11-27.16.17",
			wantServiceStatus: "running",
		},
		{
			name:              "systemd running",
			statusOut:         "● server-monitor.service\n   Loaded: loaded (/etc/systemd/system/server-monitor.service; enabled)\n   Active: active (running) since Fri 2026-11-27\n",
			versionOut:        "2026-11-27.16.17\n",
			wantPresent:       true,
			wantVersion:       "2026-11-27.16.17",
			wantServiceStatus: "running",
		},
		{
			name:              "launchd installed stopped",
			statusOut:         "● server-monitor (macOS launchd)\n   State:       Installed (stopped / not loaded)\n",
			versionOut:        "2026-11-27.15.00\n",
			wantPresent:       true,
			wantVersion:       "2026-11-27.15.00",
			wantServiceStatus: "stopped",
		},
		{
			name:        "launchd not installed",
			statusOut:   "● server-monitor (macOS launchd)\n   State:       Not installed\n",
			versionOut:  "2026-11-27.16.17\n",
			wantPresent: false,
		},
		{
			name:        "systemd not found",
			statusOut:   "Unit server-monitor.service could not be found.\n",
			versionOut:  "2026-11-27.16.17\n",
			wantPresent: false,
		},
		{
			name:        "generic cli error containing failed is not treated as installed",
			statusOut:   "failed to get service status: permission denied\n",
			versionOut:  "2026-11-27.16.17\n",
			wantPresent: false,
		},
		{
			name:              "legacy binary without version subcommand",
			statusOut:         "● server-monitor (macOS launchd)\n   State:       Active (running)\n",
			versionOut:        `unknown command: "version". Run 'server-monitor help' for usage.`,
			versionErr:        errors.New("exit status 1"),
			wantPresent:       true,
			wantVersion:       "unknown",
			wantServiceStatus: "running",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			runner := &fakeRunner{
				handler: func(name string, args ...string) ([]byte, error) {
					if name == smBin && len(args) == 2 && args[0] == "service" && args[1] == "status" {
						return []byte(tc.statusOut), nil
					}
					if name == smBin && len(args) == 1 && args[0] == "version" {
						return []byte(tc.versionOut), tc.versionErr
					}
					return nil, errors.New("not installed")
				},
			}
			ds := NewDaemonScanner(daemonsDir, runner)
			items, err := ds.ScanDaemonsAndOS(context.Background())
			if err != nil {
				t.Fatalf("ScanDaemonsAndOS failed: %v", err)
			}
			var found *models.ManagedItem
			for i := range items {
				if items[i].Name == "server-monitor" {
					found = &items[i]
					break
				}
			}
			if !tc.wantPresent {
				if found != nil {
					t.Fatalf("expected server-monitor to be omitted, got %+v", *found)
				}
				return
			}
			if found == nil {
				t.Fatalf("expected server-monitor item, got %+v", items)
			}
			if found.CurrentVersion != tc.wantVersion {
				t.Fatalf("expected version %q, got %q", tc.wantVersion, found.CurrentVersion)
			}
			if found.ServiceStatus != tc.wantServiceStatus {
				t.Fatalf("expected ServiceStatus %q, got %q", tc.wantServiceStatus, found.ServiceStatus)
			}
			if found.EoL.Status != models.EoLSupported {
				t.Fatalf("expected EoL.Status %q, got %q", models.EoLSupported, found.EoL.Status)
			}
		})
	}
}

func TestDaemonScanner_ServerMonitorRootLaunchDaemonFallback(t *testing.T) {
	daemonsDir := t.TempDir()
	smDir := filepath.Join(daemonsDir, "server-monitor")
	if err := os.MkdirAll(smDir, 0o755); err != nil {
		t.Fatal(err)
	}
	smBin := filepath.Join(smDir, "server-monitor")
	if err := os.WriteFile(smBin, []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}

	systemRoot := t.TempDir()
	launchAgents := filepath.Join(systemRoot, "Users", "alice", "Library", "LaunchAgents")
	if err := os.MkdirAll(launchAgents, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(launchAgents, "com.servermonitor.plist"), nil, 0o600); err != nil {
		t.Fatal(err)
	}

	runner := &fakeRunner{
		handler: func(name string, args ...string) ([]byte, error) {
			if name == smBin && len(args) == 2 && args[0] == "service" && args[1] == "status" {
				return []byte("● server-monitor (macOS launchd)\n   State:       Not installed\n"), nil
			}
			if name == "pgrep" && len(args) == 2 && args[0] == "-x" && args[1] == "server-monitor" {
				return []byte("4242\n"), nil
			}
			if name == smBin && len(args) == 1 && args[0] == "version" {
				return []byte("2026-11-27.16.25\n"), nil
			}
			return nil, errors.New("not installed")
		},
	}

	ds := NewDaemonScanner(daemonsDir, runner)
	ds.goos, ds.euid, ds.homeDir, ds.systemRoot = "darwin", 0, "", systemRoot
	items, err := ds.ScanDaemonsAndOS(context.Background())
	if err != nil {
		t.Fatalf("ScanDaemonsAndOS failed: %v", err)
	}
	var found *models.ManagedItem
	for i := range items {
		if items[i].Name == "server-monitor" {
			found = &items[i]
			break
		}
	}
	if found == nil || found.CurrentVersion != "2026-11-27.16.25" || found.ServiceStatus != "running" {
		t.Fatalf("expected user LaunchAgent fallback to detect running server-monitor 2026-11-27.16.25, got %+v", found)
	}
}

func TestOSCommandRunner_WithCommandEnv(t *testing.T) {
	t.Setenv("NAL_BACKUP_REMOTE", "inherited:default")
	ctx := WithCommandEnv(context.Background(), map[string]string{
		"NAL_BACKUP_REMOTE": "b2:test-bucket/nal",
	})
	runner := NewOSCommandRunner()
	out, err := runner.Run(ctx, "/bin/sh", "-c", `printf "%s" "$NAL_BACKUP_REMOTE"`)
	if err != nil {
		t.Fatalf("Run failed: %v", err)
	}
	if string(out) != "b2:test-bucket/nal" {
		t.Fatalf("expected NAL_BACKUP_REMOTE propagated to child command, got %q", string(out))
	}

	var streamed []string
	_, err = runner.RunStreaming(ctx, func(stream, line string) {
		streamed = append(streamed, stream+":"+line)
	}, "/bin/sh", "-c", `printf "%s\n" "$NAL_BACKUP_REMOTE"`)
	if err != nil {
		t.Fatalf("RunStreaming failed: %v", err)
	}
	if len(streamed) != 1 || streamed[0] != "stdout:b2:test-bucket/nal" {
		t.Fatalf("expected streamed output with NAL_BACKUP_REMOTE, got %v", streamed)
	}
}

func TestOSCommandRunner_OutputSeparatesArchiveFromDiagnostics(t *testing.T) {
	var out strings.Builder
	err := NewOSCommandRunner().RunOutput(context.Background(), &out, "/bin/sh", "-c", `printf 'archive\000bytes'; printf 'diagnostic' >&2`)
	if err != nil || out.String() != "archive\x00bytes" {
		t.Fatalf("unexpected archive bytes %q, err %v", out.String(), err)
	}
}

func TestRunOutputReportsSafeFailureReason(t *testing.T) {
	for _, reason := range []string{"permission denied", "pull access denied", "required variable", "invalid YAML"} {
		t.Run(reason, func(t *testing.T) {
			var out strings.Builder
			err := NewOSCommandRunner().RunOutput(context.Background(), &out, "/bin/sh", "-c", `printf 'binary'; printf '%10000s' 'noise' >&2; printf '%s: sensitive-fixture' "$1" >&2; exit 1`, "test", reason)
			if err == nil || !strings.Contains(err.Error(), reason) || strings.Contains(err.Error(), "sensitive-fixture") || len(err.Error()) > 512 || out.String() != "binary" {
				t.Fatalf("unsafe or missing diagnostic %v, stdout %q", err, out.String())
			}
		})
	}
}

func TestDockerScanner_InstalledOnlyFiltersByHostContainers(t *testing.T) {
	servicesDir := t.TempDir()

	writeCompose := func(name, content string) string {
		dir := filepath.Join(servicesDir, name)
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "compose.yml"), []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
		return dir
	}

	writeCompose("portainer-agent", "services:\n  portainer-agent:\n    image: portainer/agent:2.43.0\n    container_name: portainer-agent\n")
	tunnelDir := writeCompose("cloudflare-tunnel", "services:\n  cloudflare-tunnel:\n    image: cloudflare/cloudflared:latest\n")
	writeCompose("auth", "services:\n  server:\n    image: ghcr.io/goauthentik/server:2025.2\n    container_name: authentik-server\n")

	runner := &fakeRunner{
		handler: func(name string, args ...string) ([]byte, error) {
			if name == "docker" && len(args) == 1 && args[0] == "info" {
				return []byte("ok"), nil
			}
			if name == "docker" && len(args) >= 3 && args[0] == "ps" && args[1] == "-a" {
				// portainer-agent matched by container_name; cloudflare-tunnel matched by compose labels (even if stopped/auto-named).
				return []byte("portainer-agent\t\t\ncloudflare-tunnel-cloudflare-tunnel-1\t" + tunnelDir + "\tcloudflare-tunnel\n"), nil
			}
			return nil, errors.New("not found")
		},
	}

	// Default mode (installedOnly=false) scans all 3 compose directories.
	allScanner := NewDockerScanner(servicesDir, nil, nil, runner, nil)
	allItems, err := allScanner.ScanDockerServices(context.Background())
	if err != nil {
		t.Fatalf("ScanDockerServices (all) failed: %v", err)
	}
	if len(allItems) != 3 {
		t.Fatalf("expected 3 items with installedOnly=false, got %d: %+v", len(allItems), allItems)
	}

	// installedOnly=true scans only containers present in `docker ps -a`.
	filteredScanner := NewDockerScanner(servicesDir, nil, nil, runner, nil)
	filteredScanner.SetInstalledOnly(true)
	filteredItems, err := filteredScanner.ScanDockerServices(context.Background())
	if err != nil {
		t.Fatalf("ScanDockerServices (installedOnly) failed: %v", err)
	}
	if len(filteredItems) != 2 {
		t.Fatalf("expected 2 items with installedOnly=true, got %d: %+v", len(filteredItems), filteredItems)
	}
	gotNames := map[string]string{}
	for _, it := range filteredItems {
		gotNames[it.Name] = it.ReleaseNotesURL
	}
	if gotNames["portainer-agent"] != "https://github.com/portainer/portainer/releases" {
		t.Fatalf("expected portainer-agent release notes URL, got %q", gotNames["portainer-agent"])
	}
	if _, ok := gotNames["cloudflare-tunnel"]; !ok {
		t.Fatalf("expected cloudflare-tunnel matched via compose labels, got %+v", gotNames)
	}
	if _, ok := gotNames["auth"]; ok {
		t.Fatalf("expected non-installed service auth to be skipped, got %+v", gotNames)
	}
}
