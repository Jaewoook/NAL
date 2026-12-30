package config

import (
	"os"
	"path/filepath"
	"testing"
)

func testConfigYaml() string {
	return `
server:
  name: "test-server"
  check_interval_seconds: 5
cpu:
  spike:
    enabled: true
    threshold_percent: 85.0
    sustained_seconds: 15
    cooldown_minutes: 30
  plunge_drop:
    enabled: true
    delta_percent: 40.0
    from_min_percent: 50.0
notifications:
  telegram:
    enabled: true
    bot_token: "test-token"
    chat_id: "123456"
`
}

func TestLoadConfig(t *testing.T) {
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "config.yaml")
	if err := os.WriteFile(cfgPath, []byte(testConfigYaml()), 0644); err != nil {
		t.Fatal(err)
	}

	cfg, err := LoadConfig(cfgPath)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	if cfg.Server.Name != "test-server" {
		t.Errorf("expected test-server, got %s", cfg.Server.Name)
	}
	if cfg.Server.CheckIntervalSeconds != 5 {
		t.Errorf("expected 5, got %d", cfg.Server.CheckIntervalSeconds)
	}
	if cfg.CPU.Spike.ThresholdPercent != 85.0 {
		t.Errorf("expected 85.0, got %f", cfg.CPU.Spike.ThresholdPercent)
	}
	if cfg.CPU.Spike.SustainedSeconds != 15 {
		t.Errorf("expected 15, got %d", cfg.CPU.Spike.SustainedSeconds)
	}
	if cfg.CPU.Spike.CooldownMinutes != 30 {
		t.Errorf("expected 30, got %d", cfg.CPU.Spike.CooldownMinutes)
	}
	if cfg.CPU.PlungeDrop.DeltaPercent != 40.0 {
		t.Errorf("expected 40.0, got %f", cfg.CPU.PlungeDrop.DeltaPercent)
	}
	if cfg.CPU.PlungeDrop.FromMinPercent != 50.0 {
		t.Errorf("expected 50.0, got %f", cfg.CPU.PlungeDrop.FromMinPercent)
	}
	if !cfg.Notifications.Telegram.Enabled {
		t.Errorf("expected telegram to be enabled")
	}
	if cfg.Notifications.Telegram.BotToken != "test-token" {
		t.Errorf("expected test-token, got %s", cfg.Notifications.Telegram.BotToken)
	}
	if cfg.Notifications.Telegram.ChatID != "123456" {
		t.Errorf("expected 123456, got %s", cfg.Notifications.Telegram.ChatID)
	}
	if cfg.CPU.FloorDrop.Enabled {
		t.Errorf("expected floor drop to be disabled by default")
	}
}

func TestLoadConfigUsesYAMLInsteadOfLegacyEnvironment(t *testing.T) {
	t.Setenv("SERVER_NAME", "env-server")
	t.Setenv("CPU_SPIKE_SUSTAINED_SECONDS", "15")
	t.Setenv("SLACK_WEBHOOK_URL", "https://env.example.test/slack")
	t.Setenv("SLACK_ENABLED", "false")
	t.Setenv("TELEGRAM_BOT_TOKEN", "env-only-token")

	cfgPath := filepath.Join(t.TempDir(), "config.yml")
	const yaml = `
server:
  name: yaml-server
cpu:
  spike:
    sustained_seconds: 60
notifications:
  slack:
    enabled: true
    webhook_url: "https://yaml.example.test/slack"
`
	if err := os.WriteFile(cfgPath, []byte(yaml), 0600); err != nil {
		t.Fatal(err)
	}
	cfg, err := LoadConfig(cfgPath)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Server.Name != "yaml-server" || cfg.CPU.Spike.SustainedSeconds != 60 {
		t.Fatalf("YAML server name or CPU spike duration was ignored")
	}
	if slack := cfg.Notifications.Slack; !slack.Enabled || slack.WebhookURL != "https://yaml.example.test/slack" {
		t.Fatal("YAML Slack configuration was ignored")
	}
	if cfg.Notifications.Telegram.Enabled || cfg.Notifications.Telegram.BotToken != "" {
		t.Fatal("legacy environment enabled Telegram")
	}
}

