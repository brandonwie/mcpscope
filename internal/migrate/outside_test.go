package migrate

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/brandonwie/mcpscope/internal/audit"
	"github.com/brandonwie/mcpscope/internal/manifest"
	"github.com/brandonwie/mcpscope/internal/oauth"
)

// The connect hides its files from Git, and npm does not see that.
func TestAConnectSaysThatNpmTakesTheToken(t *testing.T) {
	s := newSandbox(t)
	s.save(catalog("notion"))
	web := s.newRepo("web-app")
	s.write(filepath.Join(web, "package.json"), `{"name": "web-app", "version": "1.0.0"}`)
	const note = "npm publish in ~/web-app would put the access token of MCPScope into the package web-app, in .agents/plugins/mcpscope-repo/mcp_config.json, .codex/config.toml, .mcp.json and .opencode/opencode.json. " +
		`Hide them from npm with: printf '%s\n' /.agents/plugins/mcpscope-repo/mcp_config.json /.codex/config.toml /.mcp.json /.opencode/opencode.json >> ~/web-app/.npmignore`
	s.write(filepath.Join(web, ".npmignore"), "test\n")
	if notes := s.connect(web, with("notion")).Notes; !slices.Equal(notes, []string{note}) {
		t.Errorf("got  %q\nwant %q", notes, note)
	}
	rep, err := audit.Run(audit.Options{RepoPath: web, Manifest: s.settings()})
	s.must(err)
	audit.AddBlockedFiles(rep, s.settings())
	c := rep.Repos[0].Conflicts
	if len(c) != 1 || c[0].Code != "npm_package" || c[0].Severity != "warning" || c[0].Message+" "+c[0].Remediation != note || rep.Summary.WarningCount != 1 || len(rep.Conflicts) != 1 {
		t.Errorf("the review: %+v %+v", c, rep.Summary)
	}
}

// The settings can lose a repository without a command of MCPScope. Its files kept the servers and the access token, hidden
// from Git, and nobody named them.
func TestFoldersThatTheSettingsLost(t *testing.T) {
	const gone = " is not connected any more, but its config files still have the servers and the access token of MCPScope."
	for name, c := range map[string]struct {
		lose func(s *sandbox)
		slug string // what the folder can be called now, "" when nothing is lost
	}{
		"nothing is lost":        {func(*sandbox) {}, ""},
		"a pull of the dotfiles": {func(s *sandbox) { s.save(catalog("notion")) }, "web-app"},
		"a start over":           {func(s *sandbox) { s.startOver(catalog("notion")) }, "web-app"},
		"another folder": {func(s *sandbox) {
			m := s.settings()
			repo := m.Repos["web-app"]
			s.newRepo("new/web-app")
			repo.Path = "$HOME/new/web-app"
			m.Repos["web-app"] = repo
			s.save(m)
			s.update()
		}, "web-app-2"},
		"another name": {func(s *sandbox) {
			m := s.settings()
			m.Repos["shop"] = m.Repos["web-app"]
			delete(m.Repos, "web-app")
			s.save(m)
		}, ""},
		"the folder has another name": {func(s *sandbox) {
			s.save(catalog("notion"))
			s.must(os.Rename(filepath.Join(s.home, "web-app"), filepath.Join(s.home, "shop")))
		}, ""},
		"a disconnect that leaves the files": {func(s *sandbox) {
			_, err := Disconnect(DisconnectOptions{ManifestPath: s.path, StateDir: s.state, Slug: "web-app"})
			s.must(err)
		}, ""},
		"such a disconnect, and a server of the owner came back": {func(s *sandbox) {
			s.disconnect("web-app", false)
			s.must(os.Remove(s.at("web-app/.mcp.json")))
			s.takeBack(s.ahead()[0].ID)
		}, ""},
		"a disconnect that takes them away": {func(s *sandbox) {
			_, err := Disconnect(DisconnectOptions{ManifestPath: s.path, StateDir: s.state, Slug: "web-app", Clean: true})
			s.must(err)
		}, ""},
	} {
		t.Run(name, func(t *testing.T) {
			s := newSandbox(t)
			s.save(catalog("notion"))
			web := s.newRepo("web-app")
			worktree := s.worktree(web, "web-app-fix")
			s.write(filepath.Join(web, ".mcp.json"), "{\"mcpServers\": {"+postgresEntry+"}}\n")
			s.connect(web, with("notion"))
			c.lose(s)
			var want []LeftFolder
			if c.slug != "" {
				want = []LeftFolder{{web, "~/web-app" + gone, "Remove them with: mcpscope adopt ~/web-app --slug " + c.slug + " && mcpscope remove-repo " + c.slug + " --clean"}}
			}
			left := LeftFolders(s.settings(), s.state)
			if !slices.Equal(left, want) {
				t.Fatalf("got  %q\nwant %q", left, want)
			}
			rep, err := audit.Run(audit.Options{RepoPath: web, Manifest: s.settings()})
			if err == nil {
				AddLost(rep, s.settings(), false)
				told := slices.ContainsFunc(rep.Repos[0].Conflicts, func(c audit.ShadowConflict) bool { return c.Code == "left_behind" })
				if told != (want != nil) {
					t.Errorf("the review: %+v", rep.Repos[0].Conflicts)
				}
			}
			if want == nil {
				return
			}

			// These are the two commands.
			s.connect(web, func(o *AdoptOptions) { o.Slug = c.slug })
			_, err = Disconnect(DisconnectOptions{ManifestPath: s.path, StateDir: s.state, Slug: c.slug, Clean: true})
			s.must(err)
			if left := LeftFolders(s.settings(), s.state); len(left) > 0 {
				t.Errorf("after them: %q", left)
			}
			for path, text := range s.tree(web, worktree) {
				if strings.Contains(text, "/mcp/r/") {
					t.Errorf("%s still has the entries", path)
				}
			}
			if text := s.read(filepath.Join(web, ".mcp.json")); !strings.Contains(text, "postgres-local") {
				t.Errorf("the server of the owner is gone: %s", text)
			}
		})
	}
}

