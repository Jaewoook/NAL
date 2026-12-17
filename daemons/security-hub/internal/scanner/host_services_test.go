package scanner

import (
	"context"
	"errors"
	"io"
	"maps"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/jaewoook/security-hub/internal/models"
)

type plistTestRunner struct {
	*fakeRunner
	convert func(io.Reader, string, []string) ([]byte, error)
}

func (r plistTestRunner) RunInput(_ context.Context, input io.Reader, name string, args ...string) ([]byte, error) {
	return r.convert(input, name, args)
}

func TestDaemonScanner_LaunchdPlistUsesVerifiedBytes(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "example.job.plist")
	const original = "original plist bytes"
	if err := os.WriteFile(path, []byte(original), 0o600); err != nil {
		t.Fatal(err)
	}
	runner := plistTestRunner{convert: func(input io.Reader, _ string, args []string) ([]byte, error) {
		if args[1] == "Label" {
			// A replacement after validation should not change the bytes that are parsed.
			if err := os.Remove(path); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(path, []byte("replacement"), 0o600); err != nil {
				t.Fatal(err)
			}
		}
		data, err := io.ReadAll(input)
		if err != nil || string(data) != original {
			t.Fatalf("parser read %q, err %v", data, err)
		}
		if args[1] == "Label" {
			return []byte("example.job"), nil
		}
		return []byte("/bin/true"), nil
	}}
	ds := NewDaemonScanner(t.TempDir(), runner)
	if !ds.installedLaunchdPlist(context.Background(), path, "example.job", strconv.Itoa(os.Geteuid())) {
		t.Fatal("valid plist snapshot was rejected")
	}
}

