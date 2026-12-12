//go:build !darwin

package collector

import (
	"context"

	"github.com/jaewoook/server-monitor/internal/models"
)

// collectGPUUtilization is a no-op on non-Darwin platforms: GPU utilization
// telemetry is only implemented for the macOS Apple Silicon accelerator, and
// absence is reported through the explicit HasGPUUtil=false semantics.
func (c *Collector) collectGPUUtilization(_ context.Context, _ *models.SystemMetrics) {
}
