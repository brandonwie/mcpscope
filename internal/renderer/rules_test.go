package renderer

import (
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"
)

// about returns what a report says about a file of the repository, or about its folder.
func (r *sharedRepo) about(rep *Report, rel string) Action {
	for _, a := range rep.Actions {
		if path := strings.TrimPrefix(a.Path, r.dir+"/"); rel == path || strings.HasPrefix(rel, path+"/") {
			return a
		}
	}
	return Action{}
}

// The lines of .git/info/exclude do not reach into another repository. So MCPScope wrote its access token
// into a submodule that did not hide it, also into a file that the submodule shares.
func TestARepositoryInTheFolderStaysAsItIs(t *testing.T) {
	r := newSharedRepo(t)
	team := filepath.Join(r.dir, ".codex")
	r.write(".codex/config.toml", "model = \"gpt\"\n")
	initGitRepo(t, team)
	runGit(t, team, "add", "config.toml")
	rep, err := Render(r.m, Options{EnsureExclude: true, Takeover: true})
	want := "~/web-app/.codex/config.toml: Git sees this file, because .codex is a Git repository of its own, so MCPScope does not write its access token into it. Repair it with: mcpscope adopt ~/web-app --takeover-foreign --vendors claude,agy,opencode"
	if err != nil || rep.RefusedError() == nil || !strings.HasSuffix(rep.RefusedError().Error(), "this file:\n  "+want) {
		t.Errorf("%+v %v", rep, err)
	}
	if text := r.read(".codex/config.toml"); text != "model = \"gpt\"\n" {
		t.Errorf("a shared file changed: %s", text)
	}
}

// MCPScope hides its files in .git/info/exclude, and a .gitignore file counts more than that. With a
// rule there that takes one of them in again, Git offered the access token for a commit.
func TestARuleThatShowsAFileKeepsTheTokenOutOfIt(t *testing.T) {
	for _, c := range []struct {
		name, file, rules string
		seen, reason      string // the file that Git would see, "" for none
	}{
		{"a list of what Git takes", ".gitignore", "*\n!.gitignore\n!.mcp.json\n", ".mcp.json", ".gitignore has the rule !.mcp.json in line 3"},
		{"one file", ".gitignore", "!/.codex/config.toml\n", ".codex/config.toml", ".gitignore has the rule !/.codex/config.toml in line 1"},
		{"rules in a folder", ".opencode/.gitignore", "# mine\n!*.json\n", ".opencode/opencode.json", ".opencode/.gitignore has the rule !*.json in line 2"},
		{"a folder", ".gitignore", "!.agents/plugins/*/\n", agyConfig, "a rule in .gitignore shows its folder"},
		{"a file that is not complete yet", ".opencode/.gitignore", "!*.tmp\n", ".opencode/opencode.json", ".opencode/.gitignore has the rule !*.tmp in line 1"},
		{"a folder that stays hidden", ".gitignore", ".codex/\n!.codex/config.toml\n", "", ""},
		{"a file in a hidden folder", ".gitignore", "!mcp_config.json\n", "", ""},
	} {
		t.Run(c.name, func(t *testing.T) {
			r := newSharedRepo(t)
			r.write(c.file, c.rules)
			rep, err := Render(r.m, Options{EnsureExclude: true, Takeover: true})
			if err != nil || rep.Refused != (c.seen != "") {
				t.Fatalf("%+v %v", rep, err)
			}
			if files := r.shown(r.dir); len(files) > 0 {
				t.Errorf("Git sees the access token in %v", files)
			}
			for _, rel := range r.configs {
				a := r.about(rep, rel)
				if rel != c.seen {
					if a.refused() {
						t.Errorf("%s is refused too: %+v", rel, a)
					}
				} else if want := "Git sees this file, because " + c.reason + ", so MCPScope does not write its access token into it"; a.Detail != want || a.Repair == "" {
					t.Errorf("%s: %+v\nwant %s", rel, a, want)
				}
			}
		})
	}
}

// Somebody can also add such a rule when the file has been there for a long time. No check said that
// Git sees the access token from then on.
func TestARuleThatComesLater(t *testing.T) {
	r := newSharedRepo(t)
	own := r.ownFiles()
	r.render(Options{Takeover: true})
	r.write(".gitignore", "!.mcp.json\n")
	want := "~/web-app/.mcp.json: Git sees this file with the access token of MCPScope in it, because .gitignore has the rule !.mcp.json in line 1. Repair it with: mcpscope adopt ~/web-app --claude-local-fallback"
	for _, how := range []Options{{CheckOnly: true}, {DryRun: true}, {EnsureExclude: true}} {
		rep, err := Render(r.m, how)
		if err != nil || rep.RefusedError() == nil || !strings.HasSuffix(rep.RefusedError().Error(), want) {
			t.Fatalf("%+v: %+v %v", how, rep, err)
		}
	}

	// With that command, the entries are in Claude Code's own settings, and out of the file.
	repo := r.m.Repos["web-app"]
	repo.ClaudeLocalFallback = true
	r.m.Repos["web-app"] = repo
	r.render(Options{})
	if text := r.read(".mcp.json"); text != own[".mcp.json"] {
		t.Errorf("the file is not as the owner had it: %s", text)
	}
	if text := r.read("../.claude.json"); !strings.Contains(text, "/mcp/r/web-app/s/notion") {
		t.Errorf("Claude Code lost the server: %s", text)
	}
	if files := r.shown(r.dir); len(files) > 0 {
		t.Errorf("Git sees the access token in %v", files)
	}
	if rep := r.render(Options{CheckOnly: true}); rep.Drifted {
		t.Errorf("not in its final state: %+v", rep)
	}

	// Without the rule, Claude Code gets them from the file again.
	r.write(".gitignore", "")
	r.render(Options{})
	if text := r.read("../.claude.json"); strings.Contains(text, "/mcp/r/") || !strings.Contains(r.read(".mcp.json"), "/mcp/r/web-app/s/notion") {
		t.Errorf("the entries are not in one place: %s", text)
	}
}

