package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"time"

	"github.com/jaewoook/server-monitor/internal/collector"
	"github.com/jaewoook/server-monitor/internal/metricsapi"
)

// runMetrics prints a single JSON object with current point-in-time readings
// to stdout. Diagnostics go to stderr and partial readings still produce valid
// JSON matching the authenticated HTTP /metrics payload contract.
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

	payload := metricsapi.FromSystemMetrics(cfg.Server.Name, metrics)
	enc := json.NewEncoder(stdout)
	if err := enc.Encode(payload); err != nil {
		fmt.Fprintf(stderr, "failed to encode metrics: %v\n", err)
		return 1
	}
	return 0
}
