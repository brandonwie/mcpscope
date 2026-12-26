package audit_test

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/brandonwie/mcpscope/internal/audit"
)

// The worktrees of a bare repository lie beside it in one folder, and Codex can ask once for that folder. The
// answers are those of the real Codex 0.180 for each of these layouts.
func TestCodexTrustForTheWorktreesOfABareRepository(t *testing.T) {
	for name, tc := range map[string]struct{ bare, dotGit, around string }{
		"web-app/.git leads to web-app/.bare": {"web-app/.bare", "gitdir: ./.bare\n", audit.Trusted},
		"web-app/.git itself":                 {"web-app/.git", "", audit.Trusted},
		"another name, and no .git":           {"web-app/repo.git", "", audit.NotTrusted},
		"web-app/.git leads somewhere else":   {"store/repo.git", "gitdir: ../store/repo.git\n", audit.NotTrusted},
	} {
		home := isolatedHome(t)
		web, bare := filepath.Join(home, "web-app"), filepath.Join(home, filepath.FromSlash(tc.bare))
		git(t, "clone", "-q", "--bare", newRepo(t, filepath.Join(home, "source")), bare)
		if tc.dotGit != "" {
			write(t, filepath.Join(web, ".git"), tc.dotGit)
		}
		worktree := filepath.Join(web, "main")
		git(t, "-C", bare, "worktree", "add", "-q", worktree, "main")
		for _, row := range []struct{ folder, want string }{{web, tc.around}, {worktree, audit.Trusted}, {home, audit.NotTrusted}} {
			trust, err := audit.ReadCodexTrust(level(row.folder, "trusted"))
			if err != nil {
				t.Fatal(err)
			}
			if got := trust.In(worktree); got != row.want {
				t.Errorf("%s, with a yes to %s: %s, want %s", name, filepath.Base(row.folder), got, row.want)
			}
		}
	}
}

// A yes to a worktree of such a repository belongs to the folder around it, as Codex itself saves it.
func TestTheFolderOfABareRepository(t *testing.T) {
	home := isolatedHome(t)
	web := filepath.Join(home, "web-app")
	git(t, "clone", "-q", "--bare", newRepo(t, filepath.Join(home, "source")), filepath.Join(web, ".bare"))
	write(t, filepath.Join(web, ".git"), "gitdir: ./.bare\n")
	worktree := filepath.Join(web, "main")
	git(t, "-C", web, "worktree", "add", "-q", worktree, "main")
	if err := os.Mkdir(filepath.Join(worktree, "src"), 0o755); err != nil {
		t.Fatal(err)
	}
	trust, err := audit.ReadCodexTrust("")
	if err != nil {
		t.Fatal(err)
	}
	for _, dir := range []string{worktree, filepath.Join(worktree, "src")} {
		if got := trust.FolderOf(dir); got != web {
			t.Errorf("the level for %s is that of %s", dir, got)
		}
	}
}
