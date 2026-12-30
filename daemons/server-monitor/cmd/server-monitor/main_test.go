package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/jaewoook/server-monitor/internal/config"
	"github.com/jaewoook/server-monitor/internal/diskpurge"
	"github.com/jaewoook/server-monitor/internal/metricsapi"
	"github.com/jaewoook/server-monitor/internal/models"
	"github.com/jaewoook/server-monitor/internal/service"
)

func TestHelp(t *testing.T) {
	var stdout, stderr bytes.Buffer
	code := runApp([]string{"--help"}, &stdout, &stderr)
	if code != 0 {
		t.Errorf("expected exit code 0 for help, got %d", code)
	}
	out := stdout.String()
	if !strings.Contains(out, "Usage: server-monitor") {
		t.Errorf("expected usage instructions in output, got: %s", out)
	}
}

func TestNoArgsShowsUsage(t *testing.T) {
	var stdout, stderr bytes.Buffer
	code := runApp([]string{}, &stdout, &stderr)
	if code != 0 {
		t.Errorf("expected exit code 0 for no args, got %d", code)
	}
	out := stdout.String()
	if !strings.Contains(out, "Usage: server-monitor") {
		t.Errorf("expected usage instructions, got: %s", out)
	}
}

func TestUnknownCommand(t *testing.T) {
	var stdout, stderr bytes.Buffer
	code := runApp([]string{"unknown-cmd"}, &stdout, &stderr)
	if code == 0 {
		t.Errorf("expected non-zero exit code for unknown command, got %d", code)
	}
	errOut := stderr.String()
	if !strings.Contains(errOut, "unknown command") {
		t.Errorf("expected unknown command error, got: %s", errOut)
	}
}

func TestCheckCommand(t *testing.T) {
	var stdout, stderr bytes.Buffer
	code := runApp([]string{"check"}, &stdout, &stderr)
	if code != 0 {
		t.Fatalf("expected exit code 0 for check, got %d (stderr: %s)", code, stderr.String())
	}
	out := stdout.String()
	expectedFragments := []string{
		"System Health Check",
		"CPU Utilization",
		"Memory Utilization",
		"Disk Utilization",
		"free",
		"Load Averages",
	}
	for _, frag := range expectedFragments {
		if !strings.Contains(out, frag) {
			t.Errorf("check output missing fragment %q\nFull output:\n%s", frag, out)
		}
	}
}

func TestCheckCommandWithInvalidConfig(t *testing.T) {
	var stdout, stderr bytes.Buffer
	code := runApp([]string{"check", "-config", "nonexistent_cfg_123.yaml"}, &stdout, &stderr)
	if code == 0 {
		t.Fatalf("expected non-zero exit code for nonexistent config, got %d", code)
	}
	errOut := stderr.String()
	if !strings.Contains(errOut, "failed to read config file") {
		t.Errorf("expected 'failed to read config file' in stderr, got: %s", errOut)
	}
}

func TestTestAlertNoChannelsEnabled(t *testing.T) {
	var stdout, stderr bytes.Buffer
	code := runApp([]string{"test-alert"}, &stdout, &stderr)
	if code == 0 {
		t.Fatalf("expected non-zero exit code when no channels are enabled, got %d", code)
	}
	errOut := stderr.String()
	if !strings.Contains(errOut, "no notification channels are enabled") {
		t.Errorf("expected no notification channels error, got: %s", errOut)
	}
}

