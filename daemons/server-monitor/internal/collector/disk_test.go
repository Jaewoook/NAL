package collector

import (
	"context"
	"errors"
	"math"
	"testing"

	"github.com/shirou/gopsutil/v4/disk"

	"github.com/jaewoook/server-monitor/internal/models"
)

func TestPurgeableOnPrimarySubdirectory(t *testing.T) {
	const total = 100 << 30
	m := &models.SystemMetrics{
		DiskMountPoint: "/volume2/docker", DiskTotalBytes: total, DiskPercent: 90,
		DiskAvailableBytes: 10 << 30, DiskPurgeableBytes: new(uint64(15 << 30)),
	}
	c := New(0, m.DiskMountPoint)
	c.populateAllDisksWith(t.Context(), m,
		func(context.Context, bool) ([]disk.PartitionStat, error) {
			return []disk.PartitionStat{{Mountpoint: "/volume2"}, {Mountpoint: "/"}}, nil
		},
		func(_ context.Context, mp string) (*disk.UsageStat, error) {
			return &disk.UsageStat{Path: mp, Total: total, UsedPercent: 90, Free: 10 << 30}, nil
		},
	)
	if len(m.Disks) != 2 || m.Disks[0].MountPoint != "/volume2" ||
		m.Disks[0].PurgeableBytes == nil || *m.Disks[0].PurgeableBytes != 15<<30 ||
		m.Disks[1].PurgeableBytes != nil {
		t.Fatalf("primary estimate was lost or copied to a different volume: %+v", m.Disks)
	}
}

