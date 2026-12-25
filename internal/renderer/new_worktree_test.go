package renderer

import (
	"errors"
	"os"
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
