package config

import (
	"fmt"
	"os"
	"time"

	"gopkg.in/yaml.v3"

	"github.com/jaewoook/server-monitor/internal/models"
)

// DefaultConfigFilenames defines the canonical config file search order.
var DefaultConfigFilenames = []string{"config.yml", "config.yaml"}

// ServerConfig defines basic server identification and sampling rate.
type ServerConfig struct {
	Name                 string `yaml:"name"`
	CheckIntervalSeconds int    `yaml:"check_interval_seconds"`
}

// CPUSpikeConfig configures high CPU spike alerting.
type CPUSpikeConfig struct {
	Enabled          bool    `yaml:"enabled"`
	ThresholdPercent float64 `yaml:"threshold_percent"`
	SustainedSeconds int     `yaml:"sustained_seconds"`
	CooldownMinutes  int     `yaml:"cooldown_minutes"`
}

// CPUPlungeDropConfig configures abrupt CPU plunge drop alerting.
type CPUPlungeDropConfig struct {
	Enabled         bool    `yaml:"enabled"`
	DeltaPercent    float64 `yaml:"delta_percent"`
	FromMinPercent  float64 `yaml:"from_min_percent"`
	WindowSeconds   int     `yaml:"window_seconds"`
	CooldownMinutes int     `yaml:"cooldown_minutes"`
}

// CPUFloorDropConfig configures idle floor drop alerting.
type CPUFloorDropConfig struct {
	Enabled          bool    `yaml:"enabled"`
	ThresholdPercent float64 `yaml:"threshold_percent"`
	SustainedSeconds int     `yaml:"sustained_seconds"`
	CooldownMinutes  int     `yaml:"cooldown_minutes"`
}

// CPUConfig bundles CPU anomaly detection parameters.
type CPUConfig struct {
	Spike             CPUSpikeConfig      `yaml:"spike"`
	PlungeDrop        CPUPlungeDropConfig `yaml:"plunge_drop"`
	FloorDrop         CPUFloorDropConfig  `yaml:"floor_drop"`
	TopProcessesCount int                 `yaml:"top_processes_count"`
}

// MemoryHealthConfig configures memory usage alerting.
type MemoryHealthConfig struct {
	Enabled          bool    `yaml:"enabled"`
	ThresholdPercent float64 `yaml:"threshold_percent"`
	SustainedSeconds int     `yaml:"sustained_seconds"`
	CooldownMinutes  int     `yaml:"cooldown_minutes"`
}

// DiskPurgeConfig configures opt-in on-demand disk purge execution triggered
// via CLI (`server-monitor purge`), Slack (`/server-monitor purge`), or the
// authenticated peer HTTP `POST /purge` endpoint.
// CooldownMinutes defaults to 5 via DefaultConfig; an explicit 0 disables
// cooldown (matching LoggingConfig.MaxBackups), while negative values fall
// back to the default during ValidateAndApplyDefaults.
type DiskPurgeConfig struct {
	Enabled         bool     `yaml:"enabled"`
	Command         []string `yaml:"command"`
	TimeoutSeconds  int      `yaml:"timeout_seconds"`
	CooldownMinutes int      `yaml:"cooldown_minutes"`
}

// DiskHealthConfig configures disk usage alerting and optional disk purge.
type DiskHealthConfig struct {
	Enabled          bool            `yaml:"enabled"`
	ThresholdPercent float64         `yaml:"threshold_percent"`
	MountPoint       string          `yaml:"mount_point"`
	CooldownMinutes  int             `yaml:"cooldown_minutes"`
	Purge            DiskPurgeConfig `yaml:"purge"`
}

// TemperatureHealthConfig configures CPU and GPU thermal alerting.
type TemperatureHealthConfig struct {
	Enabled                     bool    `yaml:"enabled"`
	CPUThresholdCelsius         float64 `yaml:"cpu_threshold_celsius"`
	GPUThresholdCelsius         float64 `yaml:"gpu_threshold_celsius"`
	GPURecoveryThresholdCelsius float64 `yaml:"gpu_recovery_threshold_celsius,omitempty"`
	GPURecoverySustainedSeconds int     `yaml:"gpu_recovery_sustained_seconds,omitempty"`
	SustainedSeconds            int     `yaml:"sustained_seconds"`
	CooldownMinutes             int     `yaml:"cooldown_minutes"`
}