func TestLoadConfigFileNotFound(t *testing.T) {
	_, err := LoadConfig("/non/existent/path/config.yaml")
	if err == nil {
		t.Errorf("expected error for non-existent file, got nil")
	}
}

func TestLoadConfigInvalidYaml(t *testing.T) {
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "invalid.yaml")
	if err := os.WriteFile(cfgPath, []byte("server: [invalid yaml"), 0644); err != nil {
		t.Fatal(err)
	}

	_, err := LoadConfig(cfgPath)
	if err == nil {
		t.Errorf("expected error for invalid yaml, got nil")
	}
}

func TestLoggingConfigDefaults(t *testing.T) {
	cfg := DefaultConfig()
	if !cfg.Logging.Enabled {
		t.Errorf("expected Logging.Enabled true by default")
	}
	if cfg.Logging.FilePath != "server-monitor.log" {
		t.Errorf("expected FilePath server-monitor.log, got %s", cfg.Logging.FilePath)
	}
	if cfg.Logging.MaxSizeMB != 10 {
		t.Errorf("expected MaxSizeMB 10, got %d", cfg.Logging.MaxSizeMB)
	}
	if cfg.Logging.MaxBackups != 3 {
		t.Errorf("expected MaxBackups 3, got %d", cfg.Logging.MaxBackups)
	}
	if !cfg.Logging.Console {
		t.Errorf("expected Console true by default")
	}
}

func TestLoggingConfigYaml(t *testing.T) {
	yamlData := `
server:
  name: "log-test-server"
logging:
  enabled: true
  file_path: "/tmp/custom-monitor.log"
  max_size_mb: 25
  max_backups: 7
  console: false
`
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "config.yml")
	if err := os.WriteFile(cfgPath, []byte(yamlData), 0644); err != nil {
		t.Fatal(err)
	}

	cfg, err := LoadConfig(cfgPath)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	if !cfg.Logging.Enabled {
		t.Errorf("expected Logging.Enabled true")
	}
	if cfg.Logging.FilePath != "/tmp/custom-monitor.log" {
		t.Errorf("expected /tmp/custom-monitor.log, got %s", cfg.Logging.FilePath)
	}
	if cfg.Logging.MaxSizeMB != 25 {
		t.Errorf("expected 25, got %d", cfg.Logging.MaxSizeMB)
	}
	if cfg.Logging.MaxBackups != 7 {
		t.Errorf("expected 7, got %d", cfg.Logging.MaxBackups)
	}
	if cfg.Logging.Console {
		t.Errorf("expected Console false, got true")
	}
}

func TestLoggingConfigValidation(t *testing.T) {
	cfg := &Config{
		Logging: LoggingConfig{
			Enabled:    true,
			FilePath:   "",
			MaxSizeMB:  -1,
			MaxBackups: -1,
		},
	}
	ValidateAndApplyDefaults(cfg)

	if cfg.Logging.FilePath != "server-monitor.log" {
		t.Errorf("expected fallback to server-monitor.log, got %s", cfg.Logging.FilePath)
	}
	if cfg.Logging.MaxSizeMB != 10 {
		t.Errorf("expected fallback MaxSizeMB 10, got %d", cfg.Logging.MaxSizeMB)
	}
	if cfg.Logging.MaxBackups != 3 {
		t.Errorf("expected fallback MaxBackups 3, got %d", cfg.Logging.MaxBackups)
	}

	// Explicit 0 backups must be preserved (disables rotated archives)
	cfgZero := DefaultConfig()
	cfgZero.Logging.MaxBackups = 0
	ValidateAndApplyDefaults(cfgZero)
	if cfgZero.Logging.MaxBackups != 0 {
		t.Errorf("expected explicit MaxBackups 0 to be preserved, got %d", cfgZero.Logging.MaxBackups)
	}
}

