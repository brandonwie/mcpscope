package stdio

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"syscall"
	"time"
)

var (
	// systemFolders are all that the PATH holds when no shell started the service.
	systemFolders = []string{"/usr/bin", "/bin", "/usr/sbin", "/sbin", "/usr/local/bin", "/usr/local/sbin", "/usr/games", "/usr/local/games", "/snap/bin"}
	// usualFolders stand in for the shell when it does not answer.
	usualFolders = []string{"/opt/homebrew/bin", "/usr/local/bin", "~/.local/bin", "~/.bun/bin", "~/.cargo/bin", "~/go/bin"}
)

// shellLimit is how long the start-up files of a shell may take.
var shellLimit = 5 * time.Second

// UserPath knows where the tools of the user are. macOS starts the service without a shell, so the
// PATH of the service does not have the folders that the user added. The zero value is ready.
type UserPath struct {
	once sync.Once
	path string
}

// Get returns the PATH for a command of the user. The first call can take shellLimit, because it
// asks the login shell. The others get the same answer, also when the shell gave none.
func (u *UserPath) Get(ctx context.Context) string {
	path := os.Getenv("PATH")
	if !bare(path) {
		return path
	}
	u.once.Do(func() {
		own := filepath.SplitList(path)
		folders, err := askShell(ctx, loginShell())
		if err != nil {
			u.path = join(own, usualFolders)
			return
		}
		// A command starts the same program as in a terminal, so the order of the shell counts.
		u.path = join(folders, own)
	})
	return u.path
}

// bare reports a PATH without any folder that a person or a shell added.
func bare(path string) bool {
	return !slices.ContainsFunc(filepath.SplitList(path), func(dir string) bool {
		return dir != "" && !slices.Contains(systemFolders, filepath.Clean(dir))
	})
}

// join makes a PATH of the first folders and then the others. It leaves out a relative one: a
// command must never come from the folder in which it happens to start.
func join(first, others []string) string {
	home, _ := os.UserHomeDir()
	var list []string
	for _, dir := range slices.Concat(first, others) {
		if rest, ok := strings.CutPrefix(dir, "~/"); ok {
			dir = filepath.Join(home, rest)
		}
		if filepath.IsAbs(dir) && !slices.Contains(list, dir) {
			list = append(list, dir)
		}
	}
	return strings.Join(list, string(filepath.ListSeparator))
}

func loginShell() string {
	if shell := os.Getenv("SHELL"); shell != "" {
		return shell
	}
	if runtime.GOOS == "darwin" {
		return "/bin/zsh"
	}
	return "/bin/sh"
}

// askShell returns the PATH of a new terminal window.
func askShell(parent context.Context, shell string) ([]string, error) {
	// Start-up files print text, so the answer stands between two marks.
	const mark = "__mcpscope_path__"
	ctx, cancel := context.WithTimeout(parent, shellLimit)
	defer cancel()
	// Most people extend the PATH in a file that only an interactive shell reads.
	cmd := exec.CommandContext(ctx, shell, "-l", "-i", "-c", "echo "+mark+"; command printenv PATH; echo "+mark)
	// In a session of its own, the shell cannot touch the terminal of `mcpscope serve`, and one
	// signal reaches everything that its start-up files started.
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	end := func() error { return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL) }
	cmd.Cancel = end
	cmd.WaitDelay = 100 * time.Millisecond // a process that stays behind can keep the output open
	var out tail
	cmd.Stdout = &out
	err := cmd.Run()
	if cmd.Process != nil {
		_ = end()
	}
	_, rest, _ := strings.Cut(string(out), mark)
	answer, _, ok := strings.Cut(rest, mark)
	if answer = strings.TrimSpace(answer); !ok || answer == "" {
		return nil, errors.Join(errors.New("the shell did not tell its PATH"), err)
	}
	return filepath.SplitList(answer[strings.LastIndex(answer, "\n")+1:]), nil
}

// tail keeps the end of an output.
type tail []byte

func (t *tail) Write(p []byte) (int, error) {
	const most = 64 << 10
	*t = append(*t, p...)
	if extra := len(*t) - most; extra > 0 {
		*t = append((*t)[:0], (*t)[extra:]...)
	}
	return len(p), nil
}

// Find returns the file of a command, as a shell with this PATH would find it. A command with a
// slash stays as it is.
func Find(command, path string) (string, error) {
	if strings.Contains(command, "/") {
		return command, nil
	}
	for _, dir := range filepath.SplitList(path) {
		if !filepath.IsAbs(dir) {
			continue
		}
		file := filepath.Join(dir, command)
		if fi, err := os.Stat(file); err == nil && !fi.IsDir() && fi.Mode()&0o111 != 0 {
			return file, nil
		}
	}
	return "", &exec.Error{Name: command, Err: exec.ErrNotFound}
}