func TestCollectAndPopulateDisksFiltersAndDeduplicates(t *testing.T) {
	// Include leading/trailing spaces and trailing slash to verify normalization.
	c := New(0, " /volume2/ ")

	partitions := []disk.PartitionStat{
		{Device: "rootfs", Mountpoint: "/", Fstype: "rootfs"},
		{Device: "/dev/md0", Mountpoint: "/", Fstype: "ext4"},
		{Device: "/volume2/@encrypted@", Mountpoint: "/volume2/encrypted", Fstype: "ecryptfs"},
		{Device: "gvfsd-fuse", Mountpoint: "/mnt/gvfs", Fstype: "fuse.gvfsd-fuse"},
		{Device: "/dev/mapper/vg1-vol2", Mountpoint: "/volume2/@docker/btrfs", Fstype: "btrfs"},
		{Device: "/dev/mapper/vg1-vol2", Mountpoint: "/volume2", Fstype: "btrfs"},
		{Device: "/dev/mapper/vg1-vol1", Mountpoint: "/volume1", Fstype: "btrfs"},
		{Device: "tmpfs", Mountpoint: "/run", Fstype: "tmpfs"},
		{Device: "devtmpfs", Mountpoint: "/dev", Fstype: "devtmpfs"},
		{Device: "overlay", Mountpoint: "/var/lib/docker/overlay2/abc/merged", Fstype: "overlay"},
		{Device: "/dev/loop0", Mountpoint: "/snap/core22/1", Fstype: "squashfs"},
		{Device: "/dev/disk3s5", Mountpoint: "/System/Volumes/Data", Fstype: "apfs"},
		{Device: "/dev/disk3s6", Mountpoint: "/System/Volumes/VM", Fstype: "apfs"},
		{Device: "/dev/disk5s1", Mountpoint: "/Library/Developer/CoreSimulator/Volumes/iOS_21A", Fstype: "apfs", Opts: []string{"ro", "nobrowse"}},
		{Device: "/dev/disk6s1", Mountpoint: "/Volumes/HiddenBackup", Fstype: "apfs", Opts: []string{"nobrowse"}},
		{Device: "/dev/disk7s1", Mountpoint: "/System/Cryptexes/OS", Fstype: "apfs"},
		{Device: "192.168.0.5:/export", Mountpoint: "/mnt/nfs", Fstype: "nfs4"},
		{Device: "/dev/sda1", Mountpoint: "/mnt/zero", Fstype: "ext4"},
		{Device: "/dev/sdb1", Mountpoint: "/mnt/unreadable", Fstype: "ext4"},
	}

	usages := map[string]*disk.UsageStat{
		"/": {
			Path: "/", Fstype: "ext4",
			Total: 100 * 1024 * 1024 * 1024, Used: 40 * 1024 * 1024 * 1024, Free: 60 * 1024 * 1024 * 1024, UsedPercent: 40.0,
		},
		"/volume2": {
			Path: "/volume2", Fstype: "btrfs",
			Total: 8000 * 1024 * 1024 * 1024, Used: 2000 * 1024 * 1024 * 1024, Free: 6000 * 1024 * 1024 * 1024, UsedPercent: 25.0,
		},
		"/volume1": {
			Path: "/volume1", Fstype: "btrfs",
			Total: 4000 * 1024 * 1024 * 1024, Used: 1000 * 1024 * 1024 * 1024, Free: 3000 * 1024 * 1024 * 1024, UsedPercent: 25.0,
		},
		"/mnt/zero": {
			Path: "/mnt/zero", Fstype: "ext4",
			Total: 0, Used: 0, Free: 0, UsedPercent: 0,
		},
	}

	usageFn := func(_ context.Context, path string) (*disk.UsageStat, error) {
		if u, ok := usages[path]; ok {
			return u, nil
		}
		return nil, errors.New("permission denied")
	}

	m := &models.SystemMetrics{}
	if err := c.collectPrimaryDiskWith(context.Background(), m, usageFn); err != nil {
		t.Fatalf("unexpected primary error: %v", err)
	}
	if m.DiskFailed {
		t.Fatal("expected DiskFailed=false")
	}
	if m.DiskMountPoint != "/volume2" || m.DiskPercent != 25.0 ||
		m.DiskTotalBytes != usages["/volume2"].Total ||
		m.DiskUsedBytes != usages["/volume2"].Used ||
		m.DiskAvailableBytes != usages["/volume2"].Free {
		t.Fatalf("unexpected primary disk fields: %+v", m)
	}
	if len(m.Disks) != 0 {
		t.Fatalf("collectPrimaryDiskWith should not enumerate all mounts, got %+v", m.Disks)
	}

	c.populateAllDisksWith(
		context.Background(),
		m,
		func(context.Context, bool) ([]disk.PartitionStat, error) { return partitions, nil },
		usageFn,
	)

	// Expect primary mount (/volume2) first, then /, then /volume1.
	if len(m.Disks) != 3 {
		t.Fatalf("expected 3 disks, got %d: %+v", len(m.Disks), m.Disks)
	}
	wantOrder := []string{"/volume2", "/", "/volume1"}
	for i, want := range wantOrder {
		if m.Disks[i].MountPoint != want {
			t.Errorf("Disks[%d].MountPoint = %q, want %q (all: %+v)", i, m.Disks[i].MountPoint, want, m.Disks)
		}
	}
	if m.Disks[0].Device != "/dev/mapper/vg1-vol2" || m.Disks[0].Fstype != "btrfs" {
		t.Errorf("unexpected primary disk metadata: %+v", m.Disks[0])
	}
	if m.Disks[1].Device != "/dev/md0" || m.Disks[1].Fstype != "ext4" {
		t.Errorf("expected /dev/md0 (ext4) on '/', not rootfs: %+v", m.Disks[1])
	}
}

