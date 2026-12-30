package models

import (
	"time"
)

// UserAgent is the HTTP User-Agent string sent by outbound requests.
const UserAgent = "server-monitor/1.0"

// AlertLevel represents the severity or state of an alert.
type AlertLevel string

const (
	AlertLevelInfo     AlertLevel = "INFO"
	AlertLevelWarning  AlertLevel = "WARNING"
	AlertLevelCritical AlertLevel = "CRITICAL"
	AlertLevelResolved AlertLevel = "RESOLVED"
)

// ProcessInfo captures information about a running process.
type ProcessInfo struct {
	PID           int32   `json:"pid" yaml:"pid"`
	Name          string  `json:"name" yaml:"name"`
	CPUPercent    float64 `json:"cpu_percent" yaml:"cpu_percent"`
	MemoryPercent float32 `json:"memory_percent" yaml:"memory_percent"`
}

// DiskUsage captures capacity and utilization for a single mounted filesystem.
type DiskUsage struct {
	MountPoint     string  `json:"mount_point" yaml:"mount_point"`
	Device         string  `json:"device,omitempty" yaml:"device,omitempty"`
	Fstype         string  `json:"fstype,omitempty" yaml:"fstype,omitempty"`
	TotalBytes     uint64  `json:"total_bytes" yaml:"total_bytes"`
	UsedBytes      uint64  `json:"used_bytes" yaml:"used_bytes"`
	AvailableBytes uint64  `json:"available_bytes" yaml:"available_bytes"`
	PurgeableBytes *uint64 `json:"purgeable_bytes,omitempty" yaml:"purgeable_bytes,omitempty"`
	UsedPercent    float64 `json:"used_percent" yaml:"used_percent"`
}

// SystemMetrics captures point-in-time system resource utilization and telemetry.
type SystemMetrics struct {
	Timestamp      time.Time     `json:"timestamp" yaml:"timestamp"`
	CPUPercent     float64       `json:"cpu_percent" yaml:"cpu_percent"`
	MemoryPercent  float64       `json:"memory_percent" yaml:"memory_percent"`
	DiskPercent    float64       `json:"disk_percent" yaml:"disk_percent"`
	CPUFailed      bool          `json:"cpu_failed,omitempty" yaml:"cpu_failed,omitempty"`
	MemoryFailed   bool          `json:"memory_failed,omitempty" yaml:"memory_failed,omitempty"`
	DiskFailed     bool          `json:"disk_failed,omitempty" yaml:"disk_failed,omitempty"`
	CPUTempCelsius float64       `json:"cpu_temp_celsius" yaml:"cpu_temp_celsius"`
	GPUTempCelsius float64       `json:"gpu_temp_celsius" yaml:"gpu_temp_celsius"`
	HasCPUTemp     bool          `json:"has_cpu_temp" yaml:"has_cpu_temp"`
	HasGPUTemp     bool          `json:"has_gpu_temp" yaml:"has_gpu_temp"`
	Load1          float64       `json:"load_1" yaml:"load_1"`
	Load5          float64       `json:"load_5" yaml:"load_5"`
	Load15         float64       `json:"load_15" yaml:"load_15"`
	UptimeSeconds  uint64        `json:"uptime_seconds" yaml:"uptime_seconds"`
	TopProcesses   []ProcessInfo `json:"top_processes,omitempty" yaml:"top_processes,omitempty"`

	// MemoryUsedBytes/MemoryTotalBytes carry RAM capacity alongside the usage
	// percentage when the platform exposes it. Zero means unavailable.
	MemoryUsedBytes  uint64 `json:"memory_used_bytes,omitempty" yaml:"memory_used_bytes,omitempty"`
	MemoryTotalBytes uint64 `json:"memory_total_bytes,omitempty" yaml:"memory_total_bytes,omitempty"`

	// Disk capacity for the configured primary mount point and all local
	// mounted filesystems. A nil purgeable estimate is unavailable, while
	// a measured zero means no additional capacity is expected.
	DiskMountPoint     string      `json:"disk_mount_point,omitempty" yaml:"disk_mount_point,omitempty"`
	DiskUsedBytes      uint64      `json:"disk_used_bytes,omitempty" yaml:"disk_used_bytes,omitempty"`
	DiskTotalBytes     uint64      `json:"disk_total_bytes,omitempty" yaml:"disk_total_bytes,omitempty"`
	DiskAvailableBytes uint64      `json:"disk_available_bytes,omitempty" yaml:"disk_available_bytes,omitempty"`
	DiskPurgeableBytes *uint64     `json:"disk_purgeable_bytes,omitempty" yaml:"disk_purgeable_bytes,omitempty"`
	Disks              []DiskUsage `json:"disks,omitempty" yaml:"disks,omitempty"`

	// GPU utilization (macOS accelerator telemetry). GPUFailed marks an
	// attempted-but-failed read so on-demand status can report an explicit
	// error instead of an "unavailable" reading.
	GPUPercent float64 `json:"gpu_percent" yaml:"gpu_percent"`
	HasGPUUtil bool    `json:"has_gpu_util" yaml:"has_gpu_util"`
	GPUFailed  bool    `json:"gpu_failed,omitempty" yaml:"gpu_failed,omitempty"`
}

