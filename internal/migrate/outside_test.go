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
