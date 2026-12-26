package renderer

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// outside puts .git/info/exclude, or the folder info, into a place outside of the repository, and leaves a link.
func (r *sharedRepo) outside(info bool, text string) (file string) {
	r.t.Helper()
	git, away := filepath.Join(r.dir, ".git"), filepath.Join(r.home, "dotfiles")
	r.must(os.RemoveAll(filepath.Join(git, "info")))
	r.must(os.MkdirAll(away, 0o755))
	file = filepath.Join(away, "exclude")
	if text != "" {
		r.must(os.WriteFile(file, []byte(text), 0o644))
	}
	if info {
		r.must(os.Symlink(away, filepath.Join(git, "info")))
		return file
	}
	r.must(os.Mkdir(filepath.Join(git, "info"), 0o755))
	r.must(os.Symlink(file, filepath.Join(git, "info", "exclude")))
	return file
}

// The link can lead to any file of the person. MCPScope wrote its lines there, also without one, and took lines out.
func TestTheExcludeFileIsOutsideOfTheRepository(t *testing.T) {
	for name, tc := range map[string]struct {
		info bool
		text string
	}{
		"the file":                     {false, "notes.txt\n"},
		"the file, which is not there": {false, ""},
		"the folder":                   {true, "notes.txt\n"},
		"the folder without the file":  {true, ""},
	} {
		t.Run(name, func(t *testing.T) {
			r := newSharedRepo(t)
			file := r.outside(tc.info, tc.text)
			same := func(when, want string) {
				t.Helper()
				if got, _ := os.ReadFile(file); string(got) != want {
					t.Fatalf("%s, %s has:\n%s", when, file, got)
				}
			}
			rep, err := Render(r.m, r.opts)
			if err != nil || rep.RefusedError() == nil {
				t.Fatalf("%+v %v", rep, err)
			}
			same("after the render", tc.text)
			if _, err := os.Lstat(filepath.Join(r.dir, ".git", "info", "exclude")); !tc.info && err != nil {
				t.Error(err)
			}
			for _, rel := range r.configs {
				if _, err := os.Stat(filepath.Join(r.dir, rel)); err == nil {
					t.Errorf("Git sees the access token in %s", rel)
				}
			}
			text := rep.RefusedError().Error()
			const lines = "Add these lines to it or to .gitignore yourself, and try again: .mcpscope-*.tmp, /.mcp.json, /.codex/config.toml, /.agents/plugins/mcpscope-repo and /.opencode/opencode.json"
			if strings.Count(text, "because ~/web-app/.git/info/exclude leads out of the Git folder to ~/dotfiles/exclude, so MCPScope does not write its access token into it") != 4 || strings.Count(text, lines) != 1 {
				t.Errorf("got:\n%s", text)
			}

			// The person follows the advice.
			mine := WithLines(tc.text, TempLine, "/.mcp.json", "/.codex/config.toml", "/"+pluginDir, "/.opencode/opencode.json")
			r.must(os.WriteFile(file, []byte(mine), 0o644))
			r.render(Options{})
			same("after the next render", mine)
			if seen := r.shown(r.dir); len(seen) > 0 || !strings.Contains(r.read(".mcp.json"), "/mcp/r/") {
				t.Errorf("Git sees %q", seen)
			}
			rep = r.clean()
			same("after the clean", mine)
			if _, err := os.Stat(filepath.Join(r.dir, ".mcp.json")); err == nil {
				t.Error("the clean left .mcp.json")
			}
		})
	}
}

// Up to version 0.4 the lines came into that file. They stay, and the person hears of them once.
func TestLinesThatMCPScopeWroteOutside(t *testing.T) {
	r := newSharedRepo(t)
	r.render(Options{})
	before := r.read(".git/info/exclude")
	file := r.outside(false, before)
	r.render(Options{})
	rep := r.clean()
	if text, _ := os.ReadFile(file); string(text) != before {
		t.Errorf("the clean changed %s:\n%s", file, text)
	}
	var said []string
	for _, a := range rep.Actions {
		if a.Status == "kept" {
			said = append(said, Tilde(a.Path)+": "+a.Detail)
		}
	}
	const want = "~/web-app/.git/info/exclude: it leads out of the Git folder to ~/dotfiles/exclude, and MCPScope does not change that file. You can take out these lines of MCPScope yourself: .mcpscope-*.tmp, "
	if len(said) != 1 || !strings.HasPrefix(said[0], want) {
		t.Errorf("got %q", said)
	}
}

// A link that stays in the Git folder is the choice of the person, and that file belongs to the repository.
func TestTheExcludeFileBehindALinkInTheGitFolder(t *testing.T) {
	r := newSharedRepo(t)
	git := filepath.Join(r.dir, ".git")
	r.must(os.RemoveAll(filepath.Join(git, "info")))
	r.must(os.MkdirAll(filepath.Join(git, "mine"), 0o755))
	r.must(os.Symlink("mine", filepath.Join(git, "info")))
	r.must(os.WriteFile(filepath.Join(git, "mine", "own"), []byte("notes.txt\n"), 0o644))
	r.must(os.Symlink("own", filepath.Join(git, "mine", "exclude")))
	r.render(Options{})
	if text := r.read(".git/mine/own"); !strings.HasPrefix(text, "notes.txt\n") || !strings.Contains(text, "/.mcp.json\n") || len(r.shown(r.dir)) > 0 {
		t.Errorf("got:\n%s", text)
	}
	r.clean()
	if text := r.read(".git/mine/own"); text != "notes.txt\n" {
		t.Errorf("after the clean:\n%s", text)
	}
	for _, link := range []string{"info", "mine/exclude"} {
		if _, err := os.Readlink(filepath.Join(git, link)); err != nil {
			t.Error(err)
		}
	}
}

// Somebody can copy a repository together with the .git of a worktree, and Git shares the files of the copy.
func TestAFileInAFolderWithTheGitFolderOfAnotherOne(t *testing.T) {
	r := newSharedRepo(t)
	r.write("../copy/.git", "gitdir: ../web-app/.git\n")
	r.write("../copy/.mcp.json", "{}")
	if why := WhyShared(filepath.Join(r.home, "copy", ".mcp.json")); !strings.Contains(why, "leads into the Git folder of") {
		t.Errorf("the access token would go into it: %q", why)
	}
}
