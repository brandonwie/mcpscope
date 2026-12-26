package audit

import (
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/brandonwie/mcpscope/internal/manifest"
	"github.com/brandonwie/mcpscope/internal/renderer"
)

// A file that MCPScope may not write is one finding, also when the review names it already.
func TestBlockedFiles(t *testing.T) {
	entry := func(old, new string) func(string) string {
		return func(text string) string { return strings.Replace(text, old, new, 1) }
	}
	for name, c := range map[string]struct {
		edit   func(text string) string
		shared bool
		codes  string
		says   string
	}{
		"nobody touched it": {codes: "", says: "Its config files point to MCPScope. Test a server to be sure."},
		"a changed entry":   {edit: entry(`"url": `, `"timeout": 5, "url": `), codes: "blocked_file", says: "But MCPScope cannot change ~/web-app/.mcp.json."},
		// It said that the files point to MCPScope, and mcpscope render --check failed at the same time.
		"one entry is missing": {codes: "", edit: func(text string) string {
			return regexp.MustCompile(`(?s),\s*"notion": \{.*?\n    \}`).ReplaceAllString(text, "")
		}, says: "But not all of its config files are up to date: ~/web-app/.mcp.json. Write them again with `mcpscope render --repo web-app`."},
		"an entry that goes around MCPScope": {
			edit: func(string) string {
				return `{"mcpServers":{"linear":{"type":"http","url":"https://linear.example.com/mcp"}}}`
			},
			codes: "direct_url_bypassing_broker",
		},
		"shared in Git": {shared: true, codes: "git_tracked_team_config", edit: func(text string) string {
			return regexp.MustCompile(`Bearer \w+`).ReplaceAllString(text, "Bearer a-key-of-the-team")
		}},
		// It said only that Git shares the file, and the access token is in it.
		"added to Git": {shared: true, codes: "git_tracked_team_config blocked_file"},
	} {
		t.Run(name, func(t *testing.T) {
			home, err := filepath.EvalSymlinks(t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			t.Setenv("HOME", home)
			t.Setenv("MCPSCOPE_HOME", filepath.Join(home, ".mcpscope"))
			web := filepath.Join(home, "web-app")
			run := func(args ...string) {
				t.Helper()
				if out, err := exec.Command("git", args...).CombinedOutput(); err != nil {
					t.Fatalf("git %v: %v\n%s", args, err, out)
				}
			}
			run("init", "-q", web)
			m := &manifest.Manifest{
				SchemaVersion: manifest.SchemaVersion, Broker: manifest.DefaultBroker(),
				Servers: map[string]manifest.ServerConfig{
					"linear": {Transport: "http", URL: "https://linear.example.com/mcp", AuthTier: "broker"},
					"notion": {Transport: "http", URL: "https://notion.example.com/mcp", AuthTier: "broker"},
				},
				Repos: map[string]manifest.RepoConfig{"web-app": {Path: web, Vendors: []string{"claude"}, Servers: map[string]manifest.ServerToggle{"linear": {Enabled: true}, "notion": {Enabled: true}}}},
			}
			if _, err := renderer.Render(m, renderer.Options{EnsureExclude: true}); err != nil {
				t.Fatal(err)
			}
			file := filepath.Join(web, ".mcp.json")
			if c.edit != nil {
				raw, err := os.ReadFile(file)
				if err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(file, []byte(c.edit(string(raw))), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			if c.shared {
				run("-C", web, "add", "-f", ".mcp.json")
			}
			rep, err := Run(Options{Manifest: m, HomeDir: home})
			if err != nil {
				t.Fatal(err)
			}
			AddBlockedFiles(rep, m)
			var codes []string
			for _, found := range rep.Repos[0].Conflicts {
				codes = append(codes, found.Code)
				if found.Remediation == "" || !strings.Contains(found.Message, "~/web-app/.mcp.json") {
					t.Errorf("no way out: %+v", found)
				}
			}
			if c.says != "" && rep.Repos[0].Explanation != "web-app is already connected. "+c.says {
				t.Errorf("%q, want %q", rep.Repos[0].Explanation, c.says)
			}
			if strings.Join(codes, " ") != c.codes || len(rep.Conflicts) != len(codes) || rep.Summary.CriticalCount+rep.Summary.WarningCount != len(codes) {
				t.Errorf("%+v, want %q", rep, c.codes)
			}
		})
	}
}