func TestTemperatureConfigDefaults(t *testing.T) {
	cfg := DefaultConfig()
	if !cfg.Health.Temperature.Enabled {
		t.Errorf("expected Health.Temperature.Enabled true by default")
	}
	if cfg.Health.Temperature.CPUThresholdCelsius != 75.0 {
		t.Errorf("expected CPUThresholdCelsius 75.0, got %f", cfg.Health.Temperature.CPUThresholdCelsius)
	}
	if cfg.Health.Temperature.GPUThresholdCelsius != 75.0 {
		t.Errorf("expected GPUThresholdCelsius 75.0, got %f", cfg.Health.Temperature.GPUThresholdCelsius)
	}
	if cfg.Health.Temperature.SustainedSeconds != 30 {
		t.Errorf("expected SustainedSeconds 30, got %d", cfg.Health.Temperature.SustainedSeconds)
	}
	if cfg.Health.Temperature.CooldownMinutes != 30 {
		t.Errorf("expected CooldownMinutes 30, got %d", cfg.Health.Temperature.CooldownMinutes)
	}
}

func TestTemperatureConfigYaml(t *testing.T) {
	yamlData := `
server:
  name: "temp-server"
health:
  temperature:
    enabled: true
    cpu_threshold_celsius: 82.5
    gpu_threshold_celsius: 78.0
    gpu_recovery_threshold_celsius: 72.0
    gpu_recovery_sustained_seconds: 120
    sustained_seconds: 45
    cooldown_minutes: 20
`
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "config.yml")
	if err := os.WriteFile(cfgPath, []byte(yamlData), 0644); err != nil {
		t.Fatal(err)
	}

	cfg, err := LoadConfig(cfgPath)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	if !cfg.Health.Temperature.Enabled {
		t.Errorf("expected Temperature.Enabled true")
	}
	if cfg.Health.Temperature.CPUThresholdCelsius != 82.5 {
		t.Errorf("expected 82.5, got %f", cfg.Health.Temperature.CPUThresholdCelsius)
	}
	if cfg.Health.Temperature.GPUThresholdCelsius != 78.0 {
		t.Errorf("expected 78.0, got %f", cfg.Health.Temperature.GPUThresholdCelsius)
	}
	if cfg.Health.Temperature.GPURecoveryThresholdCelsius != 72 || cfg.Health.Temperature.GPURecoverySustainedSeconds != 120 {
		t.Errorf("unexpected GPU recovery settings: %+v", cfg.Health.Temperature)
	}
	if cfg.Health.Temperature.SustainedSeconds != 45 {
		t.Errorf("expected 45, got %d", cfg.Health.Temperature.SustainedSeconds)
	}
	if cfg.Health.Temperature.CooldownMinutes != 20 {
		t.Errorf("expected 20, got %d", cfg.Health.Temperature.CooldownMinutes)
	}
}

func TestTemperatureConfigValidation(t *testing.T) {
	cfg := &Config{
		Health: HealthConfig{
			Temperature: TemperatureHealthConfig{
				Enabled:             true,
				CPUThresholdCelsius: -5,
				GPUThresholdCelsius: 0,
				SustainedSeconds:    -10,
				CooldownMinutes:     0,
			},
		},
	}
	ValidateAndApplyDefaults(cfg)

	if cfg.Health.Temperature.CPUThresholdCelsius != 75.0 {
		t.Errorf("expected fallback 75.0, got %f", cfg.Health.Temperature.CPUThresholdCelsius)
	}
	if cfg.Health.Temperature.GPUThresholdCelsius != 75.0 {
		t.Errorf("expected fallback 75.0, got %f", cfg.Health.Temperature.GPUThresholdCelsius)
	}
	if cfg.Health.Temperature.SustainedSeconds != 30 {
		t.Errorf("expected fallback 30, got %d", cfg.Health.Temperature.SustainedSeconds)
	}
	if cfg.Health.Temperature.CooldownMinutes != 30 {
		t.Errorf("expected fallback 30, got %d", cfg.Health.Temperature.CooldownMinutes)
	}
}

