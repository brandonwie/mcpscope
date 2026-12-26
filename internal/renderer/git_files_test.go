package renderer

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"
)

// The service looks at these files all the time, so finding them has to do without Git.
func TestWhatGitCanSeeChanges(t *testing.T) {
	r := newSharedRepo(t)
	r.write("packages/app/readme.txt", "")
	r.write(".codex/config.toml", "")
	part := filepath.Join(r.dir, "packages", "app")
	states := func() (states [2]string) {
		t.Helper()
		path := os.Getenv("PATH")
		t.Setenv("PATH", "")
		defer t.Setenv("PATH", path)
		for i, dir := range []string{r.dir, part} {
			for _, file := range GitFiles(dir) {
				if fi, err := os.Stat(file); err == nil {
					states[i] += fmt.Sprintln(file, fi.ModTime().UnixNano(), fi.Size())
				}
			}
		}
		return states
	}
	before := states()
	if before != states() || before[0] == "" {
		t.Fatalf("nothing changed: %q", before)
	}
	for _, change := range []struct {
		name string
		do   func()
		part bool // it counts for the part of the repository too
	}{
		{"a rule", func() { r.write(".gitignore", "!.mcp.json\n") }, true},
		{"another rule", func() { r.write(".gitignore", "!.mcp.json\n*.log\n") }, true},
		{"a rule for Codex", func() { r.write(".codex/.gitignore", "!config.toml\n") }, false},
		{"a rule for the plugins", func() { r.write(".agents/plugins/.gitignore", "!*\n") }, false},
		{"a line that is gone", func() { r.write(".git/info/exclude", "") }, true},
		{"a file in Git", func() { runGit(t, r.dir, "add", "-f", ".codex/config.toml") }, true},
	} {
		change.do()
		now := states()
		if now[0] == before[0] || (now[1] != before[1]) != change.part {
			t.Errorf("%s: %q, before %q", change.name, now, before)
		}
		before = now
	}
}
