package collector

import (
	"context"
	"fmt"
	"path/filepath"
	"sort"
	"strings"

	"github.com/shirou/gopsutil/v4/disk"

	"github.com/jaewoook/server-monitor/internal/models"
)

type diskPartitionsFunc func(ctx context.Context, all bool) ([]disk.PartitionStat, error)
type diskUsageFunc func(ctx context.Context, path string) (*disk.UsageStat, error)

// ignoredDiskFstypes lists virtual, pseudo, optical, and network filesystem types
// excluded from local mounted disk reporting.
var ignoredDiskFstypes = map[string]struct{}{
	"afpfs":           {},
	"autofs":          {},
	"binfmt_misc":     {},
	"bpf":             {},
	"cgroup":          {},
	"cgroup2":         {},
	"cifs":            {},
	"configfs":        {},
	"debugfs":         {},
	"devfs":           {},
	"devpts":          {},
	"devtmpfs":        {},
	"ecryptfs":        {},
	"efivarfs":        {},
	"fdescfs":         {},
	"fuse.doc":        {},
	"fuse.gvfsd-fuse": {},
	"fuse.lxcfs":      {},
	"fuse.portal":     {},
	"fuse.snapfuse":   {},
	"fuse.sshfs":      {},
	"fusectl":         {},
	"hugetlbfs":       {},
	"iso9660":         {},
	"mqueue":          {},
	"nfs":             {},
	"nfs4":            {},
	"nsfs":            {},
	"nullfs":          {},
	"overlay":         {},
	"overlay2":        {},
	"proc":            {},
	"procfs":          {},
	"pstore":          {},
	"ramfs":           {},
	"rootfs":          {},
	"rpc_pipefs":      {},
	"securityfs":      {},
	"selinuxfs":       {},
	"smb":             {},
	"smbfs":           {},
	"squashfs":        {},
	"sshfs":           {},
	"sysfs":           {},
	"tmpfs":           {},
	"tracefs":         {},
	"udf":             {},
	"webdav":          {},
}

// ignoredMountPrefixes lists OS-internal, container, simulator, and snapshot
// mount subtrees excluded from multi-mount discovery unless explicitly
// configured as the primary mount.
var ignoredMountPrefixes = []string{
	"/dev",
	"/proc",
	"/sys",
	"/run",
	"/snap",
	"/System/Volumes",
	"/System/Cryptexes",
	"/Library/Developer/CoreSimulator/Volumes",
	"/Volumes/.timemachine",
	"/private/var/vm",
	"/private/var/folders",
	"/var/lib/docker",
	"/var/lib/containerd",
	"/var/lib/kubelet",
	"/var/lib/lxcfs",
}

func normalizeMountPoint(p string) string {
	trimmed := strings.TrimSpace(p)
	if trimmed == "" {
		return ""
	}
	return filepath.Clean(trimmed)
}

func (c *Collector) primaryMountPoint() string {
	mp := normalizeMountPoint(c.diskMount)
	if mp == "" {
		return "/"
	}
	return mp
}

func isIgnoredFstype(fstype string) bool {
	if fstype == "" {
		return false
	}
	_, ignored := ignoredDiskFstypes[strings.ToLower(strings.TrimSpace(fstype))]
	return ignored
}

func isIgnoredMountPoint(mountPoint string) bool {
	for _, prefix := range ignoredMountPrefixes {
		if mountPoint == prefix || strings.HasPrefix(mountPoint, prefix+"/") {
			return true
		}
	}
	return false
}

func hasMountOpt(opts []string, target string) bool {
	for _, opt := range opts {
		if strings.EqualFold(strings.TrimSpace(opt), target) {
			return true
		}
	}
	return false
}

func isPathWithin(path, parent string) bool {
	if path == parent {
		return true
	}
	if parent == "/" {
		return strings.HasPrefix(path, "/")
	}
	return strings.HasPrefix(path, parent+"/")
}

// collectPrimaryDisk gathers disk usage for the single configured primary mount
// point. Keeping the frequent daemon loop scoped to one mount avoids waking
// standby external/NAS disks or stalling on hung secondary mounts.
func (c *Collector) collectPrimaryDisk(ctx context.Context, metrics *models.SystemMetrics) error {
	return c.collectPrimaryDiskWith(ctx, metrics, disk.UsageWithContext)
}

func (c *Collector) collectPrimaryDiskWith(
	ctx context.Context,
	metrics *models.SystemMetrics,
	usageFn diskUsageFunc,
) error {
	primaryMount := c.primaryMountPoint()
	metrics.DiskMountPoint = primaryMount

	usage, err := usageFn(ctx, primaryMount)
	if err != nil {
		metrics.DiskFailed = true
		return fmt.Errorf("failed to collect disk usage for %q: %w", primaryMount, err)
	}
	if usage == nil || usage.Total == 0 || !isFinite(usage.UsedPercent) {
		metrics.DiskFailed = true
		return nil
	}

	metrics.DiskPercent = usage.UsedPercent
	metrics.DiskTotalBytes = usage.Total
	metrics.DiskUsedBytes = usage.Used
	metrics.DiskAvailableBytes = usage.Free
	return nil
}