func TestGPURecoveryRequiresBothSettingsAndALowerThreshold(t *testing.T) {
	tests := []struct {
		threshold float64
		seconds   int
	}{
		{0, 0},
		{0, 120},
		{72, 0},
		{75, 120},
		{76, 120},
	}
	for _, tt := range tests {
		cfg := DefaultConfig()
		cfg.Health.Temperature.GPURecoveryThresholdCelsius = tt.threshold
		cfg.Health.Temperature.GPURecoverySustainedSeconds = tt.seconds
		ValidateAndApplyDefaults(cfg)
		if cfg.Health.Temperature.GPURecoveryThresholdCelsius != 0 || cfg.Health.Temperature.GPURecoverySustainedSeconds != 0 {
			t.Errorf("threshold %g and duration %d should leave GPU recovery at its defaults", tt.threshold, tt.seconds)
		}
	}
}

func TestNotifyOnShutdownDefaultsTrueAndAllowsOptOut(t *testing.T) {
	if !DefaultConfig().Alerting.NotifyOnShutdown {
		t.Fatalf("expected DefaultConfig().Alerting.NotifyOnShutdown to be true")
	}

	dir := t.TempDir()

	omittedPath := filepath.Join(dir, "omitted.yml")
	if err := os.WriteFile(omittedPath, []byte("server:\n  name: default-host\n"), 0644); err != nil {
		t.Fatal(err)
	}
	cfgOmitted, err := LoadConfig(omittedPath)
	if err != nil {
		t.Fatalf("LoadConfig failed: %v", err)
	}
	if !cfgOmitted.Alerting.NotifyOnShutdown {
		t.Errorf("expected NotifyOnShutdown true when omitted from YAML")
	}

	optOutPath := filepath.Join(dir, "optout.yml")
	if err := os.WriteFile(optOutPath, []byte("alerting:\n  notify_on_shutdown: false\n"), 0644); err != nil {
		t.Fatal(err)
	}
	cfgOptOut, err := LoadConfig(optOutPath)
	if err != nil {
		t.Fatalf("LoadConfig failed: %v", err)
	}
	if cfgOptOut.Alerting.NotifyOnShutdown {
		t.Errorf("expected explicit notify_on_shutdown: false to be honored")
	}
}

func TestSlackCommandsConfigYaml(t *testing.T) {
	cfgPath := filepath.Join(t.TempDir(), "config.yml")
	const yaml = `
server:
  name: axis
notifications:
  slack:
    enabled: true
    webhook_url: "https://hooks.slack.test/services/T/B/X"
  slack_commands:
    enabled: true
    app_token: "xapp-test"
    bot_token: "xoxb-test"
    team_id: "T12345"
    allowed_users:
      - "U111"
    allowed_channels:
      - "C222"
    command:
      name: "/server-monitor"
    peers:
      - name: "atlas"
        url: "http://192.168.0.4:9109/metrics"
        auth_token: "atlas-metrics-secret"
    peer_timeout_seconds: 20
`
	if err := os.WriteFile(cfgPath, []byte(yaml), 0600); err != nil {
		t.Fatal(err)
	}
	cfg, err := LoadConfig(cfgPath)
	if err != nil {
		t.Fatal(err)
	}

	// Outgoing webhook settings keep working next to the command listener.
	if slack := cfg.Notifications.Slack; !slack.Enabled || slack.WebhookURL == "" {
		t.Error("legacy Slack webhook configuration was disturbed")
	}

	sc := cfg.Notifications.Commands
	if !sc.Enabled || sc.AppToken != "xapp-test" || sc.BotToken != "xoxb-test" || sc.TeamID != "T12345" {
		t.Fatalf("slack_commands identity settings were ignored: %+v", sc)
	}
	if len(sc.AllowedUsers) != 1 || sc.AllowedUsers[0] != "U111" {
		t.Errorf("allowed_users = %v", sc.AllowedUsers)
	}
	if len(sc.AllowedChans) != 1 || sc.AllowedChans[0] != "C222" {
		t.Errorf("allowed_channels = %v", sc.AllowedChans)
	}
	if sc.Command.Name != "/server-monitor" {
		t.Errorf("command name = %q", sc.Command.Name)
	}
	if len(sc.Peers) != 1 || sc.Peers[0].Name != "atlas" || sc.Peers[0].URL != "http://192.168.0.4:9109/metrics" || sc.Peers[0].AuthToken != "atlas-metrics-secret" {
		t.Errorf("peers = %+v", sc.Peers)
	}
	if sc.PeerTimeoutSec != 20 {
		t.Errorf("peer_timeout_seconds = %d", sc.PeerTimeoutSec)
	}
}

