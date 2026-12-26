package main

import (
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/brandonwie/mcpscope/internal/manifest"
	"github.com/brandonwie/mcpscope/internal/status"
	"github.com/brandonwie/mcpscope/internal/term"
)

// withoutSystemd plays a Linux computer where nothing can keep the service running, such as a container.
func withoutSystemd(t *testing.T) (home string, calls *[]string) {
	t.Helper()
	on(t, "linux")
	was := canInstall
	t.Cleanup(func() { canInstall = was })
	canInstall = func() bool { return false }
	calls = &[]string{}
	manageWith(t, func(args ...string) error {
		*calls = append(*calls, args[0])
		return os.ErrNotExist
	})
	return testHome(t), calls
}

func TestLinuxWithoutSystemd(t *testing.T) {
	home, calls := withoutSystemd(t)
	const byHand = "This computer has no systemd for your user, so your own start-up script must keep `mcpscope serve` running."
	fails := func(verb, want string) {
		t.Helper()
		if out, err := captureRun(t, "service", verb); err == nil || err.Error() != want || exitCode(err) != 1 || out != "" {
			t.Errorf("%s: %v\n%s", verb, err, out)
		}
	}

	if out := succeeds(t, "service status"); out != "The service is not running. Start it with: mcpscope serve\n"+byHand+"\n" {
		t.Errorf("without a service:\n%s", out)
	}
	fails("install", "this host has no systemd user services, so start `mcpscope serve` from its own startup script")
	fails("restart", "this host has no systemd user services, so start `mcpscope serve` from its own startup script")
	if got := startCommand(); got != "mcpscope serve" {
		t.Errorf("start it with %s", got)
	}

	info := `{"version":"9.9.9","instance_id":"one","pid":4711}`
	fakeService(t, home, func(w http.ResponseWriter, _ *http.Request) { _, _ = io.WriteString(w, info) })
	if out := succeeds(t, "service status"); out != "The service is running. "+byHand+"\n" {
		t.Errorf("with a service:\n%s", out)
	}
	if s := decode[serviceStatus](t, succeeds(t, "service status --json")); s.CanInstall || s.Installed || !s.SocketAlive || s.ServiceBinary != "" || s.RunsThisBinary {
		t.Errorf("%+v", s)
	}
	fails("install", "this host has no systemd user services, so start `mcpscope serve` from its own startup script")
	fails("restart", "MCPScope did not start the service that runs now (process 4711), so it cannot restart it. End it with: kill 4711. "+
		"Then start `mcpscope serve` as before, if your start-up script does not do that.")
	breakKeyStore(t, home) // then whoever ends it by hand has none any more
	fails("restart", cannotStart+goesOn+damagedStore)
	if err := os.Rename(manifest.VaultDir(home), manifest.VaultDir(home)+"-damaged"); err != nil {
		t.Fatal(err)
	}
	info = `{"version":"0.3.2","instance_id":"one"}`
	fails("restart", "MCPScope did not start the service that runs now, so it cannot restart it. "+
		"End it, and then start `mcpscope serve` as before, if your start-up script does not do that.")
	succeeds(t, "service uninstall", "running")
	if hint := restartHint(); hint != ". Restart it with: mcpscope service restart" { // it says how to do it by hand
		t.Error(hint)
	}

	if _, err := os.Stat(servicePath(home)); err == nil {
		t.Error("a refused command left a unit file")
	}
	file := installServiceFile(t) // from the time before the container
	if out := succeeds(t, "service status", "The service is running. "+byHand+"\n"); strings.Contains(out, "by itself") {
		t.Errorf("with a file that nobody reads:\n%s", out)
	}
	fails("uninstall", "this host has no systemd user services that could stop the service. If none runs, delete this file: ~/.config/systemd/user/dev.brandonwie.mcpscope.daemon.service")
	if _, err := os.Stat(file); err != nil {
		t.Error("the refused command deleted the file")
	}
	if slices.ContainsFunc(*calls, func(c string) bool { return c != "is-active" }) {
		t.Errorf("systemctl got %v", *calls)
	}
}