// PopulateAllDisks enumerates all local mounted filesystems and attaches them
// to m.Disks. Used for on-demand status, CLI checks, and periodic digests so
// the high-frequency daemon loop stays fast and does not probe standby disks.
func (c *Collector) PopulateAllDisks(ctx context.Context, m *models.SystemMetrics) {
	if m == nil || len(m.Disks) > 0 {
		return
	}
	if ctx == nil {
		ctx = context.Background()
	}
	c.populateAllDisksWith(ctx, m, disk.PartitionsWithContext, disk.UsageWithContext)
}

// PopulatePrimaryPurgeable lazily queries estimated purgeable space for the
// primary mount point (macOS only) and attaches it to m. Called only when a
// disk alert/recovery is actually dispatched or during on-demand status
// queries so the frequent daemon loop never blocks on macOS CacheDelete IPC.
func (c *Collector) PopulatePrimaryPurgeable(ctx context.Context, m *models.SystemMetrics) {
	if m == nil || m.DiskFailed || m.DiskPurgeableBytes != nil {
		return
	}
	if ctx == nil {
		ctx = context.Background()
	}
	mount := m.DiskMountPoint
	if mount == "" {
		mount = c.primaryMountPoint()
	}
	m.DiskPurgeableBytes = diskPurgeable(ctx, mount)
	if m.DiskPurgeableBytes != nil && len(m.Disks) > 0 {
		if i := models.PrimaryDiskIndex(m.Disks, mount, m.DiskTotalBytes); i >= 0 {
			m.Disks[i].PurgeableBytes = new(*m.DiskPurgeableBytes)
		}
	}
}

// PopulatePurgeable queries estimated purgeable space for the primary mount
// and any additional mounted filesystems in m.Disks (macOS only). Used for
// on-demand status queries (`/server-monitor disk`, `GET /metrics`, `metrics`).
func (c *Collector) PopulatePurgeable(ctx context.Context, m *models.SystemMetrics) {
	if m == nil {
		return
	}
	if ctx == nil {
		ctx = context.Background()
	}
	c.PopulatePrimaryPurgeable(ctx, m)
	populateSecondaryPurgeable(ctx, m)
}

func (c *Collector) populateAllDisksWith(
	ctx context.Context,
	metrics *models.SystemMetrics,
	partitionsFn diskPartitionsFunc,
	usageFn diskUsageFunc,
) {
	primaryMount := c.primaryMountPoint()
	if metrics.DiskMountPoint == "" {
		metrics.DiskMountPoint = primaryMount
	}

	var partitions []disk.PartitionStat
	partErr := ctx.Err()
	if partErr == nil {
		partitions, partErr = partitionsFn(ctx, false)
	}

	disks := make([]models.DiskUsage, 0, len(partitions)+1)
	seenMount := make(map[string]struct{}, len(partitions)+1)
	seenDevice := make(map[string]struct{}, len(partitions)+1)

	if partErr == nil {
		candidates := filterAndOrderCandidates(partitions, primaryMount)
		for _, part := range candidates {
			if ctx.Err() != nil {
				break
			}
			mp := part.Mountpoint
			if _, dup := seenMount[mp]; dup {
				continue
			}
			dev := strings.TrimSpace(part.Device)
			if dev != "" {
				if _, dupDev := seenDevice[dev]; dupDev {
					continue
				}
			}

			var entry models.DiskUsage
			if mp == primaryMount && !metrics.DiskFailed && metrics.DiskTotalBytes > 0 {
				fstype := part.Fstype
				if fstype == "" {
					if u, err := usageFn(ctx, mp); err == nil && u != nil {
						fstype = u.Fstype
					}
				}
				entry = models.DiskUsage{
					MountPoint:     mp,
					Device:         dev,
					Fstype:         fstype,
					TotalBytes:     metrics.DiskTotalBytes,
					UsedBytes:      metrics.DiskUsedBytes,
					AvailableBytes: metrics.DiskAvailableBytes,
					UsedPercent:    metrics.DiskPercent,
				}
			} else {
				u, err := usageFn(ctx, mp)
				if err != nil || u == nil || u.Total == 0 || !isFinite(u.UsedPercent) {
					continue
				}
				fstype := part.Fstype
				if fstype == "" {
					fstype = u.Fstype
				}
				entry = models.DiskUsage{
					MountPoint:     mp,
					Device:         dev,
					Fstype:         fstype,
					TotalBytes:     u.Total,
					UsedBytes:      u.Used,
					AvailableBytes: u.Free,
					UsedPercent:    u.UsedPercent,
				}
			}

			seenMount[mp] = struct{}{}
			if dev != "" {
				seenDevice[dev] = struct{}{}
			}
			disks = append(disks, entry)
		}
	}

	// Ensure the configured primary mount is represented when its usage
	// succeeded, unless it is simply a subdirectory of an already-collected
	// mount point with the same underlying capacity.
	if !metrics.DiskFailed && metrics.DiskTotalBytes > 0 {
		if _, ok := seenMount[primaryMount]; !ok && !isSubdirOfCollectedMount(primaryMount, metrics.DiskTotalBytes, disks) {
			fstype := ""
			if ctx.Err() == nil {
				if u, err := usageFn(ctx, primaryMount); err == nil && u != nil {
					fstype = u.Fstype
				}
			}
			disks = append(disks, models.DiskUsage{
				MountPoint:     primaryMount,
				Fstype:         fstype,
				TotalBytes:     metrics.DiskTotalBytes,
				UsedBytes:      metrics.DiskUsedBytes,
				AvailableBytes: metrics.DiskAvailableBytes,
				UsedPercent:    metrics.DiskPercent,
			})
		}
	}

	sortDiskUsages(disks, primaryMount)
	if len(disks) > 0 {
		if i := models.PrimaryDiskIndex(disks, primaryMount, metrics.DiskTotalBytes); i >= 0 && !metrics.DiskFailed && metrics.DiskPurgeableBytes != nil {
			disks[i].PurgeableBytes = new(*metrics.DiskPurgeableBytes)
		}
		metrics.Disks = disks
	}
}