// The branch of a worktree can have other rules than the main folder.
func TestARuleOfOneWorktree(t *testing.T) {
	r := newSharedRepo(t)
	worktree := filepath.Join(r.home, "web-app-login")
	runGit(t, r.dir, "worktree", "add", "-q", "-b", "login", worktree)
	r.write("../web-app-login/.gitignore", "!.mcp.json\n")
	repo := r.m.Repos["web-app"]
	repo.ClaudeLocalFallback = true
	r.m.Repos["web-app"] = repo
	r.render(Options{})
	if files := r.shown(worktree); len(files) > 0 {
		t.Errorf("Git sees the access token in %v", files)
	}
	settings, _ := ParseJSON([]byte(r.read("../.claude.json")))
	if folders, _, _ := settings.Entries("projects"); !slices.Equal(folders, []string{worktree}) {
		t.Errorf("only the worktree needs the other place: %v", folders)
	}
	if !strings.Contains(r.read(".mcp.json"), "/mcp/r/web-app/s/notion") {
		t.Error("the main folder lost its file")
	}
}

// Git says nothing about a file behind a link. So the answer comes only when the link is gone, and then
// the link has to come back.
func TestALinkComesBackWhenGitWouldSeeTheFile(t *testing.T) {
	r := newSharedRepo(t)
	r.write("../shared/codex/config.toml", "model = \"gpt\"\n")
	link := filepath.Join(r.dir, ".codex")
	if err := os.Symlink("../shared/codex", link); err != nil {
		t.Fatal(err)
	}
	r.write(".gitignore", "!config.toml\n")
	rep, err := Render(r.m, Options{EnsureExclude: true, Takeover: true})
	if a := r.about(rep, ".codex/config.toml"); err != nil || a.Status != "refused_tracked" || !strings.Contains(a.Detail, "the rule !config.toml in line 1") {
		t.Errorf("%+v %v", rep, err)
	}
	if target, err := os.Readlink(link); err != nil || target != "../shared/codex" {
		t.Errorf("the link of the owner is gone: %q %v", target, err)
	}
	if files := r.shown(r.dir); len(files) > 0 {
		t.Errorf("Git sees the access token in %v", files)
	}
}

// A .mcp.json that Git shares can be a link. MCPScope does not touch it when it uses the settings of
// Claude Code instead, but every later write refused it as a link of somebody else.
func TestASharedLinkIsNotInTheWayOfTheSettings(t *testing.T) {
	r := newSharedRepo(t)
	r.write("config/mcp.json", `{"mcpServers": {}}`)
	if err := os.Symlink("config/mcp.json", filepath.Join(r.dir, ".mcp.json")); err != nil {
		t.Fatal(err)
	}
	runGit(t, r.dir, "add", "-f", ".mcp.json")
	repo := r.m.Repos["web-app"]
	repo.ClaudeLocalFallback = true
	r.m.Repos["web-app"] = repo
	r.render(Options{Takeover: true})
	r.render(Options{})
	if text := r.read("config/mcp.json"); text != `{"mcpServers": {}}` || !strings.Contains(r.read("../.claude.json"), "/mcp/r/web-app/s/notion") {
		t.Errorf("the shared file: %s", text)
	}
}

// MCPScope asks Git with the help of a file in the temporary folder, and that can be full. Then the answer was a rule
// in .gitignore that nobody wrote, and a restore learned that Git sees nothing.
func TestAFullDiskIsNoRule(t *testing.T) {
	// The limit below holds for the whole process, and go test writes a log of its own into a file. So this test has its own.
	if os.Getenv("MCPSCOPE_TEST_FULL_DISK") == "" {
		child := exec.Command(os.Args[0], "-test.run=^TestAFullDiskIsNoRule$", "-test.count=1", "-test.v")
		child.Env = append(os.Environ(), "MCPSCOPE_TEST_FULL_DISK=1")
		if out, err := child.CombinedOutput(); err != nil || !strings.Contains(string(out), "--- PASS: TestAFullDiskIsNoRule") {
			t.Fatalf("%v\n%s", err, out)
		}
		return
	}
	r := newSharedRepo(t)
	var was syscall.Rlimit
	r.must(syscall.Getrlimit(syscall.RLIMIT_FSIZE, &was))
	signal.Ignore(syscall.SIGXFSZ)
	defer signal.Reset(syscall.SIGXFSZ)
	r.must(syscall.Setrlimit(syscall.RLIMIT_FSIZE, &syscall.Rlimit{Max: was.Max})) // no file gets a single byte
	rep, err := Render(r.m, Options{DryRun: true})
	exposes := Exposes(r.dir, "claude", []byte(`"url": "http://127.0.0.1:8787/mcp/r/web-app/s/notion"`))
	path, why := SharedInGit(r.dir, "claude")
	r.must(syscall.Setrlimit(syscall.RLIMIT_FSIZE, &was))
	r.must(err)
	for _, rel := range r.configs {
		if a := r.about(rep, rel); !a.refused() || !strings.HasPrefix(a.Detail, "Git did not say whether it shares this file (write ") {
			t.Errorf("%s: %+v", rel, a)
		}
	}
	if !strings.HasPrefix(exposes, "Git gives no answer (write ") {
		t.Errorf("a restore would write the access token: %q", exposes)
	}
	if path != "" || why != "" {
		t.Errorf("Git shares nothing: %q %q", path, why)
	}
}
