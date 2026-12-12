package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"time"

	"github.com/jaewoook/server-monitor/internal/collector"
	"github.com/jaewoook/server-monitor/internal/config"
	"github.com/jaewoook/server-monitor/internal/models"
)

// metricsPayload is the machine-readable contract between the metrics CLI and
// the Slack status listener (directly on the local host, or over the fixed
// read-only SSH command for remote peers). Field names are stable API: peers
// may run different binary builds.
type metricsPayload struct {
	Hostname         string  `json:"hostname"`
	Timestamp        string  `json:"timestamp"`
	CPUPercent       float64 `json:"cpu_percent"`
	CPUFailed        bool    `json:"cpu_failed,omitempty"`
	MemoryPercent    float64 `json:"memory_percent"`
	MemoryUsedBytes  uint64  `json:"memory_used_bytes,omitempty"`
	MemoryTotalBytes uint64  `json:"memory_total_bytes,omitempty"`
	MemoryFailed     bool    `json:"memory_failed,omitempty"`
	CPUTempCelsius   float64 `json:"cpu_temp_celsius,omitempty"`
	HasCPUTemp       bool    `json:"has_cpu_temp"`
	GPUTempCelsius   float64 `json:"gpu_temp_celsius,omitempty"`
	HasGPUTemp       bool    `json:"has_gpu_temp"`
	GPUPercent       float64 `json:"gpu_percent,omitempty"`
	HasGPUUtil       bool    `json:"has_gpu_util"`
	GPUFailed        bool    `json:"gpu_failed,omitempty"`
	UptimeSeconds    uint64  `json:"uptime_seconds"`
	Load1            float64 `json:"load_1"`
	Load5            float64 `json:"load_5"`
	Load15           float64 `json:"load_15"`
}

func metricsPayloadFrom(cfg *config.Config, m *models.SystemMetrics) metricsPayload {
	return metricsPayload{
		Hostname:         cfg.Server.Name,
		Timestamp:        m.Timestamp.Format(time.RFC3339),
		CPUPercent:       m.CPUPercent,
		CPUFailed:        m.CPUFailed,
		MemoryPercent:    m.MemoryPercent,
		MemoryUsedBytes:  m.MemoryUsedBytes,
		MemoryTotalBytes: m.MemoryTotalBytes,
		MemoryFailed:     m.MemoryFailed,
		CPUTempCelsius:   m.CPUTempCelsius,
		HasCPUTemp:       m.HasCPUTemp,
		GPUTempCelsius:   m.GPUTempCelsius,
		HasGPUTemp:       m.HasGPUTemp,
		GPUPercent:       m.GPUPercent,
		HasGPUUtil:       m.HasGPUUtil,
		GPUFailed:        m.GPUFailed,
		UptimeSeconds:    m.UptimeSeconds,
		Load1:            m.Load1,
		Load5:            m.Load5,
		Load15:           m.Load15,
	}
}

// runMetrics prints a single JSON object with current point-in-time readings
// to stdout. It is the fixed, read-only command the Slack status feature runs
// on peer hosts over SSH, so diagnostics must never leak into stdout; all
// errors go to stderr and partial readings still produce valid JSON.
func runMetrics(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("metrics", flag.ContinueOnError)
	fs.SetOutput(stderr)
	configPath := fs.String("config", "", "Path to configuration file")
	if err := fs.Parse(args); err != nil {
		return 1
	}

	cfg, err := resolveConfig(*configPath)
	if err != nil {
		fmt.Fprintf(stderr, "failed to load configuration: %v\n", err)
		return 1
	}

	c := collector.New(0, cfg.Health.Disk.MountPoint)
	c.SetCPUSampleInterval(200 * time.Millisecond)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	metrics, collectErr := c.CollectStatusContext(ctx)
	if collectErr != nil {
		// Partial metrics are still meaningful: report them and keep the
		// per-subsystem failure flags in the payload.
		fmt.Fprintf(stderr, "warning: partial metric collection: %v\n", collectErr)
	}
	if metrics == nil {
		fmt.Fprintln(stderr, "failed to collect metrics")
		return 1
	}

	payload := metricsPayloadFrom(cfg, metrics)
	enc := json.NewEncoder(stdout)
	if err := enc.Encode(payload); err != nil {
		fmt.Fprintf(stderr, "failed to encode metrics: %v\n", err)
		return 1
	}
	return 0
}
