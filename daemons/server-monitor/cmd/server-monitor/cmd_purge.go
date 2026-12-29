package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"math"
	"os"
	"os/signal"
	"strings"
	"syscall"

	"github.com/jaewoook/server-monitor/internal/diskpurge"
	"github.com/jaewoook/server-monitor/internal/models"
)

// runPurge executes the host's configured health.disk.purge command locally
// and prints a human-readable summary (or JSON with -json).
func runPurge(args []string, stdout, stderr io.Writer, appCfg *appConfig) int {
	fs := flag.NewFlagSet("purge", flag.ContinueOnError)
	fs.SetOutput(stderr)
	configPath := fs.String("config", "", "Path to configuration file")
	asJSON := fs.Bool("json", false, "Print purge result as JSON")
	if err := fs.Parse(args); err != nil {
		return 1
	}
	if fs.NArg() > 0 {
		fmt.Fprintf(stderr, "unexpected arguments %q: 'server-monitor purge' runs locally on this host\n", strings.Join(fs.Args(), " "))
		return 1
	}

	cfg, err := resolveConfig(*configPath)
	if err != nil {
		fmt.Fprintf(stderr, "failed to load configuration: %v\n", err)
		return 1
	}

	var ctx context.Context
	if appCfg != nil && appCfg.ctx != nil {
		ctx = appCfg.ctx
	} else {
		var cancel context.CancelFunc
		ctx, cancel = signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
		defer cancel()
	}

	runner := diskpurge.NewRunner(cfg)
	res := runner.Run(ctx)

	if *asJSON {
		enc := json.NewEncoder(stdout)
		if err := enc.Encode(res); err != nil {
			fmt.Fprintf(stderr, "failed to encode purge result: %v\n", err)
			return 1
		}
	} else {
		printPurgeReport(stdout, res)
	}

	if res.Status != diskpurge.StatusOK {
		return 1
	}
	return 0
}

func printPurgeReport(w io.Writer, res diskpurge.Result) {
	fmt.Fprintln(w, "=== Server Monitor: Disk Purge ===")
	fmt.Fprintf(w, "Server:   %s\n", res.Hostname)
	fmt.Fprintf(w, "Status:   %s\n", res.Status)
	if res.DurationMs > 0 {
		fmt.Fprintf(w, "Duration: %s\n", formatCLIDuration(res.DurationMs))
	}
	if res.Message != "" {
		fmt.Fprintf(w, "Message:  %s\n", res.Message)
	}

	mount := res.MountPoint
	if mount == "" {
		mount = "/"
	}
	if res.Before != nil && res.After != nil {
		fmt.Fprintf(w, "Disk (%s): %.1f%% -> %.1f%% (%s, %s free)\n",
			mount,
			res.Before.UsedPercent,
			res.After.UsedPercent,
			formatCLIFreedDelta(res.FreedBytes),
			models.FormatBytes(res.After.AvailableBytes),
		)
	} else if res.After != nil {
		fmt.Fprintf(w, "Disk (%s): %.1f%% (%s free)\n",
			mount,
			res.After.UsedPercent,
			models.FormatBytes(res.After.AvailableBytes),
		)
	}
	if res.Output != "" {
		fmt.Fprintf(w, "\n[Command Output]\n%s\n", res.Output)
	}
}

func formatCLIDuration(ms int64) string {
	if ms < 1000 {
		return fmt.Sprintf("%dms", ms)
	}
	if ms < 60_000 {
		return fmt.Sprintf("%.1fs", float64(ms)/1000.0)
	}
	return models.FormatUptime(uint64(ms / 1000))
}

func formatCLIFreedDelta(delta int64) string {
	switch {
	case delta > 0:
		return fmt.Sprintf("%s freed", models.FormatBytes(uint64(delta)))
	case delta == 0:
		return "0 B freed"
	case delta == math.MinInt64:
		return fmt.Sprintf("-%s net", models.FormatBytes(uint64(math.MaxInt64)))
	default:
		return fmt.Sprintf("-%s net", models.FormatBytes(uint64(-delta)))
	}
}
