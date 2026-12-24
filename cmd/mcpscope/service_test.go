package main

import (
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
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
	case "bootout":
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
	info := fmt.Sprintf(`{"instance_id":"start-%d"}`, f.starts)
	f.stop = fakeService(f.t, f.home, func(w http.ResponseWriter, _ *http.Request) { _, _ = io.WriteString(w, info) })
}

func TestServiceRestart(t *testing.T) {
	home := testHome(t)
	manager := &fakeServiceManager{t: t, home: home}
	oldLaunchctl, oldSystemctl := launchctl, systemctl
	launchctl, systemctl = manager.call, manager.call
	defer func() { launchctl, systemctl = oldLaunchctl, oldSystemctl }()

	_, err := captureRun(t, "service", "restart")
	if err == nil || !strings.Contains(err.Error(), "not installed") || !strings.Contains(err.Error(), "mcpscope service install") {
		t.Errorf("restart without a service: %v", err)
	}

	file := servicePath(home)
	if err := os.MkdirAll(filepath.Dir(file), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(file, []byte("/opt/old/mcpscope serve"), 0o644); err != nil {
		t.Fatal(err)
	}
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
	if runtime.GOOS == "linux" {
		stopAndStart = []string{"daemon-reload", "restart"}
	}
	manager.calls = slices.DeleteFunc(manager.calls, func(c string) bool { return !slices.Contains(stopAndStart, c) })
	if !slices.Equal(manager.calls, stopAndStart) {
		t.Errorf("the service manager got %v, want %v", manager.calls, stopAndStart)
	}
	if data, err := os.ReadFile(file); err != nil || strings.Contains(string(data), "/opt/old") || !strings.Contains(string(data), ownPath()) {
		t.Errorf("the service still starts the old command: %s %v", data, err)
	}
	if text, err := captureRun(t, "service", "restart"); err != nil || !strings.Contains(text, "Restarted the service") {
		t.Errorf("%q, %v", text, err)
	}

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
