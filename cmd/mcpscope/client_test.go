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