func TestDaemonScanner_HostServiceInventory(t *testing.T) {
	const (
		omlx     = "ai.omlx.server"
		openCode = "ai.opencode.server"
		agent    = "me.jaewook.nal.security-hub-agent"
	)
	testPlist := func(label, program string) string {
		return "<plist version=\"1.0\"><dict><key>Label</key><string>" + label +
			"</string><key>Program</key><string>" + program + "</string></dict></plist>"
	}
	userPlist := func(label string) string {
		return filepath.Join("home", "Library", "LaunchAgents", label+".plist")
	}
	for _, tc := range []struct {
		name            string
		os              string
		uid             int
		files           map[string]string
		commands        map[string]string
		missing         []string
		owner           string
		program         string
		label           string
		duplicateTarget string
		want            map[string]string
	}{
		{
			name:  "macOS running, explicitly stopped and verified unloaded jobs",
			os:    "darwin",
			uid:   501,
			files: map[string]string{userPlist(openCode): testPlist(openCode, "/bin/true")},
			commands: map[string]string{
				"launchctl print gui/501/" + omlx:  "gui/501/" + omlx + " = {\n\tstate = running\n}",
				"launchctl print gui/501/" + agent: "gui/501/" + agent + " = {\n\tstate = not running\n}",
			},
			missing: []string{"gui/501/" + openCode, "user/501/" + openCode, "user/501/" + agent},
			owner:   "501", label: openCode, program: "/bin/true",
			want: map[string]string{"omlx": "running", "opencode-server": "stopped", "security-hub-agent": "stopped"},
		},
		{
			name:  "installed definition with inaccessible domain stays unknown",
			os:    "darwin",
			uid:   501,
			files: map[string]string{userPlist(openCode): testPlist(openCode, "/bin/true")},
			owner: "501", label: openCode, program: "/bin/true",
			want: map[string]string{"opencode-server": "unknown"},
		},
		{
			name: "empty or mismatched definitions do not create entries",
			os:   "darwin",
			uid:  501,
			files: map[string]string{
				userPlist(openCode): "",
				userPlist(omlx):     testPlist("unrelated", "/bin/true"),
			},
			owner: "501", label: "unrelated", program: "/bin/true",
			want: map[string]string{},
		},
		{
			name:  "definition not owned by its user does not create an entry",
			os:    "darwin",
			uid:   501,
			files: map[string]string{userPlist(openCode): testPlist(openCode, "/bin/true")},
			owner: "502", label: openCode, program: "/bin/true",
			want: map[string]string{},
		},
		{
			name: "root probes a verified user domain once per label",
			os:   "darwin",
			files: map[string]string{
				"Users/alice/Library/LaunchAgents/" + openCode + ".plist": testPlist(openCode, "/bin/true"),
				"Users/bob/Library/LaunchAgents/" + openCode + ".plist":   testPlist(openCode, "/bin/true"),
			},
			missing: []string{"gui/502/" + openCode, "user/502/" + openCode},
			owner:   "502", label: openCode, program: "/bin/true",
			duplicateTarget: "launchctl print gui/502/" + openCode,
			want:            map[string]string{"opencode-server": "stopped"},
		},
		{
			name:  "root ignores invalid user definitions when discovering domains",
			os:    "darwin",
			files: map[string]string{"Users/alice/Library/LaunchAgents/" + openCode + ".plist": ""},
			owner: "502",
			commands: map[string]string{
				"launchctl print gui/502/" + openCode: "gui/502/" + openCode + " = {\n\tstate = running\n}",
			},
			want: map[string]string{},
		},
		{
			name: "Linux user service is running while the system service is stopped",
			os:   "linux",
			uid:  1000,
			commands: map[string]string{
				"systemctl show --property=LoadState --property=ActiveState security-hub-agent.service":        "LoadState=loaded\nActiveState=inactive\n",
				"systemctl --user show --property=LoadState --property=ActiveState security-hub-agent.service": "LoadState=loaded\nActiveState=active\n",
			},
			want: map[string]string{"security-hub-agent": "running"},
		},
		{
			name: "Linux missing service is omitted",
			os:   "linux",
			commands: map[string]string{
				"systemctl show --property=LoadState --property=ActiveState security-hub-agent.service": "LoadState=not-found\nActiveState=inactive\n",
			},
			want: map[string]string{},
		},
		{
			name: "Synology DSM unit under /usr/local/etc/systemd/system is detected when stopped",
			os:   "linux",
			files: map[string]string{
				"usr/local/etc/systemd/system/security-hub-agent.service": "[Unit]\nDescription=Agent\n",
			},
			commands: map[string]string{
				"systemctl show --property=LoadState --property=ActiveState security-hub-agent.service": "LoadState=not-found\nActiveState=inactive\n",
			},
			want: map[string]string{"security-hub-agent": "stopped"},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			for path, content := range tc.files {
				path = filepath.Join(root, path)
				if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			calls := make(map[string]int)
			runner := plistTestRunner{fakeRunner: &fakeRunner{handler: func(name string, args ...string) ([]byte, error) {
				call := name + " " + strings.Join(args, " ")
				calls[call]++
				if out, ok := tc.commands[call]; ok {
					return []byte(out), nil
				}
				switch name {
				case "launchctl":
					for _, target := range tc.missing {
						if args[1] == target {
							label := filepath.Base(target)
							return []byte("Bad request.\nCould not find service \"" + label + "\" in domain for user\n"), errors.New("exit status 113")
						}
					}
				}
				return nil, errors.New("unavailable")
			}}, convert: func(input io.Reader, name string, args []string) ([]byte, error) {
				if name != "/usr/bin/plutil" || args[len(args)-1] != "-" {
					t.Fatalf("expected plist parser to read from stdin, got %s %v", name, args)
				}
				data, err := io.ReadAll(input)
				if err != nil || string(data) != testPlist(tc.label, tc.program) {
					return nil, errors.New("invalid plist")
				}
				switch args[1] {
				case "Label":
					return []byte(tc.label), nil
				case "Program":
					return []byte(tc.program), nil
				default:
					return nil, errors.New("missing key")
				}
			}}
			ds := NewDaemonScanner(t.TempDir(), runner)
			ds.goos, ds.euid, ds.homeDir, ds.systemRoot = tc.os, tc.uid, filepath.Join(root, "home"), root
			ds.fileOwner = func(os.FileInfo) (uint32, bool) {
				owner, err := strconv.ParseUint(tc.owner, 10, 32)
				return uint32(owner), err == nil
			}
			items, err := ds.ScanDaemonsAndOS(context.Background())
			if err != nil {
				t.Fatal(err)
			}
			got := make(map[string]string)
			for _, item := range items {
				if item.TargetType == models.TargetDaemon {
					got[item.Name] = item.ServiceStatus
				}
			}
			if !maps.Equal(got, tc.want) || len(items) != len(tc.want) {
				t.Fatalf("daemon inventory = %+v, want %v", items, tc.want)
			}
			if tc.duplicateTarget != "" && calls[tc.duplicateTarget] != 1 {
				t.Fatalf("%q queried %d times, want 1", tc.duplicateTarget, calls[tc.duplicateTarget])
			}
		})
	}
}
