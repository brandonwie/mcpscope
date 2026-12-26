package migrate

import (
	"path/filepath"
	"slices"
	"testing"

	"github.com/brandonwie/mcpscope/internal/audit"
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