type roundTripFunc func(req *http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(req *http.Request) (*http.Response, error) {
	return f(req)
}

func TestTestAlertWithMockChannel(t *testing.T) {
	var receivedBody string
	mockTransport := roundTripFunc(func(r *http.Request) (*http.Response, error) {
		body, _ := io.ReadAll(r.Body)
		receivedBody = string(body)
		return &http.Response{
			StatusCode: http.StatusOK,
			Body:       io.NopCloser(strings.NewReader(`{"status":"ok"}`)),
			Header:     make(http.Header),
		}, nil
	})

	tmpDir := t.TempDir()
	cfgPath := filepath.Join(tmpDir, "config.yaml")
	cfgContent := `
server:
  name: "test-server"
notifications:
  webhook:
    enabled: true
    url: "http://webhook.local/alerts"
`
	if err := os.WriteFile(cfgPath, []byte(cfgContent), 0644); err != nil {
		t.Fatalf("failed to write config file: %v", err)
	}

	var stdout, stderr bytes.Buffer
	code := runApp([]string{"test-alert", "-config", cfgPath, "-channel", "webhook"}, &stdout, &stderr, WithHTTPTransport(mockTransport))
	if code != 0 {
		t.Fatalf("expected exit code 0 for test-alert, got %d (stderr: %s)", code, stderr.String())
	}

	out := stdout.String()
	if !strings.Contains(out, "Test alert successfully sent") {
		t.Errorf("expected success message in stdout, got: %s", out)
	}
	if !strings.Contains(receivedBody, "Test Alert") {
		t.Errorf("expected webhook server to receive test alert body, got: %s", receivedBody)
	}
}

func TestServiceInstallStdout(t *testing.T) {
	var stdout, stderr bytes.Buffer
	code := runApp([]string{"service", "install", "-type", "systemd"}, &stdout, &stderr)
	if code != 0 {
		t.Fatalf("expected exit code 0 for service install systemd, got %d (stderr: %s)", code, stderr.String())
	}
	out := stdout.String()
	if !strings.Contains(out, "[Unit]") || !strings.Contains(out, "ExecStart=") {
		t.Errorf("expected systemd unit output, got: %s", out)
	}
}

func TestServiceInstallLaunchdStdout(t *testing.T) {
	var stdout, stderr bytes.Buffer
	code := runApp([]string{"service", "install", "-type", "launchd"}, &stdout, &stderr)
	if code != 0 {
		t.Fatalf("expected exit code 0 for service install launchd, got %d (stderr: %s)", code, stderr.String())
	}
	out := stdout.String()
	if !strings.Contains(out, "<plist") || !strings.Contains(out, "ProgramArguments") {
		t.Errorf("expected launchd plist output, got: %s", out)
	}
}

func TestServiceInstallToFile(t *testing.T) {
	tmpDir := t.TempDir()
	targetPath := filepath.Join(tmpDir, "test-unit.service")

	var stdout, stderr bytes.Buffer
	code := runApp([]string{"service", "install", "-type", "systemd", "-path", targetPath}, &stdout, &stderr)
	if code != 0 {
		t.Fatalf("expected exit code 0 for service install to file, got %d (stderr: %s)", code, stderr.String())
	}

	data, err := os.ReadFile(targetPath)
	if err != nil {
		t.Fatalf("failed to read installed service file: %v", err)
	}
	if !strings.Contains(string(data), "[Unit]") {
		t.Errorf("expected systemd content in file, got: %s", string(data))
	}
}

func TestResolveConfigWithoutFileUsesBuiltInDefaults(t *testing.T) {
	t.Setenv("SERVER_NAME", "custom-host-env")
	t.Setenv("BOT_TOKEN", "tg-bot-1234")
	t.Setenv("DEFAULT_CHAT_ID", "tg-chat-5678")

	tmpDir := t.TempDir()
	origWd, err := os.Getwd()
	if err != nil {
		t.Fatalf("failed to getwd: %v", err)
	}
	if err := os.Chdir(tmpDir); err != nil {
		t.Fatalf("failed to chdir to tempDir: %v", err)
	}
	defer func() {
		_ = os.Chdir(origWd)
	}()

	cfg, err := resolveConfig("")
	if err != nil {
		t.Fatalf("expected nil error from resolveConfig, got: %v", err)
	}
	if cfg.Server.Name == "custom-host-env" {
		t.Error("legacy environment overrode the default server name")
	}
	if telegram := cfg.Notifications.Telegram; telegram.Enabled || telegram.BotToken != "" || telegram.ChatID != "" {
		t.Error("legacy environment configured Telegram")
	}
}

func TestResolveConfigWithConfigYml(t *testing.T) {
	tmpDir := t.TempDir()
	origWd, err := os.Getwd()
	if err != nil {
		t.Fatalf("failed to getwd: %v", err)
	}
	if err := os.Chdir(tmpDir); err != nil {
		t.Fatalf("failed to chdir to tempDir: %v", err)
	}
	defer func() {
		_ = os.Chdir(origWd)
	}()

	ymlContent := `
server:
  name: "yml-detected-server"
notifications:
  telegram:
    enabled: true
    bot_token: "test-token-from-yml"
    chat_id: "test-chat-from-yml"
`
	if err := os.WriteFile("config.yml", []byte(ymlContent), 0644); err != nil {
		t.Fatal(err)
	}

	cfg, err := resolveConfig("")
	if err != nil {
		t.Fatalf("resolveConfig failed: %v", err)
	}
	if cfg.Server.Name != "yml-detected-server" {
		t.Errorf("expected Server.Name 'yml-detected-server', got: %s", cfg.Server.Name)
	}
	if !cfg.Notifications.Telegram.Enabled {
		t.Errorf("expected Telegram.Enabled to be true from config.yml")
	}
}

func TestServiceUnknownSubcommand(t *testing.T) {
	var stdout, stderr bytes.Buffer
	code := runApp([]string{"service", "nonexistent"}, &stdout, &stderr)
	if code == 0 {
		t.Errorf("expected non-zero exit code for unknown service subcommand")
	}
	if !strings.Contains(stderr.String(), "unknown service subcommand") {
		t.Errorf("expected unknown service subcommand error, got: %s", stderr.String())
	}
}

func TestServiceNoSubcommand(t *testing.T) {
	var stdout, stderr bytes.Buffer
	code := runApp([]string{"service"}, &stdout, &stderr)
	if code == 0 {
		t.Errorf("expected non-zero exit code for service with no args")
	}
	if !strings.Contains(stderr.String(), "usage: server-monitor service") {
		t.Errorf("expected usage message, got: %s", stderr.String())
	}
}

func TestServiceStatusLaunchd(t *testing.T) {
	service.SetCommandRunner(func(name string, args ...string) ([]byte, error) {
		if name == "launchctl" {
			return []byte("state = running\npid = 4321\npath = /tmp/test.plist\nstdout path = /tmp/out.log\nstderr path = /tmp/err.log\n"), nil
		}
		if name == "ps" {
			return []byte("%CPU %MEM RSS ELAPSED\n 1.2 0.3 30720 02:00:00\n"), nil
		}
		return nil, errors.New("unexpected command")
	})
	defer service.SetCommandRunner(nil)

	var stdout, stderr bytes.Buffer
	code := runApp([]string{"service", "status", "-type", "launchd"}, &stdout, &stderr)
	if code != 0 {
		t.Fatalf("expected exit code 0 for service status, got %d (stderr: %s)", code, stderr.String())
	}
	out := stdout.String()
	if !strings.Contains(out, "Active (running)") {
		t.Errorf("expected running in status, got: %s", out)
	}
	if !strings.Contains(out, "PID:         4321") {
		t.Errorf("expected PID 4321, got: %s", out)
	}
	if !strings.Contains(out, "30.0 MB RSS") {
		t.Errorf("expected 30.0 MB RSS, got: %s", out)
	}
}

func TestRunCommandLogging(t *testing.T) {
	tmpDir := t.TempDir()
	logPath := filepath.Join(tmpDir, "test-daemon.log")
	cfgPath := filepath.Join(tmpDir, "config.yml")

	cfgContent := `
server:
  name: "log-test-node"
  check_interval_seconds: 1
logging:
  enabled: true
  file_path: "` + logPath + `"
  max_size_mb: 5
  max_backups: 2
  console: true
`
	if err := os.WriteFile(cfgPath, []byte(cfgContent), 0644); err != nil {
		t.Fatalf("failed to write config: %v", err)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer cancel()

	var stdout, stderr bytes.Buffer
	code := runApp([]string{"run", "-config", cfgPath}, &stdout, &stderr, WithContext(ctx))
	if code != 0 {
		t.Fatalf("expected exit code 0 for clean run shutdown, got %d (stderr: %s)", code, stderr.String())
	}

	// Verify log file was created and contains startup banner
	logBytes, err := os.ReadFile(logPath)
	if err != nil {
		t.Fatalf("failed to read created log file: %v", err)
	}
	logContent := string(logBytes)
	if !strings.Contains(logContent, "[daemon] starting server-monitor daemon for \"log-test-node\"") {
		t.Errorf("expected log file to contain startup line, got:\n%s", logContent)
	}

	// Verify stdout contains the startup line because console: true
	if !strings.Contains(stdout.String(), "starting server-monitor daemon") {
		t.Errorf("expected stdout to contain daemon output, got:\n%s", stdout.String())
	}
}

func TestRunCommandSendsShutdownNotificationByDefault(t *testing.T) {
	var receivedBody string
	mockTransport := roundTripFunc(func(r *http.Request) (*http.Response, error) {
		body, _ := io.ReadAll(r.Body)
		receivedBody = string(body)
		return &http.Response{
			StatusCode: http.StatusOK,
			Body:       io.NopCloser(strings.NewReader(`{"status":"ok"}`)),
			Header:     make(http.Header),
		}, nil
	})

	tmpDir := t.TempDir()
	cfgPath := filepath.Join(tmpDir, "config.yml")
	cfgContent := `
server:
  name: "shutdown-test-node"
  check_interval_seconds: 1
logging:
  enabled: false
  console: true
notifications:
  webhook:
    enabled: true
    url: "http://webhook.local/alerts"
`
	if err := os.WriteFile(cfgPath, []byte(cfgContent), 0644); err != nil {
		t.Fatalf("failed to write config: %v", err)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 150*time.Millisecond)
	defer cancel()

	var stdout, stderr bytes.Buffer
	code := runApp([]string{"run", "-config", cfgPath}, &stdout, &stderr, WithContext(ctx), WithHTTPTransport(mockTransport))
	if code != 0 {
		t.Fatalf("expected exit code 0 for clean run shutdown, got %d (stderr: %s)", code, stderr.String())
	}

	if !strings.Contains(receivedBody, "Shutting Down") {
		t.Errorf("expected webhook to receive shutdown notification by default, got: %s", receivedBody)
	}
}

func TestMetricsCommandJSON(t *testing.T) {
	tmpDir := t.TempDir()
	cfgPath := filepath.Join(tmpDir, "config.yml")
	cfgContent := `
server:
  name: "metrics-test-node"
`
	if err := os.WriteFile(cfgPath, []byte(cfgContent), 0644); err != nil {
		t.Fatalf("failed to write config: %v", err)
	}

	var stdout, stderr bytes.Buffer
	code := runApp([]string{"metrics", "-config", cfgPath}, &stdout, &stderr)
	if code != 0 {
		t.Fatalf("expected exit code 0 for metrics, got %d (stderr: %s)", code, stderr.String())
	}

	var payload metricsapi.Payload
	if err := json.Unmarshal(stdout.Bytes(), &payload); err != nil {
		t.Fatalf("stdout is not valid JSON: %v\n%s", err, stdout.String())
	}
	if payload.Hostname != "metrics-test-node" {
		t.Errorf("hostname = %q", payload.Hostname)
	}
	if payload.Timestamp == "" {
		t.Error("timestamp missing")
	}
	if _, err := time.Parse(time.RFC3339, payload.Timestamp); err != nil {
		t.Errorf("timestamp not RFC3339: %v", err)
	}
	if payload.CPUFailed {
		t.Error("CPU reading failed on the test host")
	}
	if payload.MemoryFailed || payload.MemoryPercent <= 0 {
		t.Errorf("memory telemetry missing: %+v", payload)
	}
	if payload.DiskFailed || payload.DiskPercent <= 0 || payload.DiskTotalBytes == 0 {
		t.Errorf("disk telemetry missing: %+v", payload)
	}
	if len(payload.Disks) == 0 || payload.Disks[0].TotalBytes == 0 {
		t.Errorf("disk mounts missing: %+v", payload.Disks)
	}
}

func TestMetricsCommandInvalidConfig(t *testing.T) {
	var stdout, stderr bytes.Buffer
	code := runApp([]string{"metrics", "-config", "nonexistent_cfg_987.yaml"}, &stdout, &stderr)
	if code == 0 {
		t.Fatal("expected non-zero exit for missing config")
	}
	if !strings.Contains(stderr.String(), "failed to read config file") {
		t.Errorf("stderr = %s", stderr.String())
	}
	if stdout.Len() != 0 {
		t.Errorf("stdout must stay clean on failure, got: %s", stdout.String())
	}
}

func TestRunStartsSlackCommandsWhenEnabled(t *testing.T) {
	// The Socket Mode listener cannot reach Slack in tests; startup must log
	// the intent without credentials and the daemon must still shut down
	// cleanly when the context ends.
	cases := []struct {
		name        string
		commandsCfg string
	}{
		{
			name:        "disabled by default",
			commandsCfg: "",
		},
		{
			name: "enabled",
			commandsCfg: `
  slack_commands:
    enabled: true
    app_token: "xapp-test-token"
    bot_token: "xoxb-test-token"
    team_id: "T123"
    peers:
      - name: "atlas"
        url: "http://192.168.0.4:9109/metrics"
        auth_token: "peer-metrics-secret"
`,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			tmpDir := t.TempDir()
			cfgPath := filepath.Join(tmpDir, "config.yml")
			cfgContent := `
server:
  name: "slack-run-test"
  check_interval_seconds: 1
logging:
  enabled: false
  console: false
notifications:` + tc.commandsCfg
			if err := os.WriteFile(cfgPath, []byte(cfgContent), 0644); err != nil {
				t.Fatalf("failed to write config: %v", err)
			}

			ctx, cancel := context.WithTimeout(context.Background(), 400*time.Millisecond)
			defer cancel()

			var stdout, stderr bytes.Buffer
			code := runApp([]string{"run", "-config", cfgPath}, &stdout, &stderr, WithContext(ctx))
			if code != 0 {
				t.Fatalf("expected clean shutdown, got %d (stderr: %s)", code, stderr.String())
			}
			combined := stdout.String() + stderr.String()
			for _, secret := range []string{"xapp-test-token", "xoxb-test-token", "peer-metrics-secret"} {
				if strings.Contains(combined, secret) {
					t.Errorf("credential %q leaked into output:\n%s", secret, combined)
				}
			}
		})
	}
}

func TestRunStartsMetricsAPIWhenEnabled(t *testing.T) {
	tmpDir := t.TempDir()
	cfgPath := filepath.Join(tmpDir, "config.yml")
	cfgContent := `
server:
  name: "metrics-api-run-test"
  check_interval_seconds: 1
logging:
  enabled: false
  console: true
metrics_api:
  enabled: true
  listen_addr: "127.0.0.1:0"
  auth_token: "metrics-api-secret-token"
`
	if err := os.WriteFile(cfgPath, []byte(cfgContent), 0644); err != nil {
		t.Fatalf("failed to write config: %v", err)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
	defer cancel()

	var stdout, stderr bytes.Buffer
	code := runApp([]string{"run", "-config", cfgPath}, &stdout, &stderr, WithContext(ctx))
	if code != 0 {
		t.Fatalf("expected clean shutdown, got %d (stderr: %s)", code, stderr.String())
	}
	combined := stdout.String() + stderr.String()
	if strings.Contains(combined, "metrics-api-secret-token") {
		t.Errorf("metrics_api auth_token leaked into output:\n%s", combined)
	}
}

func TestPrintHealthReportDiskFormatting(t *testing.T) {
	cfg := config.DefaultConfig()
	cfg.Server.Name = "arca"
	cfg.Health.Disk.MountPoint = "/volume2"

	t.Run("single mount avoids duplicate disk section", func(t *testing.T) {
		var buf bytes.Buffer
		m := &models.SystemMetrics{
			Timestamp:          time.Now(),
			DiskPercent:        25.0,
			DiskMountPoint:     "/volume2",
			DiskUsedBytes:      2 * 1024 * 1024 * 1024 * 1024,
			DiskTotalBytes:     8 * 1024 * 1024 * 1024 * 1024,
			DiskAvailableBytes: 6 * 1024 * 1024 * 1024 * 1024,
			Disks: []models.DiskUsage{
				{
					MountPoint:     "/volume2",
					Fstype:         "btrfs",
					UsedPercent:    25.0,
					UsedBytes:      2 * 1024 * 1024 * 1024 * 1024,
					TotalBytes:     8 * 1024 * 1024 * 1024 * 1024,
					AvailableBytes: 6 * 1024 * 1024 * 1024 * 1024,
				},
			},
		}
		printHealthReport(&buf, cfg, m, nil)
		out := buf.String()
		if !strings.Contains(out, "Disk Utilization:   25.0% (/volume2: 2.0 TiB / 8.0 TiB, 6.0 TiB free)") {
			t.Errorf("missing primary disk line:\n%s", out)
		}
		if strings.Contains(out, "[Disk Space Usage]") {
			t.Errorf("should not duplicate single mount in separate section:\n%s", out)
		}
	})

	t.Run("multi mount aligns long paths", func(t *testing.T) {
		var buf bytes.Buffer
		m := &models.SystemMetrics{
			Timestamp:          time.Now(),
			DiskPercent:        25.0,
			DiskMountPoint:     "/volume2",
			DiskUsedBytes:      2 * 1024 * 1024 * 1024 * 1024,
			DiskTotalBytes:     8 * 1024 * 1024 * 1024 * 1024,
			DiskAvailableBytes: 6 * 1024 * 1024 * 1024 * 1024,
			Disks: []models.DiskUsage{
				{
					MountPoint:     "/volume2",
					Fstype:         "btrfs",
					UsedPercent:    25.0,
					UsedBytes:      2 * 1024 * 1024 * 1024 * 1024,
					TotalBytes:     8 * 1024 * 1024 * 1024 * 1024,
					AvailableBytes: 6 * 1024 * 1024 * 1024 * 1024,
				},
				{
					MountPoint:     "/Volumes/ExternalBackupDrive",
					Fstype:         "apfs",
					UsedPercent:    50.0,
					UsedBytes:      1 * 1024 * 1024 * 1024 * 1024,
					TotalBytes:     2 * 1024 * 1024 * 1024 * 1024,
					AvailableBytes: 1 * 1024 * 1024 * 1024 * 1024,
				},
			},
		}
		printHealthReport(&buf, cfg, m, nil)
		out := buf.String()
		if !strings.Contains(out, "[Disk Space Usage]") || !strings.Contains(out, "/Volumes/ExternalBackupDrive  ") {
			t.Errorf("expected aligned multi-mount section:\n%s", out)
		}
	})

	t.Run("disk failure prints explicit error", func(t *testing.T) {
		var buf bytes.Buffer
		m := &models.SystemMetrics{
			Timestamp:      time.Now(),
			DiskFailed:     true,
			DiskMountPoint: "/volume2",
		}
		printHealthReport(&buf, cfg, m, nil)
		out := buf.String()
		if !strings.Contains(out, "Disk Utilization:   error (collection failed) (/volume2)") {
			t.Errorf("expected explicit disk failure line:\n%s", out)
		}
	})

	t.Run("subdir primary on single-mount host avoids duplicate disk section", func(t *testing.T) {
		var buf bytes.Buffer
		m := &models.SystemMetrics{
			Timestamp:          time.Now(),
			DiskPercent:        25.0,
			DiskMountPoint:     "/volume2/docker",
			DiskUsedBytes:      2 * 1024 * 1024 * 1024 * 1024,
			DiskTotalBytes:     8 * 1024 * 1024 * 1024 * 1024,
			DiskAvailableBytes: 6 * 1024 * 1024 * 1024 * 1024,
			Disks: []models.DiskUsage{
				{
					MountPoint:     "/volume2",
					Fstype:         "btrfs",
					UsedPercent:    25.0,
					UsedBytes:      2 * 1024 * 1024 * 1024 * 1024,
					TotalBytes:     8 * 1024 * 1024 * 1024 * 1024,
					AvailableBytes: 6 * 1024 * 1024 * 1024 * 1024,
				},
			},
		}
		printHealthReport(&buf, cfg, m, nil)
		out := buf.String()
		if strings.Contains(out, "[Disk Space Usage]") {
			t.Errorf("subdir primary should not duplicate covering single mount:\n%s", out)
		}
	})
}

func TestCheckCommandPartialDiskFailurePrintsReportAndReturnsNonZero(t *testing.T) {
	tmpDir := t.TempDir()
	cfgPath := filepath.Join(tmpDir, "config.yml")
	cfgContent := `
server:
  name: "partial-check-node"
health:
  disk:
    mount_point: "/nonexistent_disk_mount_xyz_98765"
`
	if err := os.WriteFile(cfgPath, []byte(cfgContent), 0644); err != nil {
		t.Fatalf("failed to write config: %v", err)
	}

	var stdout, stderr bytes.Buffer
	code := runApp([]string{"check", "-config", cfgPath}, &stdout, &stderr)
	if code == 0 {
		t.Fatalf("expected non-zero exit code on partial disk failure, got 0")
	}
	if !strings.Contains(stderr.String(), "partial metric collection") {
		t.Errorf("expected partial warning on stderr, got: %s", stderr.String())
	}
	out := stdout.String()
	for _, want := range []string{
		"Disk Utilization:   error (collection failed) (/nonexistent_disk_mount_xyz_98765)",
		"[Disk Space Usage]",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("expected partial report on stdout to contain %q, got:\n%s", want, out)
		}
	}
}

func TestPurgeCommandNotConfigured(t *testing.T) {
	tmpDir := t.TempDir()
	cfgPath := filepath.Join(tmpDir, "config.yml")
	if err := os.WriteFile(cfgPath, []byte("server:\n  name: purge-disabled\n"), 0644); err != nil {
		t.Fatal(err)
	}

	var stdout, stderr bytes.Buffer
	code := runApp([]string{"purge", "-config", cfgPath}, &stdout, &stderr)
	if code == 0 {
		t.Fatal("expected non-zero exit when purge is not enabled")
	}
	if !strings.Contains(stdout.String(), "Status:   not_configured") {
		t.Errorf("unexpected stdout:\n%s", stdout.String())
	}
}

func TestPurgeCommandEnabledJSONAndText(t *testing.T) {
	tmpDir := t.TempDir()
	cfgPath := filepath.Join(tmpDir, "config.yml")
	cfgContent := `
server:
  name: "purge-cli-node"
health:
  disk:
    mount_point: "/"
    purge:
      enabled: true
      command:
        - "/bin/echo"
        - "cleaned-ok"
      timeout_seconds: 15
      cooldown_minutes: 0
`
	if err := os.WriteFile(cfgPath, []byte(cfgContent), 0644); err != nil {
		t.Fatal(err)
	}

	t.Run("text output", func(t *testing.T) {
		var stdout, stderr bytes.Buffer
		code := runApp([]string{"purge", "-config", cfgPath}, &stdout, &stderr)
		if code != 0 {
			t.Fatalf("expected exit 0, got %d (stderr: %s, stdout: %s)", code, stderr.String(), stdout.String())
		}
		out := stdout.String()
		for _, want := range []string{"Server Monitor: Disk Purge", "Server:   purge-cli-node", "Status:   ok", "Disk (/):", "cleaned-ok"} {
			if !strings.Contains(out, want) {
				t.Errorf("purge stdout missing %q:\n%s", want, out)
			}
		}
	})

	t.Run("json output", func(t *testing.T) {
		var stdout, stderr bytes.Buffer
		code := runApp([]string{"purge", "-config", cfgPath, "-json"}, &stdout, &stderr)
		if code != 0 {
			t.Fatalf("expected exit 0, got %d (stderr: %s)", code, stderr.String())
		}
		var res diskpurge.Result
		if err := json.Unmarshal(stdout.Bytes(), &res); err != nil {
			t.Fatalf("invalid JSON: %v\n%s", err, stdout.String())
		}
		if res.Status != diskpurge.StatusOK || res.Hostname != "purge-cli-node" || res.Output != "cleaned-ok" {
			t.Errorf("unexpected JSON result: %+v", res)
		}
		if res.Before == nil || res.After == nil {
			t.Errorf("expected before/after snapshots in result: %+v", res)
		}
	})

	t.Run("rejects unexpected positional args", func(t *testing.T) {
		var stdout, stderr bytes.Buffer
		code := runApp([]string{"purge", "-config", cfgPath, "atlas"}, &stdout, &stderr)
		if code == 0 {
			t.Fatal("expected non-zero exit for extra positional argument")
		}
		if !strings.Contains(stderr.String(), "unexpected arguments") {
			t.Errorf("expected unexpected arguments error on stderr, got: %s", stderr.String())
		}
	})

	t.Run("respects canceled context", func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		var stdout, stderr bytes.Buffer
		code := runApp([]string{"purge", "-config", cfgPath, "-json"}, &stdout, &stderr, WithContext(ctx))
		if code == 0 {
			t.Fatal("expected non-zero exit for canceled context")
		}
		var res diskpurge.Result
		if err := json.Unmarshal(stdout.Bytes(), &res); err != nil {
			t.Fatalf("invalid JSON: %v", err)
		}
		if res.Status != diskpurge.StatusFailed || !strings.Contains(res.Message, "canceled") {
			t.Errorf("unexpected canceled result: %+v", res)
		}
	})
}
