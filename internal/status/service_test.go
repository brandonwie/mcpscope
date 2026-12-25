package status

import (
	"context"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/brandonwie/mcpscope/internal/broker"
	"github.com/brandonwie/mcpscope/internal/manifest"
	"github.com/brandonwie/mcpscope/internal/version"
)

// withoutSystemd keeps a test away from the systemd of the computer that it runs on.
func withoutSystemd(t *testing.T) {
	t.Helper()
	was := SystemdFolder
	t.Cleanup(func() { SystemdFolder = was })
	SystemdFolder = filepath.Join(t.TempDir(), "no-systemd")
}

func on(t *testing.T, system string) {
	t.Helper()
	was := goos
	t.Cleanup(func() { goos = was })
	goos = system
}

// fakeSystemd plays a computer with systemd, whose systemctl ends with this exit status.
func fakeSystemd(t *testing.T, exit string) {
	t.Helper()
	withoutSystemd(t)
	SystemdFolder = t.TempDir()
	bin := t.TempDir()
	script := "#!/bin/sh\n[ \"$*\" = '--user show-environment' ] || exit 9\nexit " + exit + "\n"
	if err := os.WriteFile(filepath.Join(bin, "systemctl"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin)
}

func TestOtherBuild(t *testing.T) {
	const own = version.Version
	for _, tc := range []struct {
		service broker.DaemonInfo
		commit  string // of this program
		want    bool
	}{
		{broker.DaemonInfo{Version: own, Commit: "aaa", Revision: 7}, "aaa", false},
		{broker.DaemonInfo{Version: own, Commit: "bbb", Revision: 7}, "aaa", true},
		{broker.DaemonInfo{Version: "0.3.2"}, "aaa", true},
		{broker.DaemonInfo{Version: own}, "aaa", true},                // before 0.4 it did not tell its commit
		{broker.DaemonInfo{Version: own, Commit: "aaa"}, "aaa", true}, // or count its revisions
		// A program that does not know its commit can only compare the versions.
		{broker.DaemonInfo{Version: own, Commit: "bbb", Revision: 7}, "", false},
		{broker.DaemonInfo{Version: "0.3.2", Commit: "bbb", Revision: 7}, "", true},
	} {
		if got := OtherBuild(&tc.service, tc.commit); got != tc.want {
			t.Errorf("%+v and commit %q: got %v", tc.service, tc.commit, got)
		}
	}
}

func TestHowToStartTheService(t *testing.T) {
	const install, serve = "mcpscope service install", "mcpscope serve"
	for name, tc := range map[string]struct {
		system string
		setUp  func(*testing.T)
		want   string
	}{
		"macOS":                              {"darwin", withoutSystemd, install},
		"Linux with systemd for the user":    {"linux", func(t *testing.T) { fakeSystemd(t, "0") }, install},
		"Linux with systemd for others only": {"linux", func(t *testing.T) { fakeSystemd(t, "1") }, serve},
		"Linux without systemd":              {"linux", func(t *testing.T) { fakeSystemd(t, "0"); withoutSystemd(t) }, serve},
		"Linux without systemctl":            {"linux", func(t *testing.T) { fakeSystemd(t, "0"); t.Setenv("PATH", t.TempDir()) }, serve},
	} {
		t.Run(name, func(t *testing.T) {
			_, path := fixture(t, &manifest.Manifest{})
			on(t, tc.system)
			tc.setUp(t)
			if got := CanInstallService(context.Background()); got != (tc.want == install) {
				t.Errorf("CanInstallService says %v", got)
			}
			got := collect(t, path).Attention
			if len(got) != 1 || got[0].Code != "service_offline" || got[0].Command != tc.want {
				t.Errorf("got %+v, want %s", got, tc.want)
			}
		})
	}
}

// A command can only restart an installed service. Every other one belongs to the app or the
// terminal that started it.
func TestHowToRestartTheService(t *testing.T) {
	const restart, install = "mcpscope service restart", "mcpscope service install"
	systemd := func(t *testing.T) { fakeSystemd(t, "0") }
	for name, tc := range map[string]struct {
		system         string
		setUp          func(*testing.T)
		file           string // of the installed service, in the home folder
		command, first string
	}{
		"macOS":                          {"darwin", withoutSystemd, "Library/LaunchAgents/dev.brandonwie.mcpscope.daemon.plist", restart, ""},
		"macOS, not installed":           {"darwin", withoutSystemd, "", install, "First quit the MCPScope app, or the terminal that runs it."},
		"Linux":                          {"linux", systemd, ".config/systemd/user/dev.brandonwie.mcpscope.daemon.service", restart, ""},
		"Linux, not installed":           {"linux", systemd, "", install, "First stop it in the terminal that runs it."},
		"Linux without a way to install": {"linux", withoutSystemd, "", restart, ""}, // it says how to do it by hand
	} {
		t.Run(name, func(t *testing.T) {
			home, path := fixture(t, &manifest.Manifest{
				Servers: map[string]manifest.ServerConfig{"linear": {Transport: "http", URL: "https://mcp.example.com/linear"}},
				Repos:   map[string]manifest.RepoConfig{"web-app": {Path: "$HOME", Vendors: []string{"claude"}, Servers: map[string]manifest.ServerToggle{"linear": {Enabled: true}}}},
			})
			on(t, tc.system)
			tc.setUp(t)
			if tc.file != "" {
				file := filepath.Join(home, tc.file)
				if err := os.MkdirAll(filepath.Dir(file), 0o755); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(file, nil, 0o600); err != nil {
					t.Fatal(err)
				}
			}
			stub(t, home, map[string]http.HandlerFunc{"/healthz": reply(health), "/api/v1/servers": reply(`{"success":true,"data":{"servers":[]}}`)})
			s := collect(t, path)
			if got := codes(s.Attention); got != "service_outdated , server_error linear" {
				t.Fatalf("attention %q", got)
			}
			shown := strings.Join(strings.Fields(text(s, "", false)), " ")
			for _, a := range s.Attention {
				if a.Action != "restart_service" || a.Command != tc.command || !strings.Contains(shown, strings.TrimSpace(a.Detail+" "+tc.first)+" "+tc.command) {
					t.Errorf("want %q and %q, got %+v in\n%s", tc.first, tc.command, a, shown)
				}
				// The app has its own way to restart the service that it started.
				if strings.Contains(a.Detail, "First") {
					t.Errorf("the app would show %q", a.Detail)
				}
			}
		})
	}
}