// filterAndOrderCandidates drops pseudo/virtual/nobrowse/OS-internal mounts
// (unless matching primaryMount) and orders candidates so preferred mount points
// for any shared block device are probed first. Device deduplication happens
// only after a mount succeeds so an unreadable bind mount can fall back to a
// readable mount of the same device.
func filterAndOrderCandidates(partitions []disk.PartitionStat, primaryMount string) []disk.PartitionStat {
	candidates := make([]disk.PartitionStat, 0, len(partitions))
	for _, part := range partitions {
		mp := normalizeMountPoint(part.Mountpoint)
		if mp == "" {
			continue
		}
		if mp != primaryMount {
			if isIgnoredFstype(part.Fstype) || isIgnoredMountPoint(mp) || hasMountOpt(part.Opts, "nobrowse") {
				continue
			}
		}
		part.Mountpoint = mp
		candidates = append(candidates, part)
	}

	sort.SliceStable(candidates, func(i, j int) bool {
		a, b := candidates[i].Mountpoint, candidates[j].Mountpoint
		if a == primaryMount && b != primaryMount {
			return true
		}
		if b == primaryMount && a != primaryMount {
			return false
		}
		if len(a) != len(b) {
			return len(a) < len(b)
		}
		if a != b {
			return a < b
		}
		aDev := strings.HasPrefix(strings.TrimSpace(candidates[i].Device), "/dev/")
		bDev := strings.HasPrefix(strings.TrimSpace(candidates[j].Device), "/dev/")
		if aDev != bDev {
			return aDev
		}
		return candidates[i].Device < candidates[j].Device
	})

	return candidates
}

func isSubdirOfCollectedMount(primaryMount string, primaryTotal uint64, disks []models.DiskUsage) bool {
	bestLen := -1
	var bestTotal uint64
	for _, d := range disks {
		if isPathWithin(primaryMount, d.MountPoint) && len(d.MountPoint) > bestLen {
			bestLen = len(d.MountPoint)
			bestTotal = d.TotalBytes
		}
	}
	return bestLen >= 0 && bestTotal == primaryTotal
}

func sortDiskUsages(disks []models.DiskUsage, primaryMount string) {
	// Identify the most specific ancestor mount of primaryMount (e.g. /volume2
	// when primaryMount is /volume2/docker) so it sorts first alongside primaryMount.
	primaryAncestor := ""
	for _, d := range disks {
		if isPathWithin(primaryMount, d.MountPoint) && len(d.MountPoint) > len(primaryAncestor) {
			primaryAncestor = d.MountPoint
		}
	}

	sort.Slice(disks, func(i, j int) bool {
		a, b := disks[i].MountPoint, disks[j].MountPoint
		if a == primaryMount && b != primaryMount {
			return true
		}
		if b == primaryMount && a != primaryMount {
			return false
		}
		if primaryAncestor != "" {
			if a == primaryAncestor && b != primaryAncestor {
				return true
			}
			if b == primaryAncestor && a != primaryAncestor {
				return false
			}
		}
		if a == "/" && b != "/" {
			return true
		}
		if b == "/" && a != "/" {
			return false
		}
		return a < b
	})
}
