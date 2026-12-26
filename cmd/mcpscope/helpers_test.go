package main

import (
	"errors"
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

// linkSettings moves the settings into a folder of their own and leaves a link, as people do with their dotfiles.
func linkSettings(t *testing.T, path string) (folder string) {
	t.Helper()
	folder = filepath.Join(filepath.Dir(path), "dotfiles")
	file := filepath.Join(folder, "manifest.json")
	if err := errors.Join(os.Mkdir(folder, 0o700), os.Rename(path, file), os.Symlink(file, path)); err != nil {
		t.Fatal(err)
	}
	return folder
}

// readOnly takes away the right to write into a folder, until the test ends or calls restore.
func readOnly(t *testing.T, folder string) (restore func()) {
	t.Helper()
	if os.Geteuid() == 0 {
		t.Skip("the administrator may write into every folder")
	}
	restore = func() { _ = os.Chmod(folder, 0o700) }
	t.Cleanup(restore)
	if err := os.Chmod(folder, 0o500); err != nil {
		t.Fatal(err)
	}
	return restore
}

// git runs Git in a folder, with a name for its commits.
func git(t *testing.T, dir string, args ...string) {
	t.Helper()
	if out, err := exec.Command("git", append([]string{"-C", dir, "-c", "user.name=t", "-c", "user.email=t@example.com"}, args...)...).CombinedOutput(); err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
}

// addWorktree makes a linked worktree of a repository.
func addWorktree(t *testing.T, repo, dir string) {
	t.Helper()
	git(t, repo, "commit", "-q", "--allow-empty", "-m", "init")
	git(t, repo, "worktree", "add", "-q", "-b", filepath.Base(dir), dir)
}

func readFile(t *testing.T, path string) string {
	t.Helper()
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(raw)
}

func writeFile(t *testing.T, path, text string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
}

// succeeds runs a command line and returns its output, which has all these texts.
func succeeds(t *testing.T, line string, wants ...string) string {
	t.Helper()
	out, err := captureRun(t, strings.Fields(line)...)
	if err != nil {
		t.Fatalf("%s: %v\n%s", line, err, out)
	}
	for _, want := range wants {
		if !strings.Contains(out, want) {
			t.Errorf("%s does not say %q:\n%s", line, want, out)
		}
	}
	return out
}

// refuses runs a command line that must fail with all these texts and change no setting.
func refuses(t *testing.T, line string, wants ...string) {
	t.Helper()
	path := manifest.DefaultManifestPath()
	before := readFile(t, path)
	out, err := captureRun(t, strings.Fields(line)...)
	if err == nil {
		t.Errorf("%s does not fail:\n%s", line, out)
		return
	}
	for _, want := range wants {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("%s does not say %q:\n%v", line, want, err)
		}
	}
	if readFile(t, path) != before {
		t.Errorf("%s failed, but it changed the settings", line)
	}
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

// installServiceFile makes the service of these settings look installed, by an older program. It starts
// nothing.
func installServiceFile(t *testing.T) (path string) {
	t.Helper()
	return installEntry(t, ownEntry("/opt/old/mcpscope"))
}

func installEntry(t *testing.T, e serviceEntry) (path string) {
	t.Helper()
	path = servicePath(os.Getenv("HOME"))
	data := renderPlist(e, "/usr/bin")
	if goos == "linux" {
		data = renderUnit(e, "/usr/bin")
	}
	writeFile(t, path, string(data))
	return path
}

// on plays another system until the test ends.
func on(t *testing.T, system string) {
	t.Helper()
	was := goos
	t.Cleanup(func() { goos = was })
	goos = system
}

// onBoth runs a test on a Mac and on Linux.
func onBoth(t *testing.T, test func(t *testing.T)) {
	for _, system := range []string{"darwin", "linux"} {
		t.Run(system, func(t *testing.T) {
			on(t, system)
			test(t)
		})
	}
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
	if cmd.Stderr == nil {
		cmd.Stderr = &r.stderr
	}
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
