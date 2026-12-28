package main

import (
	"context"
	"flag"
	"fmt"
	"io"
	"strings"
	"time"

	"github.com/jaewoook/server-monitor/internal/collector"
	"github.com/jaewoook/server-monitor/internal/config"
	"github.com/jaewoook/server-monitor/internal/detector"
	"github.com/jaewoook/server-monitor/internal/models"
)

func runCheck(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("check", flag.ContinueOnError)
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

	c := collector.New(cfg.CPU.TopProcessesCount, cfg.Health.Disk.MountPoint)
	c.SetCPUSampleInterval(200 * time.Millisecond)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	metrics, collectErr := c.CollectContext(ctx)
	if collectErr != nil {
		fmt.Fprintf(stderr, "warning: partial metric collection: %v\n", collectErr)
	}
	if metrics == nil {
		fmt.Fprintln(stderr, "failed to collect metrics")
		return 1
	}
	c.PopulateAllDisks(ctx, metrics)

	events := detector.New(cfg).Evaluate(metrics)
	printHealthReport(stdout, cfg, metrics, events)
	if collectErr != nil {
		return 1
	}
	return 0
}

func printHealthReport(w io.Writer, cfg *config.Config, metrics *models.SystemMetrics, events []models.RawConditionEvent) {
	fmt.Fprintln(w, "=== Server Monitor: System Health Check ===")
	fmt.Fprintf(w, "Server:    %s\n", cfg.Server.Name)
	fmt.Fprintf(w, "Timestamp: %s\n", metrics.Timestamp.Format("2006-01-02 15:04:05 MST"))
	fmt.Fprintf(w, "Uptime:    %s\n\n", models.FormatUptime(metrics.UptimeSeconds))

	fmt.Fprintln(w, "[System Metrics]")
	fmt.Fprintf(w, "  CPU Utilization:    %.1f%%\n", metrics.CPUPercent)
	if metrics.HasCPUTemp {
		fmt.Fprintf(w, "  CPU Temperature:    %.1f°C\n", metrics.CPUTempCelsius)
	}
	if metrics.HasGPUTemp {
		fmt.Fprintf(w, "  GPU Temperature:    %.1f°C\n", metrics.GPUTempCelsius)
	}
	fmt.Fprintf(w, "  Memory Utilization: %.1f%%\n", metrics.MemoryPercent)
	mount := metrics.DiskMountPoint
	if mount == "" {
		mount = strings.TrimSpace(cfg.Health.Disk.MountPoint)
	}
	if mount == "" {
		mount = "/"
	}
	switch {
	case metrics.DiskFailed:
		fmt.Fprintf(w, "  Disk Utilization:   error (collection failed) (%s)\n", mount)
	case metrics.DiskTotalBytes > 0:
		fmt.Fprintf(w, "  Disk Utilization:   %.1f%% (%s: %s / %s, %s free)\n",
			metrics.DiskPercent, mount,
			models.FormatBytes(metrics.DiskUsedBytes),
			models.FormatBytes(metrics.DiskTotalBytes),
			models.FormatBytes(metrics.DiskAvailableBytes))
	default:
		fmt.Fprintf(w, "  Disk Utilization:   %.1f%% (%s)\n", metrics.DiskPercent, mount)
	}
	fmt.Fprintf(w, "  Load Averages:      %.2f (1m), %.2f (5m), %.2f (15m)\n\n", metrics.Load1, metrics.Load5, metrics.Load15)

	primaryIdx := models.PrimaryDiskIndex(metrics.Disks, mount, metrics.DiskTotalBytes)
	showDiskTable := len(metrics.Disks) > 1 ||
		(metrics.DiskFailed && len(metrics.Disks) > 0) ||
		(len(metrics.Disks) == 1 && primaryIdx != 0)
	if showDiskTable {
		mountWidth := 12
		for _, d := range metrics.Disks {
			if len(d.MountPoint) > mountWidth {
				mountWidth = len(d.MountPoint)
			}
		}
		fmt.Fprintln(w, "[Disk Space Usage]")
		for _, d := range metrics.Disks {
			if d.Fstype != "" {
				fmt.Fprintf(w, "  %-*s  %5.1f%%  %s / %s (%s free) [%s]\n",
					mountWidth, d.MountPoint, d.UsedPercent,
					models.FormatBytes(d.UsedBytes),
					models.FormatBytes(d.TotalBytes),
					models.FormatBytes(d.AvailableBytes),
					d.Fstype)
			} else {
				fmt.Fprintf(w, "  %-*s  %5.1f%%  %s / %s (%s free)\n",
					mountWidth, d.MountPoint, d.UsedPercent,
					models.FormatBytes(d.UsedBytes),
					models.FormatBytes(d.TotalBytes),
					models.FormatBytes(d.AvailableBytes))
			}
		}
		fmt.Fprintln(w)
	}

	if table := models.FormatProcessesTable(metrics.TopProcesses); table != "" {
		fmt.Fprintln(w, "[Top Processes by CPU]")
		for _, line := range strings.Split(table, "\n") {
			fmt.Fprintf(w, "  %s\n", line)
		}
		fmt.Fprintln(w)
	}

	fmt.Fprintln(w, "[Rule Evaluations]")
	if len(events) == 0 {
		fmt.Fprintln(w, "  Status: OK (no alerts triggered)")
		return
	}
	for _, ev := range events {
		fmt.Fprintf(w, "  [TRIGGERED] %s: %s\n", ev.RuleName, ev.Message)
	}
}
