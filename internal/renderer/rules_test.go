package renderer

import (
	"fmt"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"

	"github.com/brandonwie/mcpscope/internal/manifest"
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

// Most Mac disks take .MCP.json and .mcp.json for the same file. MCPScope asked Git only for its own names, and Git
// compares every letter. So a file that the team shares under another name got the access token.
func TestFilesWithOtherLetters(t *testing.T) {
	names := map[string]string{".mcp.json": ".MCP.json", ".codex/config.toml": ".Codex/config.toml",
		agyConfig: ".Agents/plugins/mcpscope-repo/mcp_config.json", ".opencode/opencode.json": ".OpenCode/opencode.json"}
	for _, c := range []struct {
		name            string
		shared, letters bool // Git has the files, and it compares every letter
		reason          string
	}{
		{"files that Git shares", true, false, trackedReason},
		{"files that Git shares, and it compares every letter", true, true, trackedReason},
		{"files that Git hides", false, false, ""},
		{"files that Git cannot hide", false, true, seenReason("its name here is .MCP.json, and Git tells upper and lower case apart")},
	} {
		t.Run(c.name, func(t *testing.T) {
			r := newSharedRepo(t)
			own := r.ownFiles()
			r.must(os.RemoveAll(filepath.Join(r.dir, ".mcp.json")))
			for _, dir := range []string{".codex", ".agents", ".opencode"} {
				r.must(os.RemoveAll(filepath.Join(r.dir, dir)))
			}
			for rel, name := range names {
				r.write(name, own[rel])
			}
			if runGit(t, r.dir, "config", "core.ignorecase", fmt.Sprint(!c.letters)); c.shared {
				runGit(t, r.dir, "add", ".")
			}
			_, err := os.Stat(filepath.Join(r.dir, ".mcp.json"))
			refused := err == nil && c.reason != "" // on a disk that compares every letter too, these are other files

			rep, err := Render(r.m, Options{EnsureExclude: true, Takeover: true})
			r.must(err)
			if a := r.about(rep, ".mcp.json"); refused && a.Detail != c.reason {
				t.Errorf("%+v", a)
			}
			for rel, name := range names {
				if a := r.about(rep, rel); a.refused() != refused || refused && r.read(name) != own[rel] {
					t.Errorf("%+v\n%s", a, r.read(name))
				}
			}
			runGit(t, r.dir, "diff", "--exit-code")
			if files := r.shown(r.dir); len(files) > 0 {
				t.Errorf("Git sees the access token in %v", files)
			}
		})
	}
}

// An old entry can be a folder below the root of a repository. Git compares the letters of that folder too, also when it
// looks for the files in all letters.
func TestAFolderWithOtherLettersAboveTheFiles(t *testing.T) {
	r := newSharedRepo(t)
	own, top := r.ownFiles(), r.dir
	for rel, text := range own {
		r.write("Docs/"+rel, text)
	}
	runGit(t, top, "add", ".")
	r.dir = filepath.Join(top, "docs")
	r.must(os.Rename(filepath.Join(top, "Docs"), r.dir))
	if _, err := os.Stat(filepath.Join(top, "DOCS")); err != nil {
		t.Skip("this disk tells the two names apart")
	}
	repo := r.m.Repos["web-app"]
	repo.Path = r.dir
	r.m.Repos["web-app"] = repo
	rep, err := Render(r.m, Options{EnsureExclude: true, Takeover: true})
	r.must(err)
	for rel, text := range own {
		if a := r.about(rep, rel); a.Detail != trackedReason || r.read(rel) != text {
			t.Errorf("%+v\n%s", a, r.read(rel))
		}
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

// Claude Code finds the servers of MCPScope in one of two files. On a move the old one lost them first, so when the new
// one was refused, Claude Code had none of them.
func TestTheOldPlaceKeepsItsServersUntilTheNewOneHasThem(t *testing.T) {
	r := newSharedRepo(t)
	const settings, team, mine = "../.claude.json", `{"mcpServers": {"notion": {"command": "team-notion"}}}`, `"mcpServers": {"notion": {"command": "my-notion"}}`
	seen := func(rel string) bool {
		text, _ := os.ReadFile(filepath.Join(r.dir, rel))
		return strings.Contains(string(text), "/mcp/r/web-app/s/notion")
	}
	refused := func(what, stays string) {
		t.Helper()
		rep, err := Render(r.m, r.opts)
		if err != nil || !rep.Refused || !seen(stays) {
			t.Errorf("%s: %s has the server: %v\n%+v %v", what, stays, seen(stays), rep, err)
		}
	}
	fallback := func(on bool) {
		r.m = r.changed(func(_ *manifest.Manifest, repo *manifest.RepoConfig) { repo.ClaudeLocalFallback = on })
	}
	r.render(r.opts)

	fallback(true)
	r.write(".gitignore", "!.mcp.json\n")
	r.write(settings, `{"projects": {"`+r.dir+`": {`+mine+`}}}`)
	refused("the settings have a server with this name", ".mcp.json")
	r.must(os.Remove(filepath.Join(r.dir, settings)))
	r.render(r.opts)
	if !seen(settings) {
		t.Fatal("no move into the settings")
	}

	r.write(".gitignore", "")
	r.write(".mcp.json", team)
	refused("the file has a server with this name", settings)
	r.must(os.Remove(filepath.Join(r.dir, ".mcp.json")))

	fallback(false)
	r.write(".gitignore", "!.mcp.json\n")
	refused("Git sees the file, and the settings are no longer wanted", settings)

	r.write(".gitignore", "")
	r.render(r.opts)
	if !seen(".mcp.json") || seen(settings) {
		t.Error("the servers are not in the file alone")
	}
}

// Git sees .mcp.json now, and the servers cannot leave it: a server of the owner is in the way in the settings, or he changed
// an entry in the file. The report was about the settings only, so nobody knew that the access token is still in the other
// file. And a changed entry went away without a word.
func TestTheTokenIsNamedWhenTheServersCannotMove(t *testing.T) {
	const command = "mcpscope adopt ~/web-app --takeover-foreign"
	shown := "Git sees this file with the access token of MCPScope in it, because .gitignore has the rule !.mcp.json in line 1"
	for name, tt := range map[string]struct {
		settings bool   // the owner has a server there
		inside   bool   // Claude Code's settings live below the folder too
		file     string // what the report says about .mcp.json
	}{
		"a server in the settings":             {true, false, shown},
		"a server in settings inside the repo": {true, true, shown},
		"a changed entry in the file":          {false, false, shown + "; somebody changed the entry mcpscope after MCPScope wrote it"},
	} {
		t.Run(name, func(t *testing.T) {
			r := newSharedRepo(t)
			settingsRel, settingsPath := "../.claude.json", filepath.Join(r.home, ".claude.json")
			if tt.inside {
				r.opts.ClaudeConfigDir = filepath.Join(r.dir, ".claude-local")
				settingsRel, settingsPath = ".claude-local/.claude.json", ".claude-local/.claude.json"
			}
			r.m = r.changed(func(_ *manifest.Manifest, repo *manifest.RepoConfig) { repo.ClaudeLocalFallback = true })
			r.render(r.opts)
			if tt.inside {
				r.write(".gitignore", "!.mcp.json\n.claude-local/\n")
			} else {
				r.write(".gitignore", "!.mcp.json\n")
			}
			if tt.settings {
				r.write(settingsRel, `{"projects": {"`+r.dir+`": {"mcpServers": {"notion": {"command": "my-notion"}}}}}`)
			} else {
				r.write(".mcp.json", strings.Replace(r.read(".mcp.json"), `"type": "http"`, `"type": "http", "timeout": 60000`, 1))
			}
			file := r.read(".mcp.json")
			for how, opts := range map[string]Options{
				"doctor":      {CheckOnly: true, ClaudeConfigDir: r.opts.ClaudeConfigDir},
				"the audit":   {DryRun: true, ClaudeConfigDir: r.opts.ClaudeConfigDir},
				"the service": r.opts,
			} {
				rep, err := Render(r.m, opts)
				if err != nil || !rep.Refused {
					t.Fatalf("%s: %+v %v", how, rep, err)
				}
				a := r.about(rep, ".mcp.json")
				if a.Detail != tt.file || !a.Exposed || a.Repair != command || a.Effect != "The command replaces entries that MCPScope did not write, after a backup." {
					t.Errorf("%s: %+v", how, a)
				}
				if a := r.about(rep, settingsPath); tt.settings && (a.Detail != foreignReason([]string{"notion"}) || a.Exposed || a.Repair != command) {
					t.Errorf("%s: %+v", how, a)
				}
			}
			if now := r.read(".mcp.json"); now != file {
				t.Errorf("the file changed: %s", now)
			}
			opts := r.opts
			opts.Takeover = true // the command does this after a backup
			r.render(opts)
			if files := r.shown(r.dir); len(files) > 0 || !strings.Contains(r.read(settingsRel), "/mcp/r/web-app/s/notion") {
				t.Errorf("Git sees the access token in %v, and the settings have %s", files, r.read(settingsRel))
			}
		})
	}
}

// Some people keep the settings of Claude Code in a repository, with a link to them in the home folder, or the home folder
// is a repository. MCPScope asked Git only about the files in the folders that it connects, so its access token came into a
// file that Git shares, or that the next git add takes along.
func TestSettingsThatGitShares(t *testing.T) {
	for _, place := range []string{".claude.json", "dotfiles/claude.json"} {
		t.Run(place, func(t *testing.T) {
			r := newSharedRepo(t)
			file := filepath.Join(r.home, place)
			r.write("../"+place, "{\"theme\": \"dark\"}\n")
			if place != ".claude.json" {
				r.link(place, "../.claude.json")
			}
			runGit(t, filepath.Dir(file), "init", "-q")
			r.write(".mcp.json", `{"mcpServers": {}}`)
			runGit(t, r.dir, "add", ".mcp.json")
			r.m = r.changed(func(_ *manifest.Manifest, repo *manifest.RepoConfig) { repo.ClaudeLocalFallback = true })
			reason, repair := trackedReason, "mcpscope adopt ~/web-app --vendors codex,agy,opencode"
			stays := func(when string, m *manifest.Manifest, text string) {
				t.Helper()
				rep, err := Render(m, r.opts)
				a := r.about(rep, file)
				if err != nil || a.Status != "refused_tracked" || a.Detail != reason || a.Repair != repair {
					t.Errorf("%s: %+v %v", when, a, err)
				}
				if now := r.read("../" + place); now != text {
					t.Errorf("%s: MCPScope changed a file that Git shares: %s", when, now)
				}
			}
			tracked, hide := repair, "printf '%s\\n' /"+filepath.Base(file)+" >> "+Tilde(filepath.Join(filepath.Dir(file), ".gitignore"))
			reason, repair = openReason, hide
			stays("Git only sees the file", r.m, "{\"theme\": \"dark\"}\n")
			if out, err := exec.Command("sh", "-c", repair).CombinedOutput(); err != nil {
				t.Fatalf("%v %s", err, out)
			}
			r.render(r.opts)
			written := r.read("../" + place)
			if !ownText.MatchString(written) {
				t.Fatalf("Git does not share the settings yet, and they have no server: %s", written)
			}

			runGit(t, filepath.Dir(file), "add", "-f", filepath.Base(file))
			reason, repair = trackedReason, tracked
			stays("a server less", r.turn("notion", manifest.ServerToggle{}), written)
			// Cleaning leaves a tracked settings file untouched and reports that entries stayed.
			rep, err := CleanAgents(r.m, "web-app", Agents, r.opts)
			if err != nil || !rep.Refused {
				t.Fatalf("clean of tracked settings: %+v %v", rep, err)
			}
			a := r.about(rep, file)
			if a.Status != "refused_tracked" || a.Detail != trackedReason+", so the entries of MCPScope stay in it" || !a.Exposed {
				t.Errorf("clean action for tracked settings: %+v", a)
			}
			if rest := r.read("../" + place); rest != written {
				t.Errorf("clean changed a tracked settings file: %s", rest)
			}
			stays("a new connect", r.m, written)
		})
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