// People have ~/.mcpscope in the repository with their dotfiles, as a whole or with a link to the settings alone. The next
// `git add` there took the access token along, and the sign-ins with their key.
func TestAHomeFolderInGit(t *testing.T) {
	s := newSandbox(t)
	s.save(catalog("notion"))
	s.git(s.home, "init", "-q")
	s.connect(s.newRepo("web-app"), with("notion"))
	store, err := oauth.NewStore(s.state)
	s.must(err)
	s.must(store.PutHeader(manifest.VaultedHeaderPrefix+"notion/key", "https://mcp.notion.com/mcp", "value"))
	seen := func() string {
		out, err := exec.Command("git", "-C", s.home, "status", "--porcelain", "--untracked-files=all", "--", ".mcpscope").Output()
		s.must(err)
		return string(out)
	}
	const settings = "?? .mcpscope/manifest.json\n?? .mcpscope/manifest.json.lock\n"
	if got := seen(); got != settings {
		t.Errorf("Git sees:\n%s", got)
	}

	// An earlier version made these folders.
	for _, name := range []string{"run", "vault", "backups", "state"} {
		s.must(os.Remove(filepath.Join(s.state, name, ".gitignore")))
	}
	if !strings.Contains(seen(), "vault.key") {
		t.Fatal("the test shows nothing")
	}
	s.write(filepath.Join(s.state, "state", ".gitignore"), "/receipts\n")
	manifest.HidePrivate(s.state)
	if got := seen(); got != settings+"?? .mcpscope/state/.gitignore\n" {
		t.Errorf("Git sees:\n%s", got)
	}
	if _, err := os.Stat(filepath.Join(s.state, "logs")); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("a folder that nobody needs: %v", err)
	}
}

// On Linux a name can have any bytes. JSON has no place for them, so the settings got the path of another folder, and
// nothing found the entries again.
func TestAPathThatIsNoText(t *testing.T) {
	s := newSandbox(t)
	s.save(catalog("notion"))
	if err := os.Mkdir(filepath.Join(s.home, "Caf\xe9"), 0o755); err != nil {
		t.Skip("this disk takes only UTF-8: ", err)
	}
	web := s.newRepo("Caf\xe9/web-app")
	before := s.tree(web)
	const reason = `the path "~/Caf\xe9/web-app" has bytes that are not UTF-8, so MCPScope cannot save it. Give the folder another name`
	if _, err := Adopt(s.options(web, with("notion"))); !errors.Is(err, ErrWrongFolder) || !strings.Contains(err.Error(), reason) {
		t.Errorf("%v", err)
	}
	s.same("after the refusal", s.tree(web), before)

	// A worktree with such a name gets no files, and the others keep theirs.
	shop := s.newRepo("shop")
	s.connect(shop, with("notion"))
	worktree := s.worktree(shop, "shop-\xe9")
	before = s.tree(worktree)
	s.update()
	s.same("the worktree", s.tree(worktree), before)
	if !strings.Contains(s.read(filepath.Join(shop, ".mcp.json")), "/mcp/r/shop/") {
		t.Error("the main folder has no servers")
	}
}