// HealthConfig bundles general system health checks.
type HealthConfig struct {
	Memory      MemoryHealthConfig      `yaml:"memory"`
	Disk        DiskHealthConfig        `yaml:"disk"`
	Temperature TemperatureHealthConfig `yaml:"temperature"`
}

// AlertingConfig defines global alert manager options.
type AlertingConfig struct {
	NotifyOnRecovery bool `yaml:"notify_on_recovery"`
	NotifyOnStartup  bool `yaml:"notify_on_startup"`
	NotifyOnShutdown bool `yaml:"notify_on_shutdown"`
}

// HeartbeatConfig configures dead-man's-switch aliveness pings.
type HeartbeatConfig struct {
	Enabled         bool   `yaml:"enabled"`
	URL             string `yaml:"url"`
	IntervalSeconds int    `yaml:"interval_seconds"`
}

// DigestConfig configures periodic health status summaries.
type DigestConfig struct {
	Enabled       bool `yaml:"enabled"`
	IntervalHours int  `yaml:"interval_hours"`
}

// TelegramConfig defines settings for Telegram bot notifications.
type TelegramConfig struct {
	Enabled  bool   `yaml:"enabled"`
	BotToken string `yaml:"bot_token"`
	ChatID   string `yaml:"chat_id"`
}

// DiscordConfig defines settings for Discord webhook notifications.
type DiscordConfig struct {
	Enabled    bool   `yaml:"enabled"`
	WebhookURL string `yaml:"webhook_url"`
}

// SlackConfig defines settings for Slack incoming webhooks.
type SlackConfig struct {
	Enabled    bool   `yaml:"enabled"`
	WebhookURL string `yaml:"webhook_url"`
}

// SlackSocketCommandConfig configures the inbound slash command name handled
// by the Socket Mode listener (e.g. "/server-monitor").
type SlackSocketCommandConfig struct {
	Name string `yaml:"name"`
}

// MetricsAPIConfig configures the opt-in authenticated HTTP /metrics server
// used to expose read-only host metrics to peer listeners on the LAN.
type MetricsAPIConfig struct {
	Enabled    bool   `yaml:"enabled"`
	ListenAddr string `yaml:"listen_addr"`
	AuthToken  string `yaml:"auth_token"`
}

// SlackSocketPeerConfig declares a trusted peer host that the Socket Mode
// listener queries for status readings over an authenticated HTTP /metrics
// endpoint. Peer URLs and tokens come only from operator-controlled YAML,
// never from Slack input.
type SlackSocketPeerConfig struct {
	Name      string `yaml:"name"`
	URL       string `yaml:"url"`
	AuthToken string `yaml:"auth_token"`
}

// SlackSocketConfig configures the opt-in Slack Socket Mode slash-command
// listener. It is independent from notifications.slack: outgoing webhook
// alerting keeps working whether or not commands are enabled.
type SlackSocketConfig struct {
	Enabled             bool                     `yaml:"enabled"`
	AppToken            string                   `yaml:"app_token"`
	BotToken            string                   `yaml:"bot_token"`
	TeamID              string                   `yaml:"team_id"`
	AllowedUsers        []string                 `yaml:"allowed_users"`
	AllowedChans        []string                 `yaml:"allowed_channels"`
	Command             SlackSocketCommandConfig `yaml:"command"`
	Peers               []SlackSocketPeerConfig  `yaml:"peers"`
	PeerTimeoutSec      int                      `yaml:"peer_timeout_seconds"`
	PeerPurgeTimeoutSec int                      `yaml:"peer_purge_timeout_seconds"`
}

// EmailConfig defines SMTP settings for email alerting.
type EmailConfig struct {
	Enabled   bool   `yaml:"enabled"`
	SMTPHost  string `yaml:"smtp_host"`
	SMTPPort  int    `yaml:"smtp_port"`
	UseTLS    bool   `yaml:"use_tls"`
	Username  string `yaml:"username"`
	Password  string `yaml:"password"`
	FromEmail string `yaml:"from_email"`
	ToEmail   string `yaml:"to_email"`
}