func TestSlackCommandsDefaults(t *testing.T) {
	cfgPath := filepath.Join(t.TempDir(), "config.yml")
	if err := os.WriteFile(cfgPath, []byte("server:\n  name: axis\n"), 0600); err != nil {
		t.Fatal(err)
	}
	cfg, err := LoadConfig(cfgPath)
	if err != nil {
		t.Fatal(err)
	}
	sc := cfg.Notifications.Commands
	if sc.Enabled {
		t.Error("slack commands must be opt-in")
	}
	if sc.Command.Name != "/server-monitor" {
		t.Errorf("default command name = %q", sc.Command.Name)
	}
	if sc.PeerTimeoutSec != 15 {
		t.Errorf("default peer timeout = %d", sc.PeerTimeoutSec)
	}

	// Zero/blank values from YAML fall back to defaults.
	cfg.Notifications.Commands.Command.Name = ""
	cfg.Notifications.Commands.PeerTimeoutSec = 0
	cfg.Notifications.Commands.PeerPurgeTimeoutSec = 0
	ValidateAndApplyDefaults(cfg)
	if cfg.Notifications.Commands.Command.Name != "/server-monitor" {
		t.Errorf("command name default not applied: %q", cfg.Notifications.Commands.Command.Name)
	}
	if cfg.Notifications.Commands.PeerTimeoutSec != 15 {
		t.Errorf("peer timeout default not applied: %d", cfg.Notifications.Commands.PeerTimeoutSec)
	}
	if cfg.Notifications.Commands.PeerPurgeTimeoutSec != 150 {
		t.Errorf("peer purge timeout default not applied: %d", cfg.Notifications.Commands.PeerPurgeTimeoutSec)
	}
}