func TestPopulateAllDisksSubdirPrimaryNotDuplicated(t *testing.T) {
	c := New(0, "/volume2/docker")
	m := &models.SystemMetrics{}

	const volTotal = 8000 * 1024 * 1024 * 1024
	usageFn := func(_ context.Context, path string) (*disk.UsageStat, error) {
		switch path {
		case "/volume2/docker", "/volume2":
			return &disk.UsageStat{
				Path: path, Fstype: "btrfs",
				Total: volTotal, Used: 2000 * 1024 * 1024 * 1024, Free: 6000 * 1024 * 1024 * 1024, UsedPercent: 25.0,
			}, nil
		case "/":
			return &disk.UsageStat{
				Path: "/", Fstype: "ext4",
				Total: 100 * 1024 * 1024 * 1024, Used: 40 * 1024 * 1024 * 1024, Free: 60 * 1024 * 1024 * 1024, UsedPercent: 40.0,
			}, nil
		default:
			return nil, errors.New("not found")
		}
	}

	if err := c.collectPrimaryDiskWith(context.Background(), m, usageFn); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	c.populateAllDisksWith(
		context.Background(),
		m,
		func(context.Context, bool) ([]disk.PartitionStat, error) {
			return []disk.PartitionStat{
				{Device: "/dev/md0", Mountpoint: "/", Fstype: "ext4"},
				{Device: "/dev/mapper/vg1-vol2", Mountpoint: "/volume2", Fstype: "btrfs"},
			}, nil
		},
		usageFn,
	)

	if len(m.Disks) != 2 {
		t.Fatalf("expected 2 unique mounts without duplicating subdirectory primary, got %+v", m.Disks)
	}
	if m.Disks[0].MountPoint != "/volume2" || m.Disks[1].MountPoint != "/" {
		t.Errorf("expected ancestor /volume2 first then /, got %+v", m.Disks)
	}
}

func TestPopulateAllDisksDeviceFallbackWhenPreferredMountUnreadable(t *testing.T) {
	c := New(0, "/")
	m := &models.SystemMetrics{
		DiskMountPoint:     "/",
		DiskPercent:        40.0,
		DiskTotalBytes:     100,
		DiskUsedBytes:      40,
		DiskAvailableBytes: 60,
	}

	c.populateAllDisksWith(
		context.Background(),
		m,
		func(context.Context, bool) ([]disk.PartitionStat, error) {
			return []disk.PartitionStat{
				{Device: "/dev/md0", Mountpoint: "/", Fstype: "ext4"},
				{Device: "/dev/sdb1", Mountpoint: "/mnt/a", Fstype: "ext4"},
				{Device: "/dev/sdb1", Mountpoint: "/mnt/readable_mount", Fstype: "ext4"},
			}, nil
		},
		func(_ context.Context, path string) (*disk.UsageStat, error) {
			if path == "/mnt/readable_mount" {
				return &disk.UsageStat{
					Path: path, Fstype: "ext4",
					Total: 500, Used: 100, Free: 400, UsedPercent: 20.0,
				}, nil
			}
			return nil, errors.New("permission denied")
		},
	)

	if len(m.Disks) != 2 || m.Disks[1].MountPoint != "/mnt/readable_mount" {
		t.Fatalf("expected fallback to readable mount of same device, got %+v", m.Disks)
	}
}

func TestPopulateAllDisksPartitionErrorFallsBackToPrimary(t *testing.T) {
	c := New(0, "/")
	m := &models.SystemMetrics{}

	usageFn := func(context.Context, string) (*disk.UsageStat, error) {
		return &disk.UsageStat{
			Path:        "/",
			Fstype:      "apfs",
			Total:       500 * 1024 * 1024 * 1024,
			Used:        250 * 1024 * 1024 * 1024,
			Free:        250 * 1024 * 1024 * 1024,
			UsedPercent: 50.0,
		}, nil
	}

	if err := c.collectPrimaryDiskWith(context.Background(), m, usageFn); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	c.populateAllDisksWith(
		context.Background(),
		m,
		func(context.Context, bool) ([]disk.PartitionStat, error) {
			return nil, errors.New("partitions unavailable")
		},
		usageFn,
	)

	if len(m.Disks) != 1 || m.Disks[0].MountPoint != "/" || m.Disks[0].TotalBytes != 500*1024*1024*1024 || m.Disks[0].Fstype != "apfs" {
		t.Fatalf("expected primary fallback disk entry with fstype, got: %+v", m.Disks)
	}
}