// RawConditionEvent represents an evaluation outcome from the anomaly detector.
type RawConditionEvent struct {
	RuleName       string        `json:"rule_name" yaml:"rule_name"`
	IsActive       bool          `json:"is_active" yaml:"is_active"`
	Level          AlertLevel    `json:"level" yaml:"level"`
	CurrentValue   float64       `json:"current_value" yaml:"current_value"`
	ThresholdValue float64       `json:"threshold_value" yaml:"threshold_value"`
	Unit           string        `json:"unit,omitempty" yaml:"unit,omitempty"`
	Message        string        `json:"message" yaml:"message"`
	TopProcesses   []ProcessInfo `json:"top_processes,omitempty" yaml:"top_processes,omitempty"`
}

// PurgeableEstimate is additional space macOS expects to reclaim on one mount.
type PurgeableEstimate struct {
	MountPoint string
	Bytes      uint64
}

// Alert represents an actionable notification emitted by the alert manager.
type Alert struct {
	Title          string        `json:"title" yaml:"title"`
	Message        string        `json:"message" yaml:"message"`
	Level          AlertLevel    `json:"level" yaml:"level"`
	MetricName     string        `json:"metric_name" yaml:"metric_name"`
	CurrentValue   float64       `json:"current_value" yaml:"current_value"`
	ThresholdValue float64       `json:"threshold_value" yaml:"threshold_value"`
	Unit           string        `json:"unit,omitempty" yaml:"unit,omitempty"`
	CPUTempCelsius float64       `json:"cpu_temp_celsius,omitempty" yaml:"cpu_temp_celsius,omitempty"`
	GPUTempCelsius float64       `json:"gpu_temp_celsius,omitempty" yaml:"gpu_temp_celsius,omitempty"`
	HasCPUTemp     bool          `json:"has_cpu_temp,omitempty" yaml:"has_cpu_temp,omitempty"`
	HasGPUTemp     bool          `json:"has_gpu_temp,omitempty" yaml:"has_gpu_temp,omitempty"`
	Timestamp      time.Time     `json:"timestamp" yaml:"timestamp"`
	Hostname       string        `json:"hostname" yaml:"hostname"`
	TopProcesses   []ProcessInfo `json:"top_processes,omitempty" yaml:"top_processes,omitempty"`

	// Extra Slack context for disk alerts, excluded from webhook payloads.
	Purgeable *PurgeableEstimate `json:"-" yaml:"-"`
}

// SetPurgeable attaches optional disk context without changing the message
// shared with other notification channels.
func (a *Alert) SetPurgeable(mount string, bytes *uint64) {
	if a != nil && bytes != nil {
		a.Purgeable = &PurgeableEstimate{MountPoint: mount, Bytes: *bytes}
	}
}

// EffectiveUnit returns the alert's unit, falling back to rule metadata or "%".
func (a *Alert) EffectiveUnit() string {
	if a != nil && a.Unit != "" {
		return a.Unit
	}
	if a != nil {
		if meta, ok := LookupRuleMeta(a.MetricName); ok && meta.Unit != "" {
			return meta.Unit
		}
	}
	return "%"
}