// The check itself is in internal/status. Here a command asks it, on the system of this computer.
func TestCanInstall(t *testing.T) {
	testHome(t)
	manageWith(t, func(...string) error { return os.ErrNotExist })
	was, folder := canInstall, status.SystemdFolder
	t.Cleanup(func() { canInstall, status.SystemdFolder = was, folder })
	canInstall = realCanInstall
	bin := t.TempDir()
	if err := os.WriteFile(filepath.Join(bin, "systemctl"), []byte("#!/bin/sh\nexit 0\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin)
	for _, systemd := range []string{t.TempDir(), "/no-systemd-in-tests"} {
		status.SystemdFolder = systemd
		want := runtime.GOOS == "darwin" || systemd != "/no-systemd-in-tests"
		if s := decode[serviceStatus](t, succeeds(t, "service status --json")); s.CanInstall != want {
			t.Errorf("can_install is %v with %s", s.CanInstall, systemd)
		}
	}
}

// A Linux computer has no app, no menu bar and no Mac keys.
func TestLinuxTextsDoNotNameTheApp(t *testing.T) {
	home := testHome(t)
	saveFixture(t, home)
	manageWith(t, func(...string) error { return os.ErrNotExist })
	on(t, "linux")
	onlyOnAMac := regexp.MustCompile(`(?im)^.*(\bapps?\b|\bmenu bar\b|\bfinder\b|\bdock\b|\bthis mac\b|\bcmd\b|⌘|/Applications).*$`)
	check := func(state string, lines ...string) {
		t.Helper()
		for _, line := range lines {
			out, err := captureRun(t, strings.Split(line, " ")...)
			if err != nil {
				out += "\n" + err.Error()
			}
			for _, found := range onlyOnAMac.FindAllString(strings.ReplaceAll(out, "web-app", "docs-site"), -1) {
				t.Errorf("%s %s: %s", line, state, found)
			}
		}
	}
	check("on its own", "help", "__complete ")
	for _, c := range allCommands() {
		if !c.app {
			check("on its own", "help "+c.name, "__complete "+c.name+" --")
		}
	}
	lines := []string{"version", "service status", "service install", "service restart", "on notion --repo web-app", "login notion", "broker status"}
	if runtime.GOOS != "darwin" { // the packages below look for the real system
		lines = append(lines, "status", "doctor")
	}
	check("without a service", lines...)
	fakeService(t, home, func(w http.ResponseWriter, _ *http.Request) {
		_, _ = io.WriteString(w, `{"version":"0.3.2","instance_id":"one"}`)
	})
	check("with an old service that nobody installed", lines...)
	installServiceFile(t)
	check("with an installed service", lines...)
}

func TestLinuxHangingServiceWithoutSystemd(t *testing.T) {
	home, _ := withoutSystemd(t)
	fakeService(t, home, func(_ http.ResponseWriter, r *http.Request) { <-r.Context().Done() })
	out := succeeds(t, "service status")
	if !strings.Contains(out, "does not answer") || !strings.Contains(out, "Ctrl-C") || strings.Contains(out, "not running") {
		t.Errorf("status: %s", out)
	}
	for _, err := range []error{
		startError(manifest.DefaultManifestPath(), manifest.SocketPath(home), fmt.Errorf("daemon already listening")),
		func() error { _, err := captureRun(t, "service", "restart"); return err }(),
	} {
		if err == nil || !strings.Contains(err.Error(), "Ctrl-C") || !strings.Contains(err.Error(), "mcpscope serve") {
			t.Errorf("missing recovery step: %v", err)
		}
	}
}

func TestHungManualServiceBesideAnotherInstallation(t *testing.T) {
	testHome(t)
	s := serviceStatus{Platform: "darwin", CanInstall: true, Loaded: true, Unresponsive: true, Reason: otherSetup,
		installed: serviceEntry{stateDir: "/tmp/other-state", settings: "/tmp/other-state/manifest.json"}}
	out, _ := capture(t, func() error { s.print(term.New(os.Stdout)); return nil })
	if !strings.Contains(out, "does not answer") || !strings.Contains(out, "Ctrl-C") || strings.Contains(out, "not running") {
		t.Errorf("status: %s", out)
	}
}
