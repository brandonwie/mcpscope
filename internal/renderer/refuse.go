package renderer

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"syscall"

	"github.com/brandonwie/mcpscope/internal/gitrepo"
	"github.com/brandonwie/mcpscope/internal/manifest"
	"github.com/brandonwie/mcpscope/internal/words"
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
		lines = append(lines, strings.TrimSpace(Tilde(a.Path)+": "+a.Detail+". "+a.Advice()))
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

// A connect reads the main folder for servers to import. Even a takeover cannot import a different
// server named mcpscope. The review explains how to free the name without losing that server.
func (r *reconciler) refuseEntries(v, wt, path, status string, names []string, gateway any) error {
	reason, command := foreignReason(names), r.takeoverCommand()
	if status == "refused_drift" {
		reason = changedReason(names)
	}
	if wt == r.root && slices.Contains(names, manifest.GatewayServerName) && !leadsHere(gateway) {
		reason += ". Rename the server mcpscope, because MCPScope needs that name for itself"
		command = "mcpscope audit " + ShellPath(r.root)
	}
	return r.refuse(v, path, status, reason, command)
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

// loses begins every note about something that no other command writes again.
const loses = "it loses "

// Loses reports whether there is such a note. Then only a backup has it.
func (a Action) Loses() bool { return strings.Contains(a.Detail, loses) }

// lostNote names the entries of MCPScope that a file loses because it has no such servers. Nobody would
// look for them in the backup otherwise.
func (r *reconciler) lostNote(names []string) string {
	names = slices.DeleteFunc(slices.Clone(names), func(name string) bool {
		_, known := r.m.Servers[name]
		return known || name == manifest.GatewayServerName
	})
	if len(names) == 0 || r.clean {
		return ""
	}
	return loses + entryList(names) + ", because MCPScope has no server with such a name"
}

// offNote names the entries of the owner that a takeover takes out although their servers are off here. No agent has
// them then, and the list of servers that MCPScope answers for does not show them.
func (r *reconciler) offNote(names []string) string {
	names = slices.DeleteFunc(slices.Clone(names), func(name string) bool { return r.repo.Servers[name].Enabled || name == manifest.GatewayServerName })
	switch len(names) {
	case 0:
		return ""
	case 1:
		return "it loses your own entry " + names[0] + ", because " + names[0] + " is off here. The backup keeps it"
	}
	return "it loses your own entries " + inWords(names) + ", because these servers are off here. The backup keeps them"
}

// linkNote says where a link leads that MCPScope replaces, and what the folder loses with it. known are
// the files that MCPScope writes there itself.
func linkNote(path string, known ...string) (target, note string) {
	target, err := os.Readlink(path)
	if err != nil {
		return "", ""
	}
	note = "it replaces a link to " + Tilde(target)
	if others := otherFiles(path, known...); others != "" {
		note += ", so the agent no longer finds " + others + " from there"
	}
	return target, note
}

// otherFiles names what a folder has besides some files.
func otherFiles(dir string, known ...string) string {
	entries, _ := os.ReadDir(dir)
	var names []string
	for _, e := range entries {
		if e.Name() != ".DS_Store" && !slices.Contains(known, e.Name()) {
			names = append(names, e.Name())
		}
	}
	if len(names) == 0 {
		return ""
	}
	if more := len(names) - 3; more > 1 {
		names = append(names[:3], fmt.Sprintf("%d more", more))
	}
	return inWords(names)
}

// sentence joins the notes about a file.
func sentence(notes ...string) string {
	return strings.Join(slices.DeleteFunc(notes, func(note string) bool { return note == "" }), "; ")
}

// unusualNote says what a person may not expect from the first change of a file that was there.
func unusualNote(path string) string {
	var notes []string
	if modeOf(path, 0o200)&0o200 == 0 {
		notes = append(notes, "it was write-protected, and a disconnect makes it so again")
	}
	if fi, err := os.Stat(path); err == nil {
		if st, ok := fi.Sys().(*syscall.Stat_t); ok && st.Nlink > 1 {
			notes = append(notes, "it has another name on the disk too (a hard link), and the text there stays as it is")
		}
	}
	return sentence(notes...)
}

func entryList(names []string) string {
	if len(names) == 1 {
		return "the entry " + names[0]
	}
	return "the entries " + inWords(names)
}

func inWords(names []string) string {
	if last := len(names) - 1; last > 0 {
		return strings.Join(names[:last], ", ") + " and " + names[last]
	}
	return strings.Join(names, "")
}

func itOrThem(names []string) string {
	if len(names) == 1 {
		return "it"
	}
	return "them"
}

// unreadable refuses a file that MCPScope cannot read. The other files still get their turn.
func (r *reconciler) unreadable(v, path string, err error) error {
	reason, repair := "MCPScope may not read this file", OpenCommand(path)
	if !errors.Is(err, os.ErrPermission) {
		reason, repair = "MCPScope cannot read this file ("+words.FileError(err)+")", r.withoutCommand(v)
	}
	if r.clean {
		reason += ", so the entries of MCPScope can still be in it"
	}
	return r.refuse(v, path, "refused_foreign", reason, repair)
}

// OpenCommand returns the command that lets MCPScope read and write a file or a folder again.
func OpenCommand(path string) string {
	fi, err := os.Lstat(path)
	if err != nil { // the folder around it is closed
		path = filepath.Dir(path)
	}
	if err != nil || fi.IsDir() {
		return "chmod u+rwx " + ShellPath(path)
	}
	return "chmod u+rw " + ShellPath(path)
}

// repairWorktree returns the command after which Git works in a linked worktree again, when the way from there to the shared
// folder is lost. Else it returns "".
func repairWorktree(wt string) string {
	own := gitrepo.ReadPath(filepath.Join(wt, ".git"), "gitdir:")
	way := filepath.Join(own, "commondir")
	_, err := os.ReadFile(way)
	if _, bad := os.Stat(gitrepo.ReadPath(way, "")); own == "" || errors.Is(err, os.ErrNotExist) || bad == nil {
		return ""
	} else if err != nil {
		return OpenCommand(way)
	}
	return "echo ../.. > " + ShellPath(way)
}

// Advice says how to repair a file, at the end of a line about it. It is empty when there is no way.
func (a Action) Advice() string {
	if a.Repair == "" {
		return a.Effect
	}
	return strings.TrimSpace(a.Effect + " Repair it with: " + a.Repair)
}

// adoptCommand connects the repository again, which keeps its agents and switches. While it gets connected, it also
// repeats what the person chose for that. Else one refusal leads to the next one and back again. The new flag is
// the last one: the app looks there.
func (r *reconciler) adoptCommand(flags string) string {
	if r.Fallback && !strings.Contains(flags, "--claude-local-fallback") {
		flags = "--claude-local-fallback " + flags
	}
	if r.Takeover && !strings.Contains(flags, "--takeover-foreign") {
		flags = "--takeover-foreign " + flags
	}
	return "mcpscope adopt " + ShellPath(r.root) + " " + r.chosen(flags) + flags
}

// chosen are the flags to repeat before the ones that a command has already.
func (o Options) chosen(flags string) (more string) {
	for _, flag := range o.Chosen {
		name, _, _ := strings.Cut(strings.Replace(flag, "--no-", "--", 1), " ") // nobody wants both
		if !strings.Contains(flags, name) {
			more += flag + " "
		}
	}
	return more
}

func (r *reconciler) takeoverCommand() string { return r.adoptCommand("--takeover-foreign") }

// withoutCommand connects the repository again without one agent. While cleaning, nobody wants that.
func (r *reconciler) withoutCommand(v string) string {
	if r.clean {
		return ""
	}
	rest := slices.DeleteFunc(slices.Clone(r.repo.Vendors), func(a string) bool { return a == v })
	if len(rest) == 0 {
		return "mcpscope adopt " + ShellPath(r.root) + " " + r.chosen("--vendors") + "--shadow"
	}
	return r.adoptCommand("--vendors " + strings.Join(rest, ","))
}

// FileError says that MCPScope could not change a file. The error of the system can name a
// temporary file instead.
func FileError(path string, err error) error {
	about := "cannot change " + Tilde(path) + ": "
	if strings.HasPrefix(err.Error(), about) { // a caller further in has said it
		return err
	}
	var file *os.PathError
	var link *os.LinkError
	switch {
	case errors.As(err, &file):
		err = file.Err
	case errors.As(err, &link):
		err = link.Err
	}
	if open := OpenFolder(path); open != "" && errors.Is(err, os.ErrPermission) {
		return fmt.Errorf("%s%w. Allow it with: %s", about, err, open)
	}
	return fmt.Errorf("%s%w", about, err)
}

// OpenFolder returns the command that lets MCPScope write into the folder of a file, or "" when the mode of the folder
// allows that already.
func OpenFolder(path string) string {
	dir := filepath.Dir(realFile(path))
	fi, err := os.Stat(dir)
	if errors.Is(err, os.ErrNotExist) { // MCPScope makes it, in the one above
		return OpenFolder(dir)
	}
	if err != nil || fi.Mode()&0o200 != 0 {
		return ""
	}
	return OpenCommand(dir)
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
