package main

import (
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

// fakeServiceManager stands in for launchd and systemd. The service that it starts is the
// fake one, so the test sees what a real start would bring.
type fakeServiceManager struct {
	t      *testing.T
	home   string
	calls  []string
	loaded bool
	starts int
	stop   func()
}

func (f *fakeServiceManager) call(args ...string) error {
	f.calls = append(f.calls, args[0])
	switch args[0] {
	case "print", "is-active":
		if !f.loaded {
			return errors.New("not loaded")
		}
	case "bootout", "disable":
		f.loaded = false
		f.stop()
	case "bootstrap", "restart":
		if f.loaded {
			f.stop()
		}
		f.start()
	}
	return nil
}

func (f *fakeServiceManager) start() {
	f.loaded = true
	f.starts++
	info := fmt.Sprintf(`{"version":"9.9.9","instance_id":"start-%d"}`, f.starts)
	f.stop = fakeService(f.t, f.home, func(w http.ResponseWriter, _ *http.Request) { _, _ = io.WriteString(w, info) })
}

// manageWith makes call the service manager of this test.
func manageWith(t *testing.T, call func(args ...string) error) {
	t.Helper()
	oldLaunchctl, oldSystemctl := launchctl, systemctl
	launchctl, systemctl = call, call
	t.Cleanup(func() { launchctl, systemctl = oldLaunchctl, oldSystemctl })
}

func TestServiceInstall(t *testing.T) { onBoth(t, testServiceInstall) }

func testServiceInstall(t *testing.T) {
	home := testHome(t)
	manager := &fakeServiceManager{t: t, home: home}
	manageWith(t, manager.call)
	file := servicePath(home)

	// The app gets only the short PATH of launchd, which has no npx and no uvx.
	shell := filepath.Join(home, "shell")
	if err := os.WriteFile(shell, []byte("#!/bin/sh\necho Hello\n[ \"$1\" = -ilc ] && PATH=/opt/tools/bin:/usr/bin exec /usr/bin/env\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("SHELL", shell)
	for _, tc := range []struct{ what, path, want string }{
		{"the PATH of a terminal", "/opt/homebrew/bin:/usr/bin:/bin", "/opt/homebrew/bin:/usr/bin:/bin"},
		{"the PATH of the app", "/usr/bin:/bin:/usr/sbin:/sbin", "/opt/tools/bin:/usr/bin"},
	} {
		t.Setenv("PATH", tc.path)
		out, err := captureRun(t, "service", "install")
		if err != nil || !strings.Contains(out, "Installed the service. It runs version 9.9.9.") {
			t.Fatalf("%s: %v\n%s", tc.what, err, out)
		}
		if data, err := os.ReadFile(file); err != nil || !strings.Contains(string(data), tc.want) {
			t.Errorf("%s: %v, want %s in\n%s", tc.what, err, tc.want, data)
		}
	}
	if s := decode[serviceStatus](t, succeeds(t, "service status --json")); s.ServiceBinary != ownPath() || !s.RunsThisBinary || !s.CanInstall {
		t.Errorf("after the install: %+v", s)
	}
	succeeds(t, "service uninstall", "Removed the service.\nThe service is not installed.")
	if _, err := os.Stat(file); err == nil || manager.loaded {
		t.Error("the service is still there")
	}
	t.Setenv("SHELL", filepath.Join(home, "no-shell"))
	if got := pathForService(); got != "/usr/bin:/bin:/usr/sbin:/sbin" {
		t.Errorf("without a login shell: %s", got)
	}
}

// The service manager is content as soon as the process started.
func TestServiceThatDoesNotStart(t *testing.T) { onBoth(t, testServiceThatDoesNotStart) }

func testServiceThatDoesNotStart(t *testing.T) {
	home := testHome(t)
	limit := startLimit
	startLimit = 100 * time.Millisecond
	defer func() { startLimit = limit }()
	manageWith(t, func(args ...string) error {
		if args[0] == "print" || args[0] == "is-active" {
			return errors.New("not loaded")
		}
		return nil
	})
	out, err := captureRun(t, "service", "install", "--json")
	if err == nil || !strings.Contains(err.Error(), "does not answer") || !strings.Contains(err.Error(), "~/logs/daemon.log") {
		t.Errorf("nobody answers, but install says %v", err)
	}
	if s := decode[serviceStatus](t, out); !s.Installed || s.SocketAlive {
		t.Errorf("%+v", s)
	}
	if err := os.Remove(servicePath(home)); err != nil {
		t.Fatal(err)
	}

	// The one of the app has the address, so an installed one could not start.
	fakeService(t, home, func(w http.ResponseWriter, _ *http.Request) {
		_, _ = io.WriteString(w, `{"instance_id":"app","pid":4711}`)
	})
	if _, err := captureRun(t, "service", "install"); err == nil || !strings.Contains(err.Error(), "the one that runs now (process 4711). First "+howToStop()+", then run: mcpscope service install") {
		t.Errorf("next to the service of the app: %v", err)
	}
	if _, err := os.Stat(servicePath(home)); err == nil {
		t.Error("the refused install left its file")
	}
}

func TestServiceRestart(t *testing.T) { onBoth(t, testServiceRestart) }

func testServiceRestart(t *testing.T) {
	home := testHome(t)
	manager := &fakeServiceManager{t: t, home: home}
	manageWith(t, manager.call)

	_, err := captureRun(t, "service", "restart")
	if err == nil || !strings.Contains(err.Error(), "not installed") || !strings.Contains(err.Error(), "mcpscope service install") {
		t.Errorf("restart without a service: %v", err)
	}

	file := installServiceFile(t)
	manager.start()
	manager.calls = nil
	out, err := captureRun(t, "service", "restart", "--json")
	if err != nil {
		t.Fatal(err)
	}
	if s := decode[serviceStatus](t, out); !s.Installed || !s.Loaded || !s.SocketAlive {
		t.Errorf("after the restart: %+v", s)
	}
	stopAndStart := []string{"bootout", "bootstrap"}
	if goos == "linux" {
		stopAndStart = []string{"daemon-reload", "restart"}
	}
	manager.calls = slices.DeleteFunc(manager.calls, func(c string) bool { return !slices.Contains(stopAndStart, c) })
	if !slices.Equal(manager.calls, stopAndStart) {
		t.Errorf("the service manager got %v, want %v", manager.calls, stopAndStart)
	}
	if data, err := os.ReadFile(file); err != nil || strings.Contains(string(data), "/opt/old") || !strings.Contains(string(data), ownPath()) {
		t.Errorf("the service still starts the old command: %s %v", data, err)
	}
	succeeds(t, "service restart", "Restarted the service. It runs version 9.9.9.\nThe service is running.")

	// The app started the service that runs, so the service manager cannot restart it.
	launchctl = func(args ...string) error {
		if args[0] == "print" {
			return errors.New("not loaded")
		}
		return nil
	}
	systemctl = launchctl
	if _, err := captureRun(t, "service", "restart"); err == nil || !strings.Contains(err.Error(), "did not restart") {
		t.Errorf("the old service still runs, but restart reported %v", err)
	}
}
