package renderer

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/brandonwie/mcpscope/internal/manifest"
)

// The exclude file belongs to the user: other people of a shared folder can have the right to write it.
func TestExcludeFileKeepsItsPermissions(t *testing.T) {
	repo := t.TempDir()
	initGitRepo(t, repo)
	path := filepath.Join(repo, ".git", "info", "exclude")
	if err := os.WriteFile(path, []byte("*.log\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(path, 0o664); err != nil { // the umask of this computer must not matter
		t.Fatal(err)
	}
	check := func(when, text string) {
		t.Helper()
		if fi, err := os.Stat(path); err != nil || fi.Mode().Perm() != 0o664 {
			t.Errorf("%s: %v %v", when, fi.Mode(), err)
		}
		if raw, err := os.ReadFile(path); err != nil || string(raw) != text {
			t.Errorf("%s: %q %v", when, raw, err)
		}
	}
	if added, err := AddExcludeLines(path, "/.mcp.json"); err != nil || len(added) != 1 {
		t.Fatal(added, err)
	}
	check("after a line came", "*.log\n.mcpscope-*.tmp\n/.mcp.json\n")
	if _, err := DropExcludeLines(&manifest.Manifest{}, path, repo, []string{"/.mcp.json", TempLine}, t.TempDir()); err != nil {
		t.Fatal(err)
	}
	check("after the line went", "*.log\n")
}