func TestPrimaryDiskFailurePreservesMountPointAndHealthySecondaryMounts(t *testing.T) {
	c := New(0, "/missing")
	m := &models.SystemMetrics{}

	usageFn := func(_ context.Context, path string) (*disk.UsageStat, error) {
		if path == "/" {
			return &disk.UsageStat{
				Path:        "/",
				Fstype:      "apfs",
				Total:       1000,
				Used:        400,
				Free:        600,
				UsedPercent: 40.0,
			}, nil
		}
		return nil, errors.New("no such file or directory")
	}

	err := c.collectPrimaryDiskWith(context.Background(), m, usageFn)
	if err == nil {
		t.Fatal("expected primary error")
	}
	if !m.DiskFailed {
		t.Error("expected DiskFailed=true when primary mount fails")
	}
	if m.DiskMountPoint != "/missing" {
		t.Errorf("expected DiskMountPoint '/missing' even on failure, got %q", m.DiskMountPoint)
	}

	c.populateAllDisksWith(
		context.Background(),
		m,
		func(context.Context, bool) ([]disk.PartitionStat, error) {
			return []disk.PartitionStat{
				{Device: "/dev/disk3s1s1", Mountpoint: "/", Fstype: "apfs"},
			}, nil
		},
		usageFn,
	)
	if len(m.Disks) != 1 || m.Disks[0].MountPoint != "/" {
		t.Errorf("expected healthy secondary mount to still be collected, got %+v", m.Disks)
	}
}

func TestCollectPrimaryDiskNonFinitePercent(t *testing.T) {
	c := New(0, "/")
	m := &models.SystemMetrics{}

	err := c.collectPrimaryDiskWith(
		context.Background(),
		m,
		func(context.Context, string) (*disk.UsageStat, error) {
			return &disk.UsageStat{Path: "/", Total: 100, UsedPercent: math.NaN()}, nil
		},
	)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !m.DiskFailed || m.DiskMountPoint != "/" {
		t.Errorf("expected DiskFailed=true and DiskMountPoint='/', got failed=%v mount=%q", m.DiskFailed, m.DiskMountPoint)
	}
	if len(m.Disks) != 0 {
		t.Errorf("expected no disks for NaN UsedPercent, got %+v", m.Disks)
	}
}

func TestCollectPrimaryDiskZeroTotalSetsDiskFailed(t *testing.T) {
	c := New(0, "/")
	m := &models.SystemMetrics{}

	err := c.collectPrimaryDiskWith(
		context.Background(),
		m,
		func(context.Context, string) (*disk.UsageStat, error) {
			return &disk.UsageStat{Path: "/", Total: 0, UsedPercent: 0}, nil
		},
	)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !m.DiskFailed {
		t.Error("expected DiskFailed=true when primary mount reports Total==0")
	}
}

func TestPopulateAllDisksStopsOnContextCancel(t *testing.T) {
	c := New(0, "/")
	m := &models.SystemMetrics{}

	ctx, cancel := context.WithCancel(context.Background())
	probed := 0
	c.populateAllDisksWith(
		ctx,
		m,
		func(context.Context, bool) ([]disk.PartitionStat, error) {
			return []disk.PartitionStat{
				{Device: "/dev/sda1", Mountpoint: "/", Fstype: "ext4"},
				{Device: "/dev/sdb1", Mountpoint: "/data1", Fstype: "ext4"},
				{Device: "/dev/sdc1", Mountpoint: "/data2", Fstype: "ext4"},
			}, nil
		},
		func(_ context.Context, path string) (*disk.UsageStat, error) {
			probed++
			cancel()
			return &disk.UsageStat{Path: path, Total: 100, Used: 50, Free: 50, UsedPercent: 50}, nil
		},
	)
	if probed != 1 {
		t.Errorf("expected probing to stop after cancellation (1 probe), got %d", probed)
	}
}

func TestFilterAndOrderCandidatesPrefersRealDevOnSameMount(t *testing.T) {
	parts := []disk.PartitionStat{
		{Device: "pseudo", Mountpoint: "/mnt/shared", Fstype: "ext4"},
		{Device: "/dev/nvme0n1p1", Mountpoint: "/mnt/shared", Fstype: "ext4"},
	}
	ordered := filterAndOrderCandidates(parts, "/")
	if len(ordered) != 2 || ordered[0].Device != "/dev/nvme0n1p1" {
		t.Fatalf("expected /dev/ device to sort before pseudo device on same mount, got %+v", ordered)
	}
}
