package renderer

import (
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/brandonwie/mcpscope/internal/manifest"
)

func (r *sharedRepo) must(err error) {
	r.t.Helper()
	if err != nil {
		r.t.Fatal(err)
	}
}

// moveTo gives the repository another folder below the home folder.
func (r *sharedRepo) moveTo(rel string) {
	r.t.Helper()
	dir := filepath.Join(r.home, rel)
	r.must(os.MkdirAll(filepath.Dir(dir), 0o755))
	r.must(os.Rename(r.dir, dir))
	repo := r.m.Repos["web-app"]
	repo.Path, r.dir = "$HOME/"+rel, dir
	r.m.Repos["web-app"] = repo
}

// files returns everything in the home folder that is not MCPScope's own.
func (r *sharedRepo) files() map[string]string {
	r.t.Helper()
	files := filesOf(r.t, r.home)
	maps.DeleteFunc(files, func(path, _ string) bool { return strings.HasPrefix(path, manifest.DefaultStateDir()+"/") })
	return files
}

// same fails when files differ, and names them.
func (r *sharedRepo) same(when string, got, want map[string]string) {
	r.t.Helper()
	paths := maps.Clone(got)
	maps.Copy(paths, want)
	for _, path := range sortedKeys(paths) {
		if got[path] != want[path] {
			r.t.Errorf("%s: %s\n got  %q\n want %q", when, path, got[path], want[path])
		}
	}
}

// receipts changes what MCPScope remembers about the files of the repository.
func (r *sharedRepo) receipts(change func(files map[string]any)) {
	r.t.Helper()
	path := filepath.Join(manifest.ReceiptsDir(manifest.DefaultStateDir()), "web-app.json")
	files := readJSON(r.t, path)
	change(files)
	r.must(os.WriteFile(path, encode(files), 0o600))
}

// A # stands between the two parts in the name of a receipt for Claude Code's own settings, and it can be in
// every path too. MCPScope took a file in ~/C# for such a name and looked into the folder ~/C. It forgot the
// files of a worktree that was away, and showed them to Git with the access token in them.
func TestAPathWithANumberSign(t *testing.T) {
	for _, version := range []string{"0.3", "0.4"} {
		t.Run("receipts of version "+version, func(t *testing.T) {
			r := newSharedRepo(t)
			r.moveTo("C#/web-app")
			t.Setenv("CLAUDE_CONFIG_DIR", filepath.Join(r.home, "settings#1"))
			for _, dir := range []string{"C", "settings"} {
				r.must(os.Mkdir(filepath.Join(r.home, dir), 0o755))
			}
			settings := "../../settings#1/.claude.json"
			r.write(settings, "{\n  \"theme\": \"dark\"\n}\n")
			worktree, away := filepath.Join(r.home, "wt#1"), filepath.Join(r.home, "disk#2")
			runGit(t, r.dir, "worktree", "add", "-q", "-b", "login", worktree)
			r.write(".mcp.json", `{"mcpServers": {}}`) // Git shares it, so its entries go into the settings
			runGit(t, r.dir, "add", ".mcp.json")
			repo := r.m.Repos["web-app"]
			repo.ClaudeLocalFallback = true
			r.m.Repos["web-app"] = repo
			before := r.files()

			r.render(Options{})
			if text := r.read(settings); !strings.Contains(text, "/mcp/r/web-app/s/notion") {
				t.Fatalf("no entry in the settings: %s", text)
			}
			if version == "0.3" {
				r.receipts(func(files map[string]any) {
					for _, rec := range files {
						delete(rec.(map[string]any), "folder")
					}
				})
			}
			places, err := Places(r.m, "web-app", Agents, Options{})
			r.must(err)
			for _, p := range places {
				if fi, err := os.Stat(p.Path); err == nil && fi.IsDir() {
					t.Errorf("a backup would save the folder %s", p.Path)
				}
			}

			r.must(os.Rename(worktree, away))
			if rep := r.clean(); !slices.ContainsFunc(rep.Actions, func(a Action) bool { return a.Path == worktree && a.Status == "skipped_missing" }) {
				t.Errorf("nobody says that the worktree is away: %+v", rep.Actions)
			}
			r.must(os.Rename(away, worktree))
			if files := r.shown(worktree); len(files) > 0 {
				t.Errorf("the worktree is back, and Git sees the access token in %v", files)
			}
			r.clean()
			r.same("after the clean", r.files(), before)
		})
	}
}
