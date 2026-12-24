package main

import (
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/brandonwie/mcpscope/internal/manifest"
	"github.com/brandonwie/mcpscope/internal/onboard"
)

// testHome gives a test its own home folder, which is also its MCPScope folder. The path is
// short, because the path of a Unix socket has a limit of about 100 bytes.
func testHome(t *testing.T) string {
	t.Helper()
	home, err := os.MkdirTemp("/tmp", "mcp-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(home) })
	if home, err = filepath.EvalSymlinks(home); err != nil {
		t.Fatal(err)
	}
	t.Setenv("HOME", home)
	t.Setenv("MCPSCOPE_HOME", home)
	return home
}

// saveFixture writes a manifest with a server of every kind and two connected repositories.
// It also makes two repositories that are not connected: api-server and mobile-app.
func saveFixture(t *testing.T, home string) string {
	t.Helper()
	for _, name := range []string{"web-app", "docs-site", "api-server", "mobile-app"} {
		if out, err := exec.Command("git", "init", "-q", "-b", "main", filepath.Join(home, name)).CombinedOutput(); err != nil {
			t.Fatalf("git init: %v\n%s", err, out)
		}
	}
	m := newManifest()
	m.Servers = map[string]manifest.ServerConfig{
		"notion":         {Transport: "http", URL: "https://notion.example.com/mcp"},
		"linear":         {Transport: "http", URL: "https://linear.example.com/mcp", BrokerID: "linear-team"},
		"sentry":         {Transport: "http", URL: "https://sentry.example.com/mcp", AuthTier: "vaulted_header", Headers: map[string]string{"X-Api-Key": onboard.HeaderRef("sentry", "X-Api-Key")}},
		"github":         {Transport: "http", URL: "https://github.example.com/mcp", AuthTier: "vendor_managed"},
		"playwright":     {Transport: "stdio", Command: "npx", Args: []string{"-y", "@playwright/mcp"}},
		"postgres-local": {Transport: "stdio", Command: "postgres-mcp", StdioMode: "direct"},
	}
	m.Repos = map[string]manifest.RepoConfig{
		"web-app":   {Path: "$HOME/web-app", Vendors: []string{"claude", "codex"}, Servers: map[string]manifest.ServerToggle{"linear": {Enabled: true}}},
		"docs-site": {Path: "$HOME/docs-site", Vendors: []string{"claude"}, Servers: map[string]manifest.ServerToggle{"linear": {Enabled: true}}},
	}
	path := filepath.Join(home, "manifest.json")
	if err := manifest.Save(path, m); err != nil {
		t.Fatal(err)
	}
	return path
}

func readManifest(t *testing.T, path string) *manifest.Manifest {
	t.Helper()
	m, err := manifest.Load(path)
	if err != nil {
		t.Fatal(err)
	}
	return m
}

// fakeService answers on the control socket of home until the test ends or stops it.
func fakeService(t *testing.T, home string, handle http.HandlerFunc) (stop func()) {
	t.Helper()
	socket := manifest.SocketPath(home)
	if err := os.MkdirAll(filepath.Dir(socket), 0o700); err != nil {
		t.Fatal(err)
	}
	ln, err := net.Listen("unix", socket)
	if err != nil {
		t.Fatal(err)
	}
	srv := &http.Server{Handler: handle}
	go srv.Serve(ln)
	stop = func() { srv.Close() }
	t.Cleanup(stop)
	return stop
}

// runningCommand is the real command in its own process.
type runningCommand struct {
	cmd    *exec.Cmd
	stderr strings.Builder // read it only after the end
	ended  chan struct{}
}

func launch(t *testing.T, cmd *exec.Cmd) *runningCommand {
	t.Helper()
	r := &runningCommand{cmd: cmd, ended: make(chan struct{})}
	cmd.Stderr = &r.stderr
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	go func() {
		_ = cmd.Wait()
		close(r.ended)
	}()
	t.Cleanup(func() {
		_ = cmd.Process.Kill()
		<-r.ended
	})
	return r
}

// exitCode waits for the end.
func (r *runningCommand) exitCode(t *testing.T) int {
	t.Helper()
	select {
	case <-r.ended:
	case <-time.After(20 * time.Second):
		t.Fatalf("%v did not end", r.cmd.Args[1:])
	}
	return r.cmd.ProcessState.ExitCode()
}

// launchWithPipes also returns the other ends of its input and output.
func launchWithPipes(t *testing.T, args ...string) (r *runningCommand, stdin, stdout *os.File) {
	t.Helper()
	in, stdin, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	stdout, out, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	cmd := commandProcess(args...)
	cmd.Stdin, cmd.Stdout = in, out
	r = launch(t, cmd)
	in.Close()
	out.Close()
	t.Cleanup(func() {
		stdin.Close()
		stdout.Close()
	})
	return r, stdin, stdout
}
