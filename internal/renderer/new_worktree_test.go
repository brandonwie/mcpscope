package renderer

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// forAllAgents connects a repository for every agent, in the order of the settings.
func forAllAgents(t *testing.T) (root string, render func(Options) *Report) {
	t.Helper()
	state := t.TempDir()
	root, m := repoWithServer(t)
	repo := m.Repos["web-app"]
	repo.Vendors = []string{"agy", "claude", "codex", "opencode"}
	m.Repos["web-app"] = repo
	return root, func(opts Options) *Report {
		t.Helper()
		opts.StateDir, opts.EnsureExclude = state, true
		rep, err := Render(m, opts)
		if err != nil || rep.Refused {
			t.Fatalf("%+v, %v", rep, err)
		}
		return rep
	}
}

// here returns the agents that have their file in a folder.
func here(folder string) (agents []string) {
	for _, v := range Agents {
		if _, err := os.Stat(filepath.Join(folder, agentFiles[v][0])); err == nil {
			agents = append(agents, v)
		}
	}
	return agents
}

// T3 Code puts a complete folder in the place of the empty one that Git made. A file in it makes that
// fail. The other worktrees get their files all the same, also at the moment in which
// `git worktree list` fails for the whole repository.
func TestLeavesAWorktreeThatSomebodyMakes(t *testing.T) {
	root, render := forAllAgents(t)
	done, making := filepath.Join(filepath.Dir(root), "done"), filepath.Join(filepath.Dir(root), "making")
	runGit(t, root, "worktree", "add", "--detach", done)
	runGit(t, root, "worktree", "add", "--detach", "--no-checkout", "--lock", "--reason", "t3-create-1", making)
	begun := filepath.Join(root, ".git", "worktrees", "begun")
	if err := errors.Join(os.Mkdir(begun, 0o755), os.WriteFile(filepath.Join(begun, "gitdir"), []byte(root+"-begun/.git\n"), 0o644),
		os.WriteFile(filepath.Join(begun, "commondir"), nil, 0o644)); err != nil {
		t.Fatal(err)
	}
	about := func(rep *Report) bool {
		return slices.ContainsFunc(rep.Actions, func(a Action) bool { return strings.HasPrefix(a.Path, making) })
	}
	if rep := render(Options{CheckOnly: true}); about(rep) {
		t.Errorf("the check asks for files that cannot be there yet: %+v", rep.Actions)
	}
	if rep := render(Options{}); about(rep) || len(here(done)) != 4 {
		t.Errorf("the complete worktree has the files of %v: %+v", here(done), rep.Actions)
	}
	if entries, err := os.ReadDir(making); err != nil || len(entries) != 1 {
		t.Fatalf("Git left only its own file in the new folder, and now there is more: %v, %v", entries, err)
	}
	if err := os.RemoveAll(begun); err != nil { // Git itself cannot unlock anything as long as this is there.
		t.Fatal(err)
	}
	runGit(t, making, "reset", "--hard")
	render(Options{})
	if got := here(making); len(got) != 0 {
		t.Fatalf("T3 Code has not unlocked it, but it has the files of %v", got)
	}
	runGit(t, root, "worktree", "unlock", making)
	if render(Options{}); len(here(making)) != 4 {
		t.Fatalf("the worktree is complete, but it has only the files of %v", here(making))
	}
}

// The first agent in a new worktree reads its file as soon as Git is done. So the files come in the order in
// which the agents ask for them, and Git answers for all agents at once. The report has the usual order.
func TestTheSoonestAgentGetsItsFileFirst(t *testing.T) {
	root, render := forAllAgents(t)
	folder := filepath.Join(filepath.Dir(root), "new")
	render(Options{})
	runGit(t, root, "worktree", "add", "--detach", folder)

	bin, calls := t.TempDir(), filepath.Join(t.TempDir(), "calls")
	git, err := exec.LookPath("git")
	if err != nil {
		t.Fatal(err)
	}
	script := fmt.Sprintf("#!/bin/sh\nprintf '%%s\\n' \"$*\" >>'%s'\nexec '%s' \"$@\"\n", calls, git)
	if err := os.WriteFile(filepath.Join(bin, "git"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))

	var order []string
	note := func() error {
		for _, v := range here(folder) {
			if !slices.Contains(order, v) {
				order = append(order, v)
			}
		}
		return nil
	}
	rep := render(Options{Stopped: note})
	_ = note()
	if want := []string{"codex", "claude", "opencode", "agy"}; !slices.Equal(order, want) {
		t.Errorf("the files came in the order %v, want %v", order, want)
	}
	var told []string
	for _, a := range rep.Actions {
		if strings.HasPrefix(a.Path, folder) {
			told = append(told, a.Vendor)
		}
	}
	if want := []string{"agy", "agy", "claude", "codex", "opencode"}; !slices.Equal(told, want) {
		t.Errorf("the report has the order %v, want %v", told, want)
	}
	raw, _ := os.ReadFile(calls)
	asked := slices.DeleteFunc(strings.Split(string(raw), "\n"), func(call string) bool { return !strings.Contains(call, " "+folder+" ") })
	if len(asked) != 2 {
		t.Errorf("%d questions to Git about one folder, want 2:\n%s", len(asked), strings.Join(asked, "\n"))
	}
}

