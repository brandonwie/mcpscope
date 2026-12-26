package main

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/brandonwie/mcpscope/internal/daemon"
	"github.com/brandonwie/mcpscope/internal/manifest"
)

func TestASlowServerIsNotAServiceThatIsDown(t *testing.T) {
	limit := remoteTimeout
	remoteTimeout = 200 * time.Millisecond
	defer func() { remoteTimeout = limit }()
	home := testHome(t)
	saveFixture(t, home)
	fakeService(t, home, func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)
		if r.URL.Path != "/healthz" { // the service waits for linear
			<-r.Context().Done()
		}
	})
	if _, err := captureRun(t, "login", "linear"); err == nil || !strings.Contains(err.Error(), "linear did not answer in time") || strings.Contains(err.Error(), "service") {
		t.Errorf("login: %v", err)
	}
}

// A sign-in can take a minute. Nobody should wait that long to hear that the service itself has a problem.
func TestLoginWithAServiceInTrouble(t *testing.T) {
	home := testHome(t)
	saveFixture(t, home)
	var hangs atomic.Bool
	hangs.Store(true)
	fakeService(t, home, func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)
		switch {
		case hangs.Load():
			<-r.Context().Done()
		case r.URL.Path != "/healthz": // it stops during the call
			if conn, _, err := w.(http.Hijacker).Hijack(); err == nil {
				_ = conn.Close()
			}
		}
	})
	start := time.Now()
	if _, err := captureRun(t, "login", "linear"); err == nil || !strings.HasPrefix(err.Error(), "the MCPScope service does not answer. ") || time.Since(start) > 10*time.Second {
		t.Errorf("after %s: %v", time.Since(start), err)
	}
	hangs.Store(false)
	if _, err := captureRun(t, "login", "linear"); err == nil || err.Error() != "the MCPScope service stopped before it answered. Run the command again" {
		t.Errorf("a service that stops: %v", err)
	}
}

func TestServeSaysWhoHasItsPlace(t *testing.T) {
	home := testHome(t)
	path := saveFixture(t, home)
	d, err := daemon.New(daemon.Options{ManifestPath: path, StateDir: home, ListenAddr: "127.0.0.1:0", WorktreeWatchInterval: -1})
	if err != nil {
		t.Fatal(err)
	}
	if err := d.Start(); err != nil {
		t.Fatal(err)
	}
	stop := func() { _ = d.Shutdown(context.Background()) }
	defer stop()
	other, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer other.Close()
	try := func(what, address, want string) {
		t.Helper()
		r := launch(t, commandProcess("serve", "--listen", address))
		if code := r.exitCode(t); code != 1 || !strings.Contains(r.stderr.String(), want) {
			t.Errorf("%s: exit %d, stderr %q", what, code, r.stderr.String())
		}
	}
	try("the same socket", "127.0.0.1:0", "the MCPScope service already runs")
	try("the same port", other.Addr().String(), "the MCPScope service already runs")
	stop()
	address := other.Addr().String()
	try("the port of another program", address, " has the address of the service, "+address+". Quit that program, or change base_url in ~/manifest.json\n")
	if runtime.GOOS == "darwin" { // every Mac has lsof
		try("the port of another program", address, fmt.Sprintf(" (process %d) has the address", os.Getpid()))
	}
}

// The system itself says only "invalid argument".
func TestServeNamesASocketPathThatIsTooLong(t *testing.T) {
	home := testHome(t)
	saveFixture(t, home)
	refuses(t, "serve --listen 127.0.0.1:0 --state-dir "+filepath.Join(home, strings.Repeat("long", 40)),
		"the path of the control socket is too long (", "Choose a folder with a shorter path in MCPSCOPE_STATE_DIR")
}

// A connection without a request keeps the service for its whole limit of 5 seconds. Somebody who presses
// Ctrl-C again does not want to wait for it.
func TestASecondSignalEndsTheServiceAtOnce(t *testing.T) {
	saveFixture(t, testHome(t))
	cmd := commandProcess("serve", "--listen", "127.0.0.1:0")
	stderr, err := cmd.StderrPipe()
	if err != nil {
		t.Fatal(err)
	}
	r := launch(t, cmd)
	line, _ := bufio.NewReader(stderr).ReadString('\n')
	at := regexp.MustCompile(`127\.0\.0\.1:\d+`).FindString(line)
	conn, err := net.Dial("tcp", at)
	if err != nil {
		t.Fatalf("%q: %v", line, err)
	}
	defer conn.Close()
	for {
		_ = cmd.Process.Signal(syscall.SIGTERM)
		select {
		case <-r.ended:
			if state := cmd.ProcessState; !state.Sys().(syscall.WaitStatus).Signaled() {
				t.Errorf("the service waits for the connection: %v", state)
			}
			return
		case <-time.After(50 * time.Millisecond):
		}
	}
}

// Nobody can listen at such a path, so each command names the reason, and none says to start the service.
func TestNoCommandReachesASocketWithALongPath(t *testing.T) {
	home := testHome(t)
	saveFixture(t, home)
	t.Setenv("MCPSCOPE_STATE_DIR", filepath.Join(home, strings.Repeat("long", 40)))
	for _, line := range []string{
		"serve --listen 127.0.0.1:0", "version", "broker status", "status", "doctor", "activity", "pause linear", "cache mode on", "verify web-app linear", "login linear",
	} {
		out, err := captureRun(t, strings.Fields(line)...)
		if err != nil {
			out += err.Error()
		}
		out = strings.Join(strings.Fields(out), " ") // status breaks its lines
		if !strings.Contains(out, "path of the control socket is too long (") || !strings.Contains(out, "Choose a folder with a shorter path in MCPSCOPE_STATE_DIR: ~/longlong") {
			t.Errorf("%s does not name the reason:\n%s", line, out)
		}
		if strings.Contains(out, "invalid argument") || strings.Contains(out, "service install") || strings.Contains(out, "mcpscope serve") || strings.Contains(out, "dial unix") {
			t.Errorf("%s says more than that:\n%s", line, out)
		}
	}
	if err := (serviceStatus{}).canStart(); err == nil || !strings.Contains(err.Error(), "the path of the control socket is too long (") {
		t.Errorf("a service could start: %v", err)
	}
	succeeds(t, "remove github") // without a service there is nobody to tell

	path := filepath.Join(home, "manifest.json")
	m := readManifest(t, path)
	m.Broker.SocketPath = "$HOME/" + strings.Repeat("own", 40) + ".sock"
	if err := manifest.Save(path, m); err != nil {
		t.Fatal(err)
	}
	if out := succeeds(t, "broker status", "Choose a shorter path for it: ~/ownown"); strings.Contains(out, "MCPSCOPE_STATE_DIR") {
		t.Errorf("another state folder does not help here:\n%s", out)
	}
}
