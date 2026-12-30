package main

import (
	"context"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"sync"
	"syscall"

	"github.com/jaewoook/server-monitor/internal/daemon"
	"github.com/jaewoook/server-monitor/internal/diskpurge"
	"github.com/jaewoook/server-monitor/internal/logger"
	"github.com/jaewoook/server-monitor/internal/metricsapi"
	"github.com/jaewoook/server-monitor/internal/notifier"
	"github.com/jaewoook/server-monitor/internal/slackcommands"
)

func runDaemon(args []string, stdout, stderr io.Writer, appCfg *appConfig) int {
	fs := flag.NewFlagSet("run", flag.ContinueOnError)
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

	appLogger, logCloser, err := logger.NewLogger(logger.Options{
		Enabled:    cfg.Logging.Enabled,
		FilePath:   cfg.Logging.FilePath,
		MaxSizeMB:  cfg.Logging.MaxSizeMB,
		MaxBackups: cfg.Logging.MaxBackups,
		Console:    cfg.Logging.Console,
	}, stdout)
	if err != nil {
		fmt.Fprintf(stderr, "failed to initialize logger: %v\n", err)
		return 1
	}
	defer func() {
		if logCloser != nil {
			_ = logCloser.Close()
		}
	}()

	daemonOpts := []daemon.Option{daemon.WithLogger(appLogger)}
	if appCfg != nil && appCfg.transport != nil {
		disp := notifier.NewDispatcherFromConfig(&cfg.Notifications, notifier.WithTransport(appCfg.transport))
		daemonOpts = append(daemonOpts, daemon.WithDispatcher(disp))
	}

	d, err := daemon.New(cfg, daemonOpts...)
	if err != nil {
		fmt.Fprintf(stderr, "failed to initialize daemon: %v\n", err)
		return 1
	}

	ctx := appCfg.ctx
	if ctx == nil {
		var cancel context.CancelFunc
		ctx, cancel = signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
		defer cancel()
	}

	var bgWG sync.WaitGroup
	purgeRunner := diskpurge.NewRunner(cfg)

	// Opt-in authenticated HTTP /metrics (and /purge) server (e.g. Atlas).
	// Runs alongside the monitoring loop and shuts down cleanly when ctx is canceled.
	if cfg.MetricsAPI.Enabled {
		bgWG.Add(1)
		go func() {
			defer bgWG.Done()
			if err := metricsapi.Run(ctx, cfg, appLogger, metricsapi.WithPurgeRunner(purgeRunner)); err != nil && ctx.Err() == nil {
				appLogger.Printf("[metrics-api] server stopped: %v", err)
			}
		}()
	}

	// Opt-in Slack Socket Mode slash-command listener (Axis). It runs
	// alongside the monitoring loop; outgoing webhook alerting is unaffected.
	if cfg.Notifications.Commands.Enabled {
		bgWG.Add(1)
		go func() {
			defer bgWG.Done()
			if err := slackcommands.Run(ctx, cfg, appLogger, slackcommands.WithPurgeRunner(purgeRunner)); err != nil && ctx.Err() == nil {
				appLogger.Printf("[slack-commands] listener stopped: %v", err)
			}
		}()
	}

	if err := d.Run(ctx); err != nil {
		bgWG.Wait()
		fmt.Fprintf(stderr, "daemon exited with error: %v\n", err)
		return 1
	}
	bgWG.Wait()
	return 0
}