// WebhookConfig defines generic HTTP webhook notification settings.
type WebhookConfig struct {
	Enabled bool   `yaml:"enabled"`
	URL     string `yaml:"url"`
}

// NotificationsConfig bundles all supported notification channels.
type NotificationsConfig struct {
	Telegram TelegramConfig    `yaml:"telegram"`
	Discord  DiscordConfig     `yaml:"discord"`
	Slack    SlackConfig       `yaml:"slack"`
	Commands SlackSocketConfig `yaml:"slack_commands"`
	Email    EmailConfig       `yaml:"email"`
	Webhook  WebhookConfig     `yaml:"webhook"`
}

// LoggingConfig configures dedicated file logging and log rotation.
type LoggingConfig struct {
	Enabled    bool   `yaml:"enabled"`
	FilePath   string `yaml:"file_path"`
	MaxSizeMB  int    `yaml:"max_size_mb"`
	MaxBackups int    `yaml:"max_backups"`
	Console    bool   `yaml:"console"`
}

// Config represents the complete daemon configuration.
type Config struct {
	Server        ServerConfig        `yaml:"server"`
	CPU           CPUConfig           `yaml:"cpu"`
	Health        HealthConfig        `yaml:"health"`
	Alerting      AlertingConfig      `yaml:"alerting"`
	Heartbeat     HeartbeatConfig     `yaml:"heartbeat"`
	Digest        DigestConfig        `yaml:"digest"`
	MetricsAPI    MetricsAPIConfig    `yaml:"metrics_api"`
	Notifications NotificationsConfig `yaml:"notifications"`
	Logging       LoggingConfig       `yaml:"logging"`
}

// DefaultConfig returns a Config struct populated with sensible production defaults.
func DefaultConfig() *Config {
	return &Config{
		Server: ServerConfig{
			Name:                 "server",
			CheckIntervalSeconds: 5,
		},
		CPU: CPUConfig{
			Spike: CPUSpikeConfig{
				Enabled:          true,
				ThresholdPercent: 85.0,
				SustainedSeconds: 15,
				CooldownMinutes:  30,
			},
			PlungeDrop: CPUPlungeDropConfig{
				Enabled:         true,
				DeltaPercent:    40.0,
				FromMinPercent:  50.0,
				WindowSeconds:   15,
				CooldownMinutes: 15,
			},
			FloorDrop: CPUFloorDropConfig{
				Enabled:          false,
				ThresholdPercent: 5.0,
				SustainedSeconds: 30,
				CooldownMinutes:  30,
			},
			TopProcessesCount: 5,
		},
		Health: HealthConfig{
			Memory: MemoryHealthConfig{
				Enabled:          true,
				ThresholdPercent: 90.0,
				SustainedSeconds: 15,
				CooldownMinutes:  30,
			},
			Disk: DiskHealthConfig{
				Enabled:          true,
				ThresholdPercent: 85.0,
				MountPoint:       "/",
				CooldownMinutes:  60,
				Purge: DiskPurgeConfig{
					Enabled:         false,
					Command:         nil,
					TimeoutSeconds:  120,
					CooldownMinutes: 5,
				},
			},
			Temperature: TemperatureHealthConfig{
				Enabled:             true,
				CPUThresholdCelsius: 75.0,
				GPUThresholdCelsius: 75.0,
				SustainedSeconds:    30,
				CooldownMinutes:     30,
			},
		},
		Alerting: AlertingConfig{
			NotifyOnRecovery: true,
			NotifyOnStartup:  false,
			NotifyOnShutdown: true,
		},
		Heartbeat: HeartbeatConfig{
			Enabled:         false,
			URL:             "",
			IntervalSeconds: 60,
		},
		Digest: DigestConfig{
			Enabled:       false,
			IntervalHours: 24,
		},
		MetricsAPI: MetricsAPIConfig{
			Enabled:    false,
			ListenAddr: "127.0.0.1:9109",
			AuthToken:  "",
		},
		Notifications: NotificationsConfig{
			Telegram: TelegramConfig{
				Enabled:  false,
				BotToken: "",
				ChatID:   "",
			},
			Discord: DiscordConfig{
				Enabled:    false,
				WebhookURL: "",
			},
			Slack: SlackConfig{
				Enabled:    false,
				WebhookURL: "",
			},
			Commands: SlackSocketConfig{
				Enabled:             false,
				AppToken:            "",
				BotToken:            "",
				TeamID:              "",
				AllowedUsers:        nil,
				AllowedChans:        nil,
				Command:             SlackSocketCommandConfig{Name: "/server-monitor"},
				Peers:               nil,
				PeerTimeoutSec:      15,
				PeerPurgeTimeoutSec: 150,
			},
			Email: EmailConfig{
				Enabled:   false,
				SMTPHost:  "smtp.gmail.com",
				SMTPPort:  587,
				UseTLS:    true,
				Username:  "",
				Password:  "",
				FromEmail: "",
				ToEmail:   "",
			},
			Webhook: WebhookConfig{
				Enabled: false,
				URL:     "",
			},
		},
		Logging: LoggingConfig{
			Enabled:    true,
			FilePath:   "server-monitor.log",
			MaxSizeMB:  10,
			MaxBackups: 3,
			Console:    true,
		},
	}
}

