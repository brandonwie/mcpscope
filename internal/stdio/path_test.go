package stdio

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

const barePath = "/usr/bin:/bin:/usr/sbin:/sbin"

// fakeShell is a login shell whose start-up files do startup. Then it runs the command after -c,
// as every shell does. It counts how often it starts.
func fakeShell(t *testing.T, startup string) (dir string) {
	t.Helper()
	dir = t.TempDir()
	script := "#!/bin/sh\necho x >> " + dir + "/starts\n[ \"$1 $2 $3\" = '-l -i -c' ] || exit 9\n" + startup + "\neval \"$4\"\n"
	if err := os.WriteFile(filepath.Join(dir, "shell"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("SHELL", filepath.Join(dir, "shell"))
	t.Setenv("HOME", dir)
	t.Setenv("PATH", barePath)
	return dir
}

func starts(t *testing.T, dir string) int {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join(dir, "starts"))
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		t.Fatal(err)
	}
	return strings.Count(string(raw), "x")
}

func gone(t *testing.T, dir string) {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join(dir, "pid"))
	if err != nil {
		t.Fatal(err)
	}
	pid, err := strconv.Atoi(strings.TrimSpace(string(raw)))
	if err != nil {
		t.Fatal(err)
	}
	for deadline := time.Now().Add(3 * time.Second); syscall.Kill(pid, 0) == nil; time.Sleep(10 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatalf("process %d is left", pid)
		}
	}
}

// Of two programs with one name, the terminal decides which one runs: its folders come first, in its
// order. The service adds only what is missing there.
func TestUserPathAsksTheShell(t *testing.T) {
	was := shellLimit
	t.Cleanup(func() { shellLimit = was })
	shellLimit = 20 * time.Second // a busy build machine needs its time
	const export = "export PATH=/opt/tools/bin:relative::/usr/bin:/opt/more/bin:/opt/tools/bin"
	const want = "/opt/tools/bin:/usr/bin:/opt/more/bin:/bin:/usr/sbin:/sbin"
	for name, startup := range map[string]string{
		"quiet": export,
		"noise": export + "\nprintf 'Welcome back! PATH=/fake\\n/fake/bin no end of line'; echo 'warning: old config' >&2",
		// It keeps the output open for longer than the limit.
		"fork":        export + "\nsleep 60 & echo $! > \"$HOME/pid\"",
		"reads input": export + "\nread -r answer && export PATH=/fake",
		"long noise":  export + "\ni=0; while [ $i -lt 3000 ]; do i=$((i+1)); echo 'a line of the start-up file that nobody needs'; done",
	} {
		t.Run(name, func(t *testing.T) {
			dir, begin := fakeShell(t, startup), time.Now()
			var path UserPath
			for range 3 {
				if got := path.Get(context.Background()); got != want {
					t.Fatalf("got  %s\nwant %s", got, want)
				}
			}
			if n, took := starts(t, dir), time.Since(begin); n != 1 || took > shellLimit {
				t.Errorf("the shell started %d times and took %s", n, took)
			}
			if name == "fork" {
				gone(t, dir)
			}
		})
	}
}

// A shell without an answer costs one wait, and then the usual folders have to do.
func TestUserPathWithoutAShell(t *testing.T) {
	was := shellLimit
	t.Cleanup(func() { shellLimit = was })
	shellLimit = 500 * time.Millisecond
	for name, startup := range map[string]string{
		"fails": "echo broken; exit 1",
		"hangs": "sleep 60 & echo $! > \"$HOME/pid\"; wait",
		"empty": "export PATH=",
	} {
		t.Run(name, func(t *testing.T) {
			dir := fakeShell(t, startup)
			want := barePath + ":/opt/homebrew/bin:/usr/local/bin:" + dir + "/.local/bin:" + dir + "/.bun/bin:" + dir + "/.cargo/bin:" + dir + "/go/bin"
			begin := time.Now()
			var path UserPath
			for range 3 {
				if got := path.Get(context.Background()); got != want {
					t.Fatalf("got  %s\nwant %s", got, want)
				}
			}
			if n, took := starts(t, dir), time.Since(begin); n != 1 || took > shellLimit+2*time.Second {
				t.Errorf("the shell started %d times and took %s", n, took)
			}
			if name == "hangs" {
				gone(t, dir)
			}
		})
	}
	t.Run("does not exist", func(t *testing.T) {
		dir := fakeShell(t, "")
		t.Setenv("SHELL", filepath.Join(dir, "no-such-shell"))
		if got := new(UserPath).Get(context.Background()); !strings.HasPrefix(got, barePath+":/opt/homebrew/bin:") {
			t.Fatalf("got %s", got)
		}
	})
}

// A service that somebody started in a terminal has the right PATH already.
func TestUserPathOfAShell(t *testing.T) {
	dir := fakeShell(t, "")
	own := "/opt/homebrew/bin:" + barePath
	t.Setenv("PATH", own)
	if got := new(UserPath).Get(context.Background()); got != own || starts(t, dir) != 0 {
		t.Fatalf("got %s after %d starts of the shell", got, starts(t, dir))
	}
}

func TestFind(t *testing.T) {
	first, second := t.TempDir(), t.TempDir()
	for file, mode := range map[string]os.FileMode{
		filepath.Join(first, "notes"): 0o644, filepath.Join(second, "notes"): 0o755, filepath.Join(first, "tool"): 0o755, filepath.Join(second, "tool"): 0o755,
	} {
		if err := os.WriteFile(file, nil, mode); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Mkdir(filepath.Join(first, "folder"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Chdir(first) // which must not count
	path := ".::" + second + ":" + first
	for command, want := range map[string]string{
		"tool": filepath.Join(second, "tool"), "notes": filepath.Join(second, "notes"), "./tool": "./tool", "/opt/tool": "/opt/tool", "folder": "", "no-such-tool": "",
	} {
		got, err := Find(command, path)
		if got != want || (err != nil) != (want == "") {
			t.Errorf("Find(%q) = %q, %v, want %q", command, got, err, want)
		}
	}
	if _, err := Find("no-such-tool", path); !errors.Is(err, exec.ErrNotFound) || err.Error() != `exec: "no-such-tool": executable file not found in $PATH` {
		t.Errorf("got %v", err)
	}
}