// Several chats can begin at the same moment. No agent waits for the files of another worktree then.
func TestNewWorktreesBeginTogether(t *testing.T) {
	root, render := forAllAgents(t)
	var folders, order []string
	for _, name := range []string{"a", "b", "old"} {
		folders = append(folders, filepath.Join(filepath.Dir(root), name))
		runGit(t, root, "worktree", "add", "--detach", filepath.Join(filepath.Dir(root), name))
	}
	note := func() error {
		for _, folder := range folders {
			for _, v := range here(folder) {
				if entry := filepath.Base(folder) + " " + v; !slices.Contains(order, entry) {
					order = append(order, entry)
				}
			}
		}
		return nil
	}
	render(Options{Stopped: note, New: folders[:2]})
	_ = note()
	if want := []string{"a codex", "b codex", "a claude", "a opencode", "a agy", "b claude", "b opencode", "b agy"}; !slices.Equal(order, want) {
		t.Errorf("the files came in the order\n%q, want\n%q", order, want)
	}
}

// The service asks before a file comes back that somebody took away. Nobody took a file away where MCPScope
// writes for the first time.
func TestAsksBeforeAFileComesBack(t *testing.T) {
	root, render := forAllAgents(t)
	asked, leave := 0, errors.New("leave it")
	var got error
	opts := Options{
		Missing:    func() error { asked++; return leave },
		EachFolder: func(_ string, write func() ([]Action, error)) error { _, got = write(); return nil },
	}
	if render(opts); asked != 0 || got != nil || len(here(root)) != 4 {
		t.Fatalf("the first files: asked %d times, %v, files of %v", asked, got, here(root))
	}
	for _, v := range Agents {
		if err := os.Remove(filepath.Join(root, agentFiles[v][0])); err != nil {
			t.Fatal(err)
		}
	}
	if render(opts); asked != 1 || got != leave || len(here(root)) != 0 {
		t.Fatalf("after the answer no: asked %d times, %v, files of %v", asked, got, here(root))
	}
	opts.Missing = func() error { return nil }
	if render(opts); got != nil || len(here(root)) != 4 {
		t.Fatalf("after the answer yes: %v, files of %v", got, here(root))
	}
}

// MCPScope does not wait for the disk when it makes a file. After a power failure such a file can be empty.
func TestFillsAnEmptyFile(t *testing.T) {
	root, render := forAllAgents(t)
	render(Options{})
	for _, v := range Agents {
		for _, rel := range agentFiles[v] {
			if err := os.Truncate(filepath.Join(root, rel), 0); err != nil {
				t.Fatal(err)
			}
		}
	}
	if rep := render(Options{CheckOnly: true}); !rep.Drifted {
		t.Fatalf("the check does not see the empty files: %+v", rep.Actions)
	}
	render(Options{})
	if rep := render(Options{CheckOnly: true}); rep.Drifted {
		t.Errorf("there is still something to write: %+v", rep.Actions)
	}
}

// Somebody removes a worktree while its files are written. The answers of Git are from before that.
func TestARemovedWorktreeStaysAway(t *testing.T) {
	root, render := forAllAgents(t)
	folder := filepath.Join(filepath.Dir(root), "gone")
	runGit(t, root, "worktree", "add", "--detach", folder)
	render(Options{Stopped: func() error {
		if len(here(folder)) == 1 {
			return os.RemoveAll(folder)
		}
		return nil
	}})
	if _, err := os.Stat(folder); !os.IsNotExist(err) {
		t.Errorf("the worktree is back with the files of %v", here(folder))
	}
}
