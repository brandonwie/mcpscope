package renderer

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
)

// ErrRefused reports config files that MCPScope may not write.
var ErrRefused = errors.New("MCPScope may not change")

func (a Action) refused() bool { return strings.HasPrefix(a.Status, "refused") }

// RefusedError names each file that MCPScope may not write, the reason, and the command that
// repairs it. It is nil when nothing was refused.
func (r *Report) RefusedError() error {
	var lines []string
	paths := map[string]bool{}
	for _, a := range r.Actions {
		if !a.refused() {
			continue
		}
		paths[a.Path] = true
		line := Tilde(a.Path) + ": " + a.Detail + "."
		if a.Repair != "" {
			line += " Repair it with: " + a.Repair
		}
		lines = append(lines, line)
	}
	if len(lines) == 0 {
		return nil
	}
	files := "this file"
	if len(paths) > 1 {
		files = fmt.Sprintf("these %d files", len(paths))
	}
	return fmt.Errorf("%w %s:\n  %s", ErrRefused, files, strings.Join(lines, "\n  "))
}

func (r *reconciler) refuse(v, path, status, reason, repair string) error {
	r.report.Refused = true
	r.report.Drifted = r.report.Drifted || status == "refused_drift"
	r.report.Actions = append(r.report.Actions, Action{Repo: r.slug, Vendor: v, Path: path, Status: status, Detail: reason, Repair: repair})
	return nil
}

func changedReason(names []string) string {
	return "somebody changed " + entryList(names) + " after MCPScope wrote " + itOrThem(names)
}

func foreignReason(names []string) string {
	return "it already has " + entryList(names) + ", and MCPScope did not write " + itOrThem(names)
}

func keptNote(names []string) string {
	if len(names) == 0 {
		return ""
	}
	return "kept " + entryList(names) + ", because somebody changed " + itOrThem(names) + " and MCPScope is no longer behind " + itOrThem(names)
}

func entryList(names []string) string {
	if len(names) == 1 {
		return "the entry " + names[0]
	}
	return "the entries " + strings.Join(names[:len(names)-1], ", ") + " and " + names[len(names)-1]
}

func itOrThem(names []string) string {
	if len(names) == 1 {
		return "it"
	}
	return "them"
}

// adoptCommand connects the repository again, which keeps its agents and switches.
func (r *reconciler) adoptCommand(flags string) string {
	return "mcpscope adopt " + ShellPath(r.root) + " " + flags
}

func (r *reconciler) takeoverCommand() string { return r.adoptCommand("--takeover-foreign") }

// withoutCommand connects the repository again without one agent.
func (r *reconciler) withoutCommand(v string) string {
	rest := slices.DeleteFunc(slices.Clone(r.repo.Vendors), func(a string) bool { return a == v })
	if len(rest) == 0 {
		return r.adoptCommand("--shadow")
	}
	return r.adoptCommand("--vendors " + strings.Join(rest, ","))
}

// FileError says that MCPScope could not change a file. The error of the system can name a
// temporary file instead.
func FileError(path string, err error) error {
	var file *os.PathError
	var link *os.LinkError
	switch {
	case errors.As(err, &file):
		err = file.Err
	case errors.As(err, &link):
		err = link.Err
	}
	return fmt.Errorf("cannot change %s: %w", Tilde(path), err)
}

// Tilde shortens a path in the home folder for people.
func Tilde(path string) string {
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		return path
	}
	if rel, ok := strings.CutPrefix(path, home+string(filepath.Separator)); ok {
		return "~/" + rel
	}
	return path
}

var plainPath = regexp.MustCompile(`^[A-Za-z0-9_@%+=:,./-]+$`)

// ShellPath writes a path so that a command with it can be copied into a shell.
func ShellPath(path string) string {
	if short := Tilde(path); short != path && plainPath.MatchString(short[1:]) || plainPath.MatchString(path) {
		return short
	}
	return "'" + strings.ReplaceAll(path, "'", `'\''`) + "'"
}
