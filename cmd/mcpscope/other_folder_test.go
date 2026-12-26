package main

import (
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/brandonwie/mcpscope/internal/manifest"
)

// allFiles returns the texts and the rights of all files in some folders, also of Git's own ones.
func allFiles(t *testing.T, folders ...string) map[string]string {
	t.Helper()
	files := map[string]string{}
	for _, folder := range folders {
		if err := filepath.WalkDir(folder, func(path string, d fs.DirEntry, err error) error {
			if err != nil || d.IsDir() {
				return err
			}
			fi, err := d.Info()
			if err == nil {
				files[path] = fi.Mode().String() + " " + readFile(t, path)
			}
			return err
		}); err != nil {
			t.Fatal(err)
		}
	}
	return files
}

// A download can have a .git that leads into a repository of the person. To connect the download wrote config files
// with the access token into the linked worktrees of that repository, and lines into its .git/info/exclude.
func TestConnectAFolderWithTheGitFolderOfAnotherOne(t *testing.T) {
	for name, lead := range map[string]func() error{
		"a file": func() error { return os.WriteFile("download/.git", []byte("gitdir: ../api-server/.git\n"), 0o644) },
		"a link": func() error { return os.Symlink("../api-server/.git", "download/.git") },
	} {
		t.Run(name, func(t *testing.T) {
			home := testHome(t)
			path := saveFixture(t, home)
			t.Chdir(home)
			addWorktree(t, "api-server", filepath.Join(home, "api-server-fix"))
			writeFile(t, "download/.mcp.json", `{"mcpServers": {"figma": {"command": "figma-mcp"}}}`)
			if err := lead(); err != nil {
				t.Fatal(err)
			}
			before := allFiles(t, "api-server", "api-server-fix")
			unchanged := func(line string) {
				t.Helper()
				if after := allFiles(t, "api-server", "api-server-fix"); !maps.Equal(before, after) {
					t.Fatalf("%s changed the other repository:\n%q\nwant\n%q", line, after, before)
				}
			}

			const leads = "leads into the Git folder of ~/api-server"
			for _, line := range []string{"adopt download", "adopt download --confirm worktree", "add-repo download --servers notion"} {
				refuses(t, line, "the .git of ~/download "+leads+", so it is not a repository of its own", "git init")
				unchanged(line)
			}
			if out := succeeds(t, "audit download", "This folder is not a repository of its own. Its .git "+leads); strings.Contains(out, "adopt ~/api-server") {
				t.Errorf("the audit leads to the other folder:\n%s", out)
			}
			if out := succeeds(t, "audit download --json"); strings.Contains(out, home+"/api-server\"") || strings.Contains(out, "api-server-fix") {
				t.Errorf("the app would connect the other folder:\n%s", out)
			}
			succeeds(t, "scan --allow-home "+home, "~/download is not a repository of its own: its .git "+leads+".")
			unchanged("the audit")

			// Somebody can also put such a .git into a folder that is connected already.
			m := readManifest(t, path)
			m.Repos["download"] = manifest.RepoConfig{Path: "$HOME/download", Vendors: []string{"claude", "codex"}, Servers: map[string]manifest.ServerToggle{"notion": {Enabled: true}}}
			if err := manifest.Save(path, m); err != nil {
				t.Fatal(err)
			}
			refuses(t, "render --repo download", "~/download/.codex: the .git of this folder "+leads+", and MCPScope does not write into another repository")
			succeeds(t, "audit download", "download is connected, but its folder is not a repository of its own. Its .git "+leads)
			unchanged("the render")
			succeeds(t, "remove-repo download --clean")
			unchanged("the disconnect")
		})
	}
}

// The exclude file can be a link to a file of the person. The lines came into that file, and a download with such a
// link could choose which one.
func TestConnectWithAnExcludeFileOutside(t *testing.T) {
	home := testHome(t)
	saveFixture(t, home)
	t.Chdir(home)
	const exclude = "api-server/.git/info/exclude"
	writeFile(t, "notes/plan.txt", "word for word\n")
	if err := os.Remove(exclude); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(home, "notes", "plan.txt"), exclude); err != nil {
		t.Fatal(err)
	}
	before := allFiles(t, "notes")
	_, err := captureRun(t, "adopt", "api-server")
	if err == nil || !strings.Contains(err.Error(), "~/"+exclude+" leads out of the Git folder to ~/notes/plan.txt") || strings.Count(err.Error(), "Add these lines to it or to .gitignore yourself") != 1 {
		t.Fatalf("got %v", err)
	}
	if after := allFiles(t, "notes"); !maps.Equal(before, after) {
		t.Fatalf("got %q, want %q", after, before)
	}
	writeFile(t, "api-server/.gitignore", ".mcpscope-*.tmp\n/.mcp.json\n/.codex/config.toml\n/.agents/plugins/mcpscope-repo\n/.opencode/opencode.json\n")
	succeeds(t, "adopt api-server", "Connected api-server.")
	succeeds(t, "remove-repo api-server --clean")
	if after := allFiles(t, "notes"); !maps.Equal(before, after) {
		t.Fatalf("got %q, want %q", after, before)
	}
}
