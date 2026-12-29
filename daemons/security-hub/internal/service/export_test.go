package service

import "github.com/jaewoook/security-hub/internal/config"

// StopLaunchdServiceForTest exposes stopLaunchdService to external package tests.
func StopLaunchdServiceForTest(plist, label string) error {
	return stopLaunchdService(plist, label)
}

// SetResolveAdvertiseURLForTest overrides resolveAdvertiseURLFn for tests and returns a restore function.
func SetResolveAdvertiseURLForTest(fn func(*config.Config) string) func() {
	prev := resolveAdvertiseURLFn
	if fn != nil {
		resolveAdvertiseURLFn = fn
	}
	return func() {
		resolveAdvertiseURLFn = prev
	}
}

// DefaultAgentSystemdPathForRootForTest exposes DSM/Linux systemd path selection to external package tests.
func DefaultAgentSystemdPathForRootForTest(root string, euid int) string {
	return defaultAgentSystemdPathForRoot(root, euid)
}

// ResolveAgentSystemdUnitPathForRootForTest exposes DSM/Linux systemd unit resolution and privilege checks.
func ResolveAgentSystemdUnitPathForRootForTest(root string, euid int) (string, bool, error) {
	return resolveAgentSystemdUnitPathForRoot(root, euid)
}

// SystemdEnvPathForUnitForTest exposes systemd env path resolution to external package tests.
func SystemdEnvPathForUnitForTest(unitPath string) string {
	return systemdEnvPathForUnit(unitPath)
}

// StartAgentSystemdForRootForTest exposes Linux/DSM systemd agent startup to external package tests.
func StartAgentSystemdForRootForTest(root string, euid int) error {
	return startAgentSystemd(root, euid)
}