// LoadConfig reads a YAML configuration file and applies defaults.
func LoadConfig(path string) (*Config, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("failed to read config file %q: %w", path, err)
	}

	cfg := DefaultConfig()
	if err := yaml.Unmarshal(data, cfg); err != nil {
		return nil, fmt.Errorf("failed to parse yaml config %q: %w", path, err)
	}

	ValidateAndApplyDefaults(cfg)

	return cfg, nil
}

func defaultInt(dst *int, fallback int) {
	if *dst <= 0 {
		*dst = fallback
	}
}

func defaultFloat(dst *float64, fallback float64) {
	if *dst <= 0 {
		*dst = fallback
	}
}

func defaultString(dst *string, fallback string) {
	if *dst == "" {
		*dst = fallback
	}
}

// ValidateAndApplyDefaults ensures required fields have valid fallback values
// sourced from DefaultConfig.
func ValidateAndApplyDefaults(cfg *Config) {
	def := DefaultConfig()

	defaultInt(&cfg.Server.CheckIntervalSeconds, def.Server.CheckIntervalSeconds)

	defaultFloat(&cfg.CPU.Spike.ThresholdPercent, def.CPU.Spike.ThresholdPercent)
	defaultInt(&cfg.CPU.Spike.SustainedSeconds, def.CPU.Spike.SustainedSeconds)
	defaultInt(&cfg.CPU.Spike.CooldownMinutes, def.CPU.Spike.CooldownMinutes)

	defaultFloat(&cfg.CPU.PlungeDrop.DeltaPercent, def.CPU.PlungeDrop.DeltaPercent)
	defaultFloat(&cfg.CPU.PlungeDrop.FromMinPercent, def.CPU.PlungeDrop.FromMinPercent)
	defaultInt(&cfg.CPU.PlungeDrop.WindowSeconds, def.CPU.PlungeDrop.WindowSeconds)
	defaultInt(&cfg.CPU.PlungeDrop.CooldownMinutes, def.CPU.PlungeDrop.CooldownMinutes)

	defaultFloat(&cfg.CPU.FloorDrop.ThresholdPercent, def.CPU.FloorDrop.ThresholdPercent)
	defaultInt(&cfg.CPU.FloorDrop.SustainedSeconds, def.CPU.FloorDrop.SustainedSeconds)
	defaultInt(&cfg.CPU.FloorDrop.CooldownMinutes, def.CPU.FloorDrop.CooldownMinutes)
	defaultInt(&cfg.CPU.TopProcessesCount, def.CPU.TopProcessesCount)

	defaultFloat(&cfg.Health.Memory.ThresholdPercent, def.Health.Memory.ThresholdPercent)
	defaultInt(&cfg.Health.Memory.SustainedSeconds, def.Health.Memory.SustainedSeconds)
	defaultInt(&cfg.Health.Memory.CooldownMinutes, def.Health.Memory.CooldownMinutes)

	defaultFloat(&cfg.Health.Disk.ThresholdPercent, def.Health.Disk.ThresholdPercent)
	defaultString(&cfg.Health.Disk.MountPoint, def.Health.Disk.MountPoint)
	defaultInt(&cfg.Health.Disk.CooldownMinutes, def.Health.Disk.CooldownMinutes)
	defaultInt(&cfg.Health.Disk.Purge.TimeoutSeconds, def.Health.Disk.Purge.TimeoutSeconds)
	// Explicit 0 disables cooldown; negative values fall back to default (matches Logging.MaxBackups).
	if cfg.Health.Disk.Purge.CooldownMinutes < 0 {
		cfg.Health.Disk.Purge.CooldownMinutes = def.Health.Disk.Purge.CooldownMinutes
	}

	defaultFloat(&cfg.Health.Temperature.CPUThresholdCelsius, def.Health.Temperature.CPUThresholdCelsius)
	defaultFloat(&cfg.Health.Temperature.GPUThresholdCelsius, def.Health.Temperature.GPUThresholdCelsius)
	temperature := &cfg.Health.Temperature
	if !(temperature.GPURecoveryThresholdCelsius > 0 && temperature.GPURecoveryThresholdCelsius < temperature.GPUThresholdCelsius &&
		temperature.GPURecoverySustainedSeconds > 0) {
		temperature.GPURecoveryThresholdCelsius = 0
		temperature.GPURecoverySustainedSeconds = 0
	}
	defaultInt(&cfg.Health.Temperature.SustainedSeconds, def.Health.Temperature.SustainedSeconds)
	defaultInt(&cfg.Health.Temperature.CooldownMinutes, def.Health.Temperature.CooldownMinutes)

	defaultInt(&cfg.Heartbeat.IntervalSeconds, def.Heartbeat.IntervalSeconds)
	defaultInt(&cfg.Digest.IntervalHours, def.Digest.IntervalHours)

	defaultString(&cfg.MetricsAPI.ListenAddr, def.MetricsAPI.ListenAddr)

	defaultString(&cfg.Notifications.Commands.Command.Name, def.Notifications.Commands.Command.Name)
	defaultInt(&cfg.Notifications.Commands.PeerTimeoutSec, def.Notifications.Commands.PeerTimeoutSec)
	defaultInt(&cfg.Notifications.Commands.PeerPurgeTimeoutSec, def.Notifications.Commands.PeerPurgeTimeoutSec)

	defaultString(&cfg.Logging.FilePath, def.Logging.FilePath)
	defaultInt(&cfg.Logging.MaxSizeMB, def.Logging.MaxSizeMB)
	if cfg.Logging.MaxBackups < 0 {
		cfg.Logging.MaxBackups = def.Logging.MaxBackups
	}
}

// RuleCooldowns returns the configured per-rule cooldown durations keyed by canonical rule ID.
func (c *Config) RuleCooldowns() map[string]time.Duration {
	if c == nil {
		return nil
	}
	return map[string]time.Duration{
		models.RuleCPUSpike:  time.Duration(c.CPU.Spike.CooldownMinutes) * time.Minute,
		models.RuleCPUPlunge: time.Duration(c.CPU.PlungeDrop.CooldownMinutes) * time.Minute,
		models.RuleCPUFloor:  time.Duration(c.CPU.FloorDrop.CooldownMinutes) * time.Minute,
		models.RuleMemory:    time.Duration(c.Health.Memory.CooldownMinutes) * time.Minute,
		models.RuleDisk:      time.Duration(c.Health.Disk.CooldownMinutes) * time.Minute,
		models.RuleCPUTemp:   time.Duration(c.Health.Temperature.CooldownMinutes) * time.Minute,
		models.RuleGPUTemp:   time.Duration(c.Health.Temperature.CooldownMinutes) * time.Minute,
	}
}
