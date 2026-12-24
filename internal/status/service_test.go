package status

import (
	"context"
	"os"
	"path/filepath"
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
