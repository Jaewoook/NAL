package scanner

import (
	"bytes"
	"context"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/jaewoook/security-hub/internal/models"
	"github.com/jaewoook/security-hub/internal/service"
)

const hostServiceProbeTimeout = 2 * time.Second

func (ds *DaemonScanner) scanHostServices(ctx context.Context) []models.ManagedItem {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()

	var items []models.ManagedItem
	add := func(name, status string) {
		if status != "" {
			items = append(items, models.ManagedItem{
				TargetType:     models.TargetDaemon,
				Name:           name,
				CurrentVersion: "unknown",
				ServiceStatus:  status,
				LastCheckedAt:  time.Now().UTC(),
			})
		}
	}
	switch ds.goos {
	case "darwin":
		for _, daemon := range []struct{ name, label string }{
			{"omlx", "ai.omlx.server"},
			{"opencode-server", "ai.opencode.server"},
			{"security-hub", service.LaunchdLabel},
			{"security-hub-agent", service.AgentLaunchdLabel},
		} {
			if ctx.Err() != nil {
				break
			}
			probeCtx, endProbe := context.WithTimeout(ctx, hostServiceProbeTimeout)
			status := ds.launchdServiceStatus(probeCtx, daemon.label)
			endProbe()
			add(daemon.name, status)
		}
	case "linux":
		add("security-hub-agent", ds.systemdServiceStatus(ctx, service.AgentSystemdUnit))
	}
	return items
}

// Among confirmed installations, a running copy takes precedence. An
// unverified copy prevents reporting the daemon as stopped across the node.
func mergeServiceStatus(status, next string) string {
	if status == "" || next == "running" || (status == "stopped" && next == "unknown") {
		return next
	}
	return status
}

func (ds *DaemonScanner) launchdServiceStatus(ctx context.Context, label string) string {
	plist := label + ".plist"
	systemPlist := filepath.Join(ds.systemRoot, "Library", "LaunchDaemons", plist)
	status := ds.launchdScopeStatus(ctx, label, []string{"system"}, func() bool {
		return ds.installedLaunchdPlist(ctx, systemPlist, label, "0")
	})
	if status == "running" {
		return status
	}

	uid := strconv.Itoa(ds.euid)
	userDomains := func(id string) []string { return []string{"gui/" + id, "user/" + id} }
	status = mergeServiceStatus(status, ds.launchdScopeStatus(ctx, label, userDomains(uid), func() bool {
		return ds.homeDir != "" && ds.installedLaunchdPlist(ctx,
			filepath.Join(ds.homeDir, "Library", "LaunchAgents", plist), label, uid)
	}))
	if status == "running" {
		return status
	}

	if ds.euid == 0 {
		// Inspect other user domains only when a verified per-user definition
		// identifies that domain as relevant to this node's inventory.
		probed := map[string]bool{uid: true}
		paths, _ := filepath.Glob(filepath.Join(ds.systemRoot, "Users", "*", "Library", "LaunchAgents", plist))
		for _, path := range paths {
			if ctx.Err() != nil {
				break
			}
			home := filepath.Dir(filepath.Dir(filepath.Dir(path)))
			info, err := os.Lstat(home)
			if err != nil || !info.IsDir() {
				continue
			}
			ownerUID, ok := ds.fileOwner(info)
			owner := strconv.FormatUint(uint64(ownerUID), 10)
			if !ok || probed[owner] || !ds.installedLaunchdPlist(ctx, path, label, owner) {
				continue
			}
			probed[owner] = true
			status = mergeServiceStatus(status, ds.launchdScopeStatus(ctx, label, userDomains(owner), func() bool { return true }))
			if status == "running" {
				return status
			}
		}
	}

	// A global LaunchAgent can run in another user's session. Its definition
	// establishes installation even when no queried domain has loaded it.
	globalAgent := filepath.Join(ds.systemRoot, "Library", "LaunchAgents", plist)
	if status != "unknown" && ds.installedLaunchdPlist(ctx, globalAgent, label, "0") {
		return "unknown"
	}
	return status
}

func (ds *DaemonScanner) launchdScopeStatus(ctx context.Context, label string, domains []string, installed func() bool) string {
	status := ""
	unverified := false
	for _, domain := range domains {
		if ctx.Err() != nil {
			unverified = true
			break
		}
		out, err := ds.runner.Run(ctx, "launchctl", "print", domain+"/"+label)
		if err != nil {
			message := strings.ToLower(string(out))
			missingJob := strings.Contains(message, "could not find service "+strings.ToLower(strconv.Quote(label))+" in domain") ||
				strings.Contains(message, "could not find specified service")
			if !missingJob || ctx.Err() != nil {
				unverified = true
			}
			continue
		}
		switch launchdState(string(out)) {
		case "running":
			return "running"
		case "not running":
			status = mergeServiceStatus(status, "stopped")
		default:
			status = mergeServiceStatus(status, "unknown")
		}
	}
	if status == "" && !installed() {
		return ""
	}
	if status == "unknown" || unverified {
		return "unknown"
	}
	return "stopped"
}

