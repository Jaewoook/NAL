//go:build darwin

package collector

import (
	"context"
	"testing"

	"github.com/jaewoook/server-monitor/internal/models"
)

func TestPurgeableCapacityDifference(t *testing.T) {
	// Axis readings from a single macOS Storage query.
	if got := estimatePurgeable(84_222_488_576, 188_836_335_050); got == nil || *got != 104_613_846_474 {
		t.Errorf("expected a 104613846474-byte estimate, got %v", got)
	}
	if got := estimatePurgeable(123, 123); got == nil || *got != 0 {
		t.Error("a genuine zero must be reported")
	}
	if estimatePurgeable(123, 122) != nil || estimatePurgeable(-1, 123) != nil {
		t.Error("invalid capacity readings must not underflow or fabricate an estimate")
	}
}

func TestPurgeableDarwinLazyPrimaryAndStatusSync(t *testing.T) {
	c := New(0, "/")
	var m models.SystemMetrics
	if err := c.collectPrimaryDisk(t.Context(), &m); err != nil {
		t.Fatal(err)
	}
	if m.DiskFailed || m.DiskTotalBytes == 0 {
		t.Fatal("ordinary disk statistics unavailable")
	}
	if m.DiskPurgeableBytes != nil {
		t.Fatalf("collectPrimaryDisk must stay lazy and omit purgeable on frequent ticks, got %d", *m.DiskPurgeableBytes)
	}

	c.PopulateAllDisks(t.Context(), &m)
	c.PopulatePrimaryPurgeable(t.Context(), &m)
	if m.DiskPurgeableBytes == nil {
		t.Skip("boot volume did not report an estimate within the optional probe budget")
	}
	i := models.PrimaryDiskIndex(m.Disks, m.DiskMountPoint, m.DiskTotalBytes)
	if i < 0 || m.Disks[i].PurgeableBytes == nil || *m.Disks[i].PurgeableBytes != *m.DiskPurgeableBytes {
		t.Fatalf("inconsistent primary estimate across disk views: %+v", m.Disks)
	}
	t.Logf("free %d B, purgeable %d B", m.DiskAvailableBytes, *m.DiskPurgeableBytes)
}

func TestPurgeableCancelledPreservesUsage(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	c := New(0, "/")
	var m models.SystemMetrics
	if err := c.collectPrimaryDisk(ctx, &m); err != nil {
		t.Fatal(err)
	}
	c.PopulatePurgeable(ctx, &m)
	if m.DiskPurgeableBytes != nil || m.DiskFailed || m.DiskTotalBytes == 0 {
		t.Fatalf("optional estimate affected disk usage: %+v", m)
	}
}

func TestPurgeableRejectsNULMount(t *testing.T) {
	if got := diskPurgeable(t.Context(), "/\x00invalid"); got != nil {
		t.Fatalf("expected nil for mount containing NUL byte, got %d", *got)
	}
}
