//go:build !darwin

package collector

import (
	"context"

	"github.com/jaewoook/server-monitor/internal/models"
)

func diskPurgeable(context.Context, string) *uint64 { return nil }

func populateSecondaryPurgeable(context.Context, *models.SystemMetrics) {}
