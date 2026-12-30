//go:build darwin

package collector

import (
	"context"
	"strings"
	"sync"
	"time"

	"github.com/ebitengine/purego"

	"github.com/jaewoook/server-monitor/internal/models"
)

// Core Foundation's synchronous resource lookup can wait on macOS services.
// Bound both the time spent waiting and the number of outstanding native calls.
const purgeableTimeout = 500 * time.Millisecond

var purgeableSlots = make(chan struct{}, 2)

func diskPurgeable(ctx context.Context, mount string) *uint64 {
	if mount == "" || strings.ContainsRune(mount, 0) {
		return nil
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if ctx.Err() != nil {
		return nil
	}
	select {
	case purgeableSlots <- struct{}{}:
	default:
		return nil
	}
	ctx, cancel := context.WithTimeout(ctx, purgeableTimeout)
	defer cancel()
	result := make(chan *uint64, 1)
	go func() {
		defer func() { <-purgeableSlots }()
		result <- readPurgeable(mount)
	}()
	select {
	case <-ctx.Done():
		return nil
	case value := <-result:
		return value
	}
}

func populateSecondaryPurgeable(ctx context.Context, m *models.SystemMetrics) {
	// Share a single budget across all additional mounts. Never retry a
	// missing primary estimate during the same sample.
	ctx, cancel := context.WithTimeout(ctx, purgeableTimeout)
	defer cancel()
	primary := models.PrimaryDiskIndex(m.Disks, m.DiskMountPoint, m.DiskTotalBytes)
	for i := range m.Disks {
		if i != primary && ctx.Err() == nil {
			m.Disks[i].PurgeableBytes = diskPurgeable(ctx, m.Disks[i].MountPoint)
		}
	}
}

// Use Core Foundation directly so the macOS probe also works in cgo-free builds.
type capacityAPI struct {
	newURL       func(uintptr, string, int, bool) uintptr
	newArray     func(uintptr, *uintptr, int, uintptr) uintptr
	properties   func(uintptr, uintptr, uintptr) uintptr
	getValue     func(uintptr, uintptr) uintptr
	getTypeID    func(uintptr) uintptr
	numberValue  func(uintptr, int, *int64) bool
	release      func(uintptr)
	numberTypeID uintptr
	keys         [2]uintptr
}

var loadCapacityAPI = sync.OnceValue(func() (api *capacityAPI) {
	// Registration panics if a symbol is unavailable on this macOS version.
	defer func() {
		if recover() != nil {
			api = nil
		}
	}()
	lib, err := purego.Dlopen("/System/Library/Frameworks/CoreFoundation.framework/CoreFoundation", purego.RTLD_LAZY|purego.RTLD_LOCAL)
	if err != nil {
		return nil
	}
	api = &capacityAPI{}
	purego.RegisterLibFunc(&api.newURL, lib, "CFURLCreateFromFileSystemRepresentation")
	purego.RegisterLibFunc(&api.newArray, lib, "CFArrayCreate")
	purego.RegisterLibFunc(&api.properties, lib, "CFURLCopyResourcePropertiesForKeys")
	purego.RegisterLibFunc(&api.getValue, lib, "CFDictionaryGetValue")
	purego.RegisterLibFunc(&api.getTypeID, lib, "CFGetTypeID")
	purego.RegisterLibFunc(&api.numberValue, lib, "CFNumberGetValue")
	purego.RegisterLibFunc(&api.release, lib, "CFRelease")

	var numberGetTypeID func() uintptr
	purego.RegisterLibFunc(&numberGetTypeID, lib, "CFNumberGetTypeID")
	api.numberTypeID = numberGetTypeID()
	if api.numberTypeID == 0 {
		return nil
	}

	// Exported CFStringRef constants are pointers. Resolve their addresses
	// with a typed dlsym to read the constants without uintptr conversions.
	var symbol func(uintptr, string) *uintptr
	purego.RegisterLibFunc(&symbol, purego.RTLD_DEFAULT, "dlsym")
	for i, name := range []string{"kCFURLVolumeAvailableCapacityKey", "kCFURLVolumeAvailableCapacityForImportantUsageKey"} {
		key := symbol(lib, name)
		if key == nil || *key == 0 {
			return nil
		}
		api.keys[i] = *key
	}
	return api
})

func readPurgeable(mount string) (out *uint64) {
	defer func() {
		if recover() != nil {
			out = nil
		}
	}()
	if mount == "" || strings.ContainsRune(mount, 0) {
		return nil
	}
	api := loadCapacityAPI()
	if api == nil {
		return nil
	}
	url := api.newURL(0, mount, len(mount), true)
	if url == 0 {
		return nil
	}
	defer api.release(url)
	keys := api.newArray(0, &api.keys[0], len(api.keys), 0)
	if keys == 0 {
		return nil
	}
	defer api.release(keys)
	// Both readings must come from the same lookup. Comparing to an earlier
	// statfs sample would count concurrent writes as changes in purgeable space.
	props := api.properties(url, keys, 0)
	if props == 0 {
		return nil
	}
	defer api.release(props)
	const cfNumberSInt64 = 4
	var capacity [2]int64
	for i, key := range api.keys {
		number := api.getValue(props, key)
		if number == 0 || api.getTypeID(number) != api.numberTypeID || !api.numberValue(number, cfNumberSInt64, &capacity[i]) {
			return nil
		}
	}
	return estimatePurgeable(capacity[0], capacity[1])
}

func estimatePurgeable(free, important int64) *uint64 {
	if free < 0 || important < free {
		return nil
	}
	return new(uint64(important - free))
}