func TestDiskPurgeConfigDefaultsAndYaml(t *testing.T) {
	def := DefaultConfig()
	if def.Health.Disk.Purge.Enabled {
		t.Error("disk purge must be opt-in")
	}
	if def.Health.Disk.Purge.TimeoutSeconds != 120 {
		t.Errorf("default timeout_seconds = %d, want 120", def.Health.Disk.Purge.TimeoutSeconds)
	}
	if def.Health.Disk.Purge.CooldownMinutes != 5 {
		t.Errorf("default cooldown_minutes = %d, want 5", def.Health.Disk.Purge.CooldownMinutes)
	}

	cfgPath := filepath.Join(t.TempDir(), "config.yml")
	const yaml = `
server:
  name: axis
health:
  disk:
    mount_point: "/"
    purge:
      enabled: true
      command:
        - "/usr/bin/tmutil"
        - "thinlocalsnapshots"
        - "/System/Volumes/Data"
        - "100000000000"
        - "4"
      timeout_seconds: 90
      cooldown_minutes: 0
notifications:
  slack_commands:
    peer_purge_timeout_seconds: 180
`
	if err := os.WriteFile(cfgPath, []byte(yaml), 0600); err != nil {
		t.Fatal(err)
	}
	cfg, err := LoadConfig(cfgPath)
	if err != nil {
		t.Fatal(err)
	}
	p := cfg.Health.Disk.Purge
	if !p.Enabled || len(p.Command) != 5 || p.Command[0] != "/usr/bin/tmutil" {
		t.Fatalf("unexpected purge config: %+v", p)
	}
	if p.TimeoutSeconds != 90 {
		t.Errorf("timeout_seconds = %d, want 90", p.TimeoutSeconds)
	}
	if p.CooldownMinutes != 0 {
		t.Errorf("explicit cooldown_minutes 0 was not preserved: got %d", p.CooldownMinutes)
	}
	if cfg.Notifications.Commands.PeerPurgeTimeoutSec != 180 {
		t.Errorf("peer_purge_timeout_seconds = %d, want 180", cfg.Notifications.Commands.PeerPurgeTimeoutSec)
	}

	// Negative / zero timeout falls back to defaults; negative cooldown falls back to default.
	cfg.Health.Disk.Purge.TimeoutSeconds = -10
	cfg.Health.Disk.Purge.CooldownMinutes = -1
	ValidateAndApplyDefaults(cfg)
	if cfg.Health.Disk.Purge.TimeoutSeconds != 120 {
		t.Errorf("timeout_seconds fallback = %d, want 120", cfg.Health.Disk.Purge.TimeoutSeconds)
	}
	if cfg.Health.Disk.Purge.CooldownMinutes != 5 {
		t.Errorf("cooldown_minutes fallback = %d, want 5", cfg.Health.Disk.Purge.CooldownMinutes)
	}
}

func TestConfigExampleYamlParsesCleanly(t *testing.T) {
	cfg, err := LoadConfig(filepath.Join("..", "..", "config.example.yml"))
	if err != nil {
		t.Fatalf("config.example.yml failed to load: %v", err)
	}
	if cfg.Health.Disk.Purge.Enabled {
		t.Error("config.example.yml must keep health.disk.purge.enabled false")
	}
	if cfg.Health.Disk.Purge.TimeoutSeconds != 120 || cfg.Health.Disk.Purge.CooldownMinutes != 5 {
		t.Errorf("unexpected purge defaults in config.example.yml: %+v", cfg.Health.Disk.Purge)
	}
	if cfg.Notifications.Commands.PeerPurgeTimeoutSec != 150 {
		t.Errorf("peer_purge_timeout_seconds = %d, want 150", cfg.Notifications.Commands.PeerPurgeTimeoutSec)
	}
}

func TestMetricsAPIConfigDefaultsAndYaml(t *testing.T) {
	def := DefaultConfig()
	if def.MetricsAPI.Enabled {
		t.Error("metrics_api must be opt-in")
	}
	if def.MetricsAPI.ListenAddr != "127.0.0.1:9109" {
		t.Errorf("default listen_addr = %q", def.MetricsAPI.ListenAddr)
	}

	cfgPath := filepath.Join(t.TempDir(), "config.yml")
	const yaml = `
server:
  name: atlas
metrics_api:
  enabled: true
  listen_addr: "0.0.0.0:9109"
  auth_token: "secret-token-123"
`
	if err := os.WriteFile(cfgPath, []byte(yaml), 0600); err != nil {
		t.Fatal(err)
	}
	cfg, err := LoadConfig(cfgPath)
	if err != nil {
		t.Fatal(err)
	}
	if !cfg.MetricsAPI.Enabled || cfg.MetricsAPI.ListenAddr != "0.0.0.0:9109" || cfg.MetricsAPI.AuthToken != "secret-token-123" {
		t.Fatalf("unexpected metrics_api config: %+v", cfg.MetricsAPI)
	}

	cfg.MetricsAPI.ListenAddr = ""
	ValidateAndApplyDefaults(cfg)
	if cfg.MetricsAPI.ListenAddr != "127.0.0.1:9109" {
		t.Errorf("listen_addr default not applied: %q", cfg.MetricsAPI.ListenAddr)
	}
}
