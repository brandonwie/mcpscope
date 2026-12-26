package main

import (
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/brandonwie/mcpscope/internal/manifest"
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
	fails  map[string]int // how many of the next calls with this word fail
}

func (f *fakeServiceManager) call(args ...string) error {
	f.calls = append(f.calls, args[0])
	if args[0] == "restart" { // systemd stops the old one first
		f.end()
	}
	if f.fails[args[0]] > 0 {
		f.fails[args[0]]--
		return fmt.Errorf("%s: exit status 5", strings.Join(args, " "))
	}
	switch args[0] {
	case "print", "is-active":
		if !f.loaded {
			return errors.New("not loaded")
		}
	case "bootout", "disable":
		f.end()
	case "bootstrap", "restart":
		if f.loaded { // launchd has one service for each name
			return errors.New("bootstrap: exit status 5")
		}
		f.start()
	}
	return nil
}

func (f *fakeServiceManager) end() {
	if f.loaded {
		f.loaded = false
		f.stop()
	}
}

// changes returns the calls that do more than look, and forgets all calls.
func (f *fakeServiceManager) changes() []string {
	calls := slices.DeleteFunc(f.calls, func(c string) bool { return c == "print" || c == "is-active" })
	f.calls = nil
	return calls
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

// A start that fails puts back what was there, and the text says what runs now.
func TestServiceStartThatFails(t *testing.T) { onBoth(t, testServiceStartThatFails) }

func testServiceStartThatFails(t *testing.T) {
	home := testHome(t)
	manager := &fakeServiceManager{t: t, home: home, fails: map[string]int{}}
	manageWith(t, manager.call)
	system, start, stop := "macOS", "bootstrap", "bootout"
	if goos == "linux" {
		system, start, stop = "systemd", "restart", "disable"
	}
	fails := func(verb, want string) {
		t.Helper()
		_, err := captureRun(t, "service", verb)
		words, raw, _ := strings.Cut(fmt.Sprint(err), "\n")
		if words != system+want || strings.Count(raw, "exit status 5") != 1 {
			t.Errorf("%s: %v", verb, err)
		}
	}
	const noneRuns = " could not start the service, and none runs now. Try again with: mcpscope service install"

	manager.fails[start] = 1
	fails("install", noneRuns)
	if _, err := os.Stat(servicePath(home)); err == nil {
		t.Error("the first install failed, but its file is there")
	}

	file := installServiceFile(t)
	old := readFile(t, file)
	manager.start()
	manager.fails[start] = 1
	fails("restart", " could not start the new service, so the one from before runs again.")
	if manager.starts != 2 || !manager.loaded || readFile(t, file) != old {
		t.Errorf("the old service is not back: %d starts, and its file is\n%s", manager.starts, readFile(t, file))
	}
	limit := stopLimit
	stopLimit = 100 * time.Millisecond
	defer func() { stopLimit = limit }()
	manager.fails[stop] = 1
	fails("uninstall", " could not stop the service, so nothing was changed.")
	if goos == "darwin" {
		manager.fails[stop] = 1
		fails("install", " could not stop the service, so nothing was changed.")
	}
	if !manager.loaded || readFile(t, file) != old {
		t.Error("a service that did not stop is not as before")
	}
	manager.fails[start] = 2
	fails("install", noneRuns)
	if manager.loaded || readFile(t, file) != old {
		t.Errorf("both starts failed, and the file is\n%s", readFile(t, file))
	}
	succeeds(t, "service install", "Installed the service. It runs version 9.9.9.")
}

// launchctl ends with an error when the service needs a while to end, although launchd goes on. The new one has
// to start then, or none runs until the next login.
func TestServiceThatEndsLate(t *testing.T) {
	on(t, "darwin")
	manager := &fakeServiceManager{t: t, home: testHome(t)}
	ending := false
	manageWith(t, func(args ...string) error {
		if args[0] == "bootout" {
			ending = true
			return errors.New("bootout: exit status 36: Operation now in progress")
		}
		err := manager.call(args...)
		if ending { // the first look still finds it
			ending = false
			manager.end()
		}
		return err
	})
	installServiceFile(t)
	manager.start()
	succeeds(t, "service restart", "Restarted the service. It runs version 9.9.9.")
	succeeds(t, "service install", "Installed the service. It runs version 9.9.9.")
	succeeds(t, "service uninstall", "Removed the service.")
}

// The service that runs has read its settings before. It must not end for one that cannot read them.
func TestServiceWithDamagedSettings(t *testing.T) { onBoth(t, testServiceWithDamagedSettings) }

func testServiceWithDamagedSettings(t *testing.T) {
	home := testHome(t)
	manager := &fakeServiceManager{t: t, home: home}
	manageWith(t, manager.call)
	old := readFile(t, installServiceFile(t))
	manager.start()
	writeFile(t, manifest.DefaultManifestPath(), `{"schema_version": 1, "servers": {`)
	for _, runs := range []bool{true, false} {
		want := "MCPScope cannot read its settings, so a new service could not start. Find out more with: mcpscope doctor"
		if runs {
			want = strings.Replace(want, ". Find", ". The one that runs now still works with the settings from before, so it stays. Find", 1)
		} else {
			manager.end()
		}
		for _, verb := range []string{"install", "restart"} {
			if _, err := captureRun(t, "service", verb); err == nil || err.Error() != want {
				t.Errorf("%s: %v", verb, err)
			}
			if calls := manager.changes(); len(calls) > 0 || manager.loaded != runs || readFile(t, servicePath(home)) != old {
				t.Errorf("%s was refused, but it changed the service: %v", verb, calls)
			}
		}
	}
	succeeds(t, "service uninstall", "Removed the service.")
}

// Without its key store a new service ends at once. One that runs has the sign-ins and keys in its memory, so
// nobody may end it for that, also not by hand.
func TestServiceWithADamagedKeyStore(t *testing.T) { onBoth(t, testServiceWithADamagedKeyStore) }

func testServiceWithADamagedKeyStore(t *testing.T) {
	home := testHome(t)
	manager := &fakeServiceManager{t: t, home: home}
	manageWith(t, manager.call)
	installServiceFile(t)
	manager.start()
	refused := func(want string) {
		t.Helper()
		manager.changes()
		old, loaded := readFile(t, servicePath(home)), manager.loaded
		for _, verb := range []string{"install", "restart"} {
			if _, err := captureRun(t, "service", verb); err == nil || err.Error() != want {
				t.Errorf("%s\ngot  %v\nwant %s", verb, err, want)
			}
			if calls := manager.changes(); len(calls) > 0 || manager.loaded != loaded || readFile(t, servicePath(home)) != old {
				t.Errorf("%s was refused, but it changed the service: %v", verb, calls)
			}
		}
		succeeds(t, "service status", sentence(want)+"\n")
		command := want[strings.LastIndex(want, ": ")+2:]
		if out, err := exec.Command("sh", "-c", command).CombinedOutput(); err != nil {
			t.Fatalf("%s: %v %s", command, err, out)
		}
		started := manager.starts
		if out := succeeds(t, "service restart", "Restarted the service."); manager.starts != started+1 || strings.Contains(out, "key store") {
			t.Errorf("after the repair: %s", out)
		}
	}
	if os.Geteuid() != 0 { // root may write everywhere
		keyStore(t, home)
		noRight := func() {
			t.Helper()
			if err := os.Chmod(manifest.VaultDir(home), 0o500); err != nil {
				t.Fatal(err)
			}
		}
		noRight()
		refused(wouldMiss + noRightToWrite)
		noRight()
		manager.end() // then there is nothing that a new one could miss
		succeeds(t, "service restart", "Restarted the service.")
		if err := os.Chmod(manifest.VaultDir(home), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	breakKeyStore(t, home)
	refused(cannotStart + goesOn + damagedStore)
	breakKeyStore(t, home)
	manager.end()
	refused(cannotStart + damagedStore + "-2")
	succeeds(t, "service uninstall", "Removed the service.")

	// To end the one of the app first would leave none.
	breakKeyStore(t, home)
	fakeService(t, home, func(w http.ResponseWriter, _ *http.Request) {
		_, _ = io.WriteString(w, `{"instance_id":"app","pid":4711}`)
	})
	if _, err := captureRun(t, "service", "install"); err == nil || !strings.HasSuffix(err.Error(), "so it stays. "+damagedStore+"-3") {
		t.Errorf("next to the service of the app: %v", err)
	}
}

// The app and a terminal can install the service at the same time. The slower one must not take the file of
// the other one away.
func TestTwoInstallsAtOnce(t *testing.T) { onBoth(t, testTwoInstallsAtOnce) }

func testTwoInstallsAtOnce(t *testing.T) {
	home := testHome(t)
	manager := &fakeServiceManager{t: t, home: home}
	var one sync.Mutex
	manageWith(t, func(args ...string) error {
		one.Lock()
		defer one.Unlock()
		return manager.call(args...)
	})
	before, err := getServiceStatus()
	if err != nil {
		t.Fatal(err)
	}
	ended := make(chan error, 2)
	err = manifest.WithLock(filepath.Join(home, "service"), func() error { // a third one is at work
		for range 2 {
			go func() {
				_, _, err := changeService(before, "install")
				ended <- err
			}()
		}
		time.Sleep(300 * time.Millisecond)
		one.Lock()
		defer one.Unlock()
		if calls := manager.changes(); len(calls) > 0 {
			t.Errorf("they did not wait: %v", calls)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if err := <-ended; err != nil {
			t.Error(err)
		}
	}
	if s, err := getServiceStatus(); err != nil || !s.Installed || !s.Loaded || !s.SocketAlive {
		t.Errorf("after both: %+v, %v", s, err)
	}

	// Another program can also be faster than this one without the lock, such as an older MCPScope.
	if goos == "darwin" {
		if err := manageService(before, true); err != nil {
			t.Error(err)
		}
		if _, err := os.Stat(servicePath(home)); err != nil {
			t.Error("the slower one took the file away")
		}
	}
}

// The app reads the status next to an error too, so it must be true when nothing was done.
func TestServiceWithoutItsLock(t *testing.T) { onBoth(t, testServiceWithoutItsLock) }

func testServiceWithoutItsLock(t *testing.T) {
	home := testHome(t)
	manager := &fakeServiceManager{t: t, home: home}
	manageWith(t, manager.call)
	installServiceFile(t)
	manager.start()
	if err := os.Mkdir(filepath.Join(home, "service.lock"), 0o700); err != nil { // so nobody can get it
		t.Fatal(err)
	}
	out, err := captureRun(t, "service", "restart", "--json")
	if s := decode[serviceStatus](t, out); err == nil || !s.Installed || !s.Loaded || !s.SocketAlive || len(manager.changes()) > 0 {
		t.Errorf("%+v, %v", s, err)
	}
}

// Without its program or its file, a service does not start at the next login, although it runs now.
func TestServiceStatusOfALostService(t *testing.T) { onBoth(t, testServiceStatusOfALostService) }

func testServiceStatusOfALostService(t *testing.T) {
	home := testHome(t)
	manager := &fakeServiceManager{t: t, home: home}
	manageWith(t, manager.call)
	const runs, repair = "The service is running. It does not start again after a restart of this computer, because its ", "\nRepair it with: mcpscope service install\n"
	says := func(want string) {
		t.Helper()
		if out := succeeds(t, "service status"); out != want {
			t.Errorf("got  %swant %s", out, want)
		}
	}
	file := installServiceFile(t)
	const program = "program is gone: /opt/old/mcpscope" + repair
	says("The service is installed, but it does not answer, because its " + program + "  file: " + tilde(file) + "\n")
	manager.start()
	says(runs + program + "  file: " + tilde(file) + "\n")
	lost := "does not start again after a restart of this computer, because its program is gone: /opt/old/mcpscope."
	if out, _ := captureRun(t, "doctor"); !strings.Contains(out, lost) || !strings.Contains(out, "Repair it with: mcpscope service install\n") {
		t.Errorf("the health check says:\n%s", out)
	}
	succeeds(t, "service install", "The service is running. It starts by itself when you log in.\n")
	if out, _ := captureRun(t, "doctor"); strings.Contains(out, "is gone") {
		t.Errorf("after the repair, the health check says:\n%s", out)
	}
	if goos == "linux" { // systemd is asked only for a unit that is there
		return
	}
	if err := os.Remove(file); err != nil {
		t.Fatal(err)
	}
	says(runs + "file is gone: " + tilde(file) + repair)
	succeeds(t, "service install", "The service is running. It starts by itself when you log in.\n")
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