func launchdState(output string) string {
	var indentation string
	for _, line := range strings.Split(output, "\n") {
		field := strings.TrimLeft(line, " \t")
		if line == field || strings.TrimSpace(field) == "" {
			continue
		}
		// The first indented field establishes the top-level indentation.
		prefix := line[:len(line)-len(field)]
		if indentation == "" {
			indentation = prefix
		}
		if prefix != indentation {
			continue
		}
		if key, value, ok := strings.Cut(field, "="); ok && strings.TrimSpace(key) == "state" {
			return strings.TrimSpace(value)
		}
	}
	return ""
}

func (ds *DaemonScanner) installedLaunchdPlist(ctx context.Context, path, label, owner string) bool {
	parser, ok := ds.runner.(inputCommandRunner)
	if !ok || ctx.Err() != nil {
		return false
	}
	info, err := os.Lstat(path)
	if err != nil || !info.Mode().IsRegular() {
		return false
	}
	file, err := openLaunchdPlist(path)
	if err != nil {
		return false
	}
	defer file.Close()
	opened, err := file.Stat()
	if err != nil || !os.SameFile(info, opened) || !opened.Mode().IsRegular() || opened.Mode().Perm()&0o022 != 0 {
		return false
	}
	uid, ok := ds.fileOwner(opened)
	if !ok || strconv.FormatUint(uint64(uid), 10) != owner {
		return false
	}
	const maxPlistSize = 1 << 20
	data, err := io.ReadAll(io.LimitReader(file, maxPlistSize+1))
	if err != nil || len(data) > maxPlistSize {
		return false
	}
	readString := func(key string) string {
		if ctx.Err() != nil {
			return ""
		}
		out, err := parser.RunInput(ctx, bytes.NewReader(data), "/usr/bin/plutil", "-extract", key, "raw", "-expect", "string", "-o", "-", "--", "-")
		if err != nil {
			return ""
		}
		return strings.TrimSpace(string(out))
	}
	return readString("Label") == label && (readString("Program") != "" || readString("ProgramArguments.0") != "")
}

func (ds *DaemonScanner) systemdServiceStatus(ctx context.Context, unit string) string {
	status := ""
	userUnit := ""
	if ds.homeDir != "" {
		userUnit = filepath.Join(ds.homeDir, ".config", "systemd", "user", unit)
	}
	for _, scope := range []struct {
		user      bool
		unitPaths []string
	}{
		{false, []string{
			filepath.Join(ds.systemRoot, "etc", "systemd", "system", unit),
			filepath.Join(ds.systemRoot, "usr", "local", "etc", "systemd", "system", unit),
		}},
		{true, []string{userUnit}},
	} {
		args := []string{"show", "--property=LoadState", "--property=ActiveState", unit}
		if scope.user {
			args = append([]string{"--user"}, args...)
		}
		var out []byte
		err := ctx.Err()
		if err == nil {
			probeCtx, endProbe := context.WithTimeout(ctx, hostServiceProbeTimeout)
			out, err = ds.runner.Run(probeCtx, "systemctl", args...)
			if deadlineErr := probeCtx.Err(); deadlineErr != nil {
				out, err = nil, deadlineErr
			}
			endProbe()
		}
		var loadState, activeState string
		for _, line := range strings.Split(string(out), "\n") {
			key, value, _ := strings.Cut(line, "=")
			switch key {
			case "LoadState":
				loadState = value
			case "ActiveState":
				activeState = value
			}
		}
		if err == nil && (loadState == "loaded" || loadState == "masked") {
			switch activeState {
			case "active", "reloading":
				return "running"
			case "inactive", "failed":
				status = mergeServiceStatus(status, "stopped")
			default:
				status = mergeServiceStatus(status, "unknown")
			}
		} else {
			for _, unitPath := range scope.unitPaths {
				if unitPath == "" {
					continue
				}
				if info, statErr := os.Stat(unitPath); statErr == nil && info.Mode().IsRegular() {
					observed := "unknown"
					if loadState == "not-found" && activeState == "inactive" && ctx.Err() == nil {
						observed = "stopped"
					}
					status = mergeServiceStatus(status, observed)
					break
				}
			}
		}
	}
	return status
}
