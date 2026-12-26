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

// A chain of links to a file or folder that does not exist yet still leads out of the Git folder.
func TestMultiHopExcludeLinksLeadOut(t *testing.T) {
	t.Run("a link through a link to a missing file", func(t *testing.T) {
		r := newSharedRepo(t)
		away := filepath.Join(r.home, "dotfiles")
		r.must(os.MkdirAll(away, 0o755))
		info := filepath.Join(r.dir, ".git", "info")
		r.must(os.Remove(filepath.Join(info, "exclude")))
		r.must(os.Symlink(away, filepath.Join(info, "hop")))
		r.must(os.Symlink("hop/new.txt", filepath.Join(info, "exclude")))
		rep, err := Render(r.m, r.opts)
		if err != nil || rep.RefusedError() == nil || !strings.Contains(rep.RefusedError().Error(), "leads out of the Git folder to ~/dotfiles/new.txt") {
			t.Fatalf("got %+v %v", rep, err)
		}
		if _, err := os.Readlink(filepath.Join(info, "exclude")); err != nil {
			t.Errorf("the link was replaced: %v", err)
		}
		if entries, _ := os.ReadDir(away); len(entries) != 0 {
			t.Errorf("something was written outside: %v", entries)
		}
	})
	t.Run("a link through a link for the info folder", func(t *testing.T) {
		r := newSharedRepo(t)
		away := filepath.Join(r.home, "dotfiles")
		r.must(os.MkdirAll(away, 0o755))
		git := filepath.Join(r.dir, ".git")
		r.must(os.RemoveAll(filepath.Join(git, "info")))
		r.must(os.Symlink(filepath.Join(away, "sub"), filepath.Join(git, "hop")))
		r.must(os.Symlink("hop", filepath.Join(git, "info")))
		rep, err := Render(r.m, r.opts)
		if err != nil || rep.RefusedError() == nil || !strings.Contains(rep.RefusedError().Error(), "leads out of the Git folder to ~/dotfiles/sub/exclude") {
			t.Fatalf("got %+v %v", rep, err)
		}
		if entries, _ := os.ReadDir(away); len(entries) != 0 {
			t.Errorf("something was written outside: %v", entries)
		}
	})
	t.Run("a link loop", func(t *testing.T) {
		r := newSharedRepo(t)
		info := filepath.Join(r.dir, ".git", "info")
		r.must(os.Remove(filepath.Join(info, "exclude")))
		r.must(os.Symlink("b", filepath.Join(info, "a")))
		r.must(os.Symlink("a", filepath.Join(info, "b")))
		r.must(os.Symlink("a", filepath.Join(info, "exclude")))
		if LeadsOut(filepath.Join(info, "exclude")) == "" {
			t.Error("a link loop was not treated as leading out")
		}
	})
}

// Cleaning only one agent must not tell a person to take out lines that still hide the files of other agents.
func TestLinesThatMCPScopeWroteOutsideKeepsNeededLines(t *testing.T) {
	r := newSharedRepo(t)
	r.render(Options{})
	before := r.read(".git/info/exclude")
	r.outside(false, before)
	rep, err := CleanAgents(r.m, "web-app", []string{"codex"}, r.opts)
	if err != nil {
		t.Fatal(err)
	}
	var said string
	for _, a := range rep.Actions {
		if a.Status == "kept" {
			said = a.Detail
		}
	}
	if !strings.Contains(said, "/.codex/config.toml") {
		t.Fatalf("expected codex line in kept advice, got %q", said)
	}
	if strings.Contains(said, TempLine) || strings.Contains(said, "/.mcp.json") {
		t.Errorf("advised removing lines still hiding other agents: %q", said)
	}
}

// A check must not overwrite a LeadsOut exposure with advice to run mcpscope render, which does not change that file.
func TestCheckDoesNotAdviseRenderWhenExcludeLeadsOut(t *testing.T) {
	r := newSharedRepo(t)
	r.render(Options{})
	r.outside(false, "notes.txt\n")
	opts := r.opts
	opts.CheckOnly = true
	rep, err := Render(r.m, opts)
	if err != nil {
		t.Fatal(err)
	}
	sawExposed := false
	for _, a := range rep.Actions {
		if a.Exposed {
			sawExposed = true
			if strings.Contains(a.Repair, "mcpscope render") {
				t.Errorf("check advised mcpscope render for an outside exclude link: %+v", a)
			}
			if !strings.Contains(a.Detail, "leads out of the Git folder to ~/dotfiles/exclude") {
				t.Errorf("unexpected exposed detail: %+v", a)
			}
		}
	}
	if !sawExposed {
		t.Fatalf("expected exposed actions, got %+v", rep.Actions)
	}
}

// Refusal advice only names the exclude lines for agents that were actually refused.
func TestNameLinesMatchesRefusedAgents(t *testing.T) {
	r := newSharedRepo(t)
	repo := r.m.Repos["web-app"]
	repo.ClaudeLocalFallback = true
	r.m.Repos["web-app"] = repo
	r.outside(false, "notes.txt\n")
	rep, err := Render(r.m, r.opts)
	if err != nil || rep.RefusedError() == nil {
		t.Fatalf("%+v %v", rep, err)
	}
	text := rep.RefusedError().Error()
	if strings.Contains(text, "/.mcp.json") {
		t.Errorf("named /.mcp.json although claude uses fallback:\n%s", text)
	}
	if !strings.Contains(text, "/.codex/config.toml") {
		t.Errorf("missing /.codex/config.toml:\n%s", text)
	}
}
