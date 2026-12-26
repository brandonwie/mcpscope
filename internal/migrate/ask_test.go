package migrate

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/brandonwie/mcpscope/internal/manifest"
	"github.com/brandonwie/mcpscope/internal/renderer"
)

func TestPlannedFilesAreThoseOfAdopt(t *testing.T) {
	s := newSandbox(t)
	s.save(catalog("notion"))
	web := s.newRepo("web-app")
	// Adopt puts the first server into the list of MCPScope. The others stay as they are.
	s.write(filepath.Join(web, ".mcp.json"), `{"mcpServers": {
		"linear": {"type": "http", "url": "https://linear.example.com/mcp"},
		"playwright": {"command": "npx", "args": ["-y", "@playwright/mcp"]},
		"figma": {"type": "http", "url": "https://figma.example.com/mcp", "headers": {"X-Api-Key": "made-up-value"}}}}`)
	opts := s.options(web, takeover)
	opts.Vendors = []string{"claude", "codex"}
	before := s.tree(s.home)
	plan, err := PlannedFiles(opts)
	s.must(err)
	s.same("after a look at the plan", s.tree(s.home), before)
	planned := changedFiles(plan, "would_update")
	rep, err := Adopt(opts)
	s.must(err)
	if written := changedFiles(rep.Render, "updated"); len(written) != 2 || !slices.Equal(planned, written) {
		t.Errorf("planned %v, wrote %v", planned, written)
	}
	if plan, err = PlannedFiles(opts); err != nil || len(changedFiles(plan, "would_update")) != 0 {
		t.Errorf("a second time there is nothing to write: %+v, %v", plan, err)
	}
	opts.Vendors = []string{"claude"} // the file of Codex loses its entries
	plan, err = PlannedFiles(opts)
	s.must(err)
	if got, want := changedFiles(plan, "would_update"), []string{filepath.Join(web, ".codex/config.toml")}; !slices.Equal(got, want) {
		t.Errorf("without Codex it plans %v, want %v", got, want)
	}
	opts.ShadowOnly = true
	if plan, err = PlannedFiles(opts); err != nil || len(plan.Actions) != 0 {
		t.Errorf("read only: %+v, %v", plan, err)
	}
}

func changedFiles(rep *renderer.Report, status string) (paths []string) {
	for _, a := range rep.Actions {
		if a.Status == status {
			paths = append(paths, a.Path)
		}
	}
	slices.Sort(paths)
	return slices.Compact(paths)
}

func TestConfirmAFolder(t *testing.T) {
	s := newSandbox(t)
	web := s.newRepo("web-app")
	fix := s.worktree(web, "web-app-fix")
	m := catalog()
	for dir, asks := range map[string]bool{web: false, fix: true} {
		f, err := CheckFolder(m, "", dir, "", false)
		s.must(err)
		if err := f.Confirm(nil); asks != errors.Is(err, ErrNeedsConfirmation) {
			t.Errorf("%s: %v", dir, err)
		}
		s.must(f.Confirm([]string{"worktree"}))
	}
	m.Repos["web-app-fix"] = manifest.RepoConfig{Path: fix}
	f, err := CheckFolder(m, "", fix, "", false)
	s.must(err)
	s.must(f.Confirm(nil)) // it is connected already
}

// Some people keep the settings in their home folder in Git. It is no project all the same: its
// .codex/config.toml counts for all of them.
func TestTheHomeFolderIsNoRepositoryToConnect(t *testing.T) {
	s := newSandbox(t)
	initGitRepo(t, s.home)
	s.write(filepath.Join(s.home, ".codex", "config.toml"), "model = \"mine\"\n")
	notes := filepath.Join(s.home, "notes")
	s.must(os.MkdirAll(notes, 0o755))
	for dir, says := range map[string]string{s.home: "one by one", notes: "Run `git init` there first"} {
		if _, err := CheckFolder(catalog(), "", dir, "", false); !errors.Is(err, ErrWrongFolder) || !strings.Contains(err.Error(), says) {
			t.Errorf("%s: %v", dir, err)
		}
		if _, err := Adopt(AdoptOptions{ManifestPath: s.path, StateDir: s.state, RepoPath: dir}); !errors.Is(err, ErrWrongFolder) {
			t.Errorf("connect %s: %v", dir, err)
		}
		_, err := CheckFolder(catalog(), "", dir, "", true) // read only it writes nothing
		s.must(err)
	}
	web := s.newRepo("web-app")
	if _, err := CheckFolder(catalog(), "", web, "", false); err != nil {
		t.Errorf("a repository below it: %v", err)
	}
	if text := s.read(filepath.Join(s.home, ".codex", "config.toml")); text != "model = \"mine\"\n" {
		t.Errorf("the global settings changed:\n%s", text)
	}
}
