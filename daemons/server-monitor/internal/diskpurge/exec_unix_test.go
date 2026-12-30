//go:build unix

package diskpurge

import (
	"context"
	"strings"
	"testing"
	"time"
)

func TestDefaultCommandExecSIGTERMThenSIGKILLEscalation(t *testing.T) {
	t.Run("traps SIGTERM cleanly before escalation", func(t *testing.T) {
		ctx, cancel := context.WithTimeout(context.Background(), 150*time.Millisecond)
		defer cancel()

		out, _, err := defaultCommandExec(ctx, []string{
			"/bin/sh", "-c",
			"trap 'echo cleaned-up; exit 0' TERM; while true; do sleep 0.05; done",
		})
		if err != nil {
			// Command may still report context deadline exceeded when canceled after exit.
			t.Logf("canceled with err=%v", err)
		}
		if !strings.Contains(out, "cleaned-up") {
			t.Errorf("expected SIGTERM trap cleanup output, got %q", out)
		}
	})

	t.Run("escalates to SIGKILL when SIGTERM is ignored", func(t *testing.T) {
		origGrace := sigtermGracePeriod
		sigtermGracePeriod = 120 * time.Millisecond
		defer func() { sigtermGracePeriod = origGrace }()

		ctx, cancel := context.WithTimeout(context.Background(), 80*time.Millisecond)
		defer cancel()

		start := time.Now()
		_, _, err := defaultCommandExec(ctx, []string{
			"/bin/sh", "-c",
			"trap '' TERM; sleep 30 & wait",
		})
		elapsed := time.Since(start)
		if err == nil {
			t.Fatal("expected timeout error")
		}
		if elapsed > 2*time.Second {
			t.Fatalf("SIGKILL escalation took too long (%v)", elapsed)
		}
	})
}
