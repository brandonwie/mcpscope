package renderer

import (
	"strings"
	"testing"

	"github.com/brandonwie/mcpscope/internal/manifest"
)

// When the user says that Codex may always use a tool, Codex saves that below the entry of the server.
// MCPScope took this for a change of its entry, and then it did not write the file any more.
func TestCodexKeepsWhatTheUserAllows(t *testing.T) {
	const file = ".codex/config.toml"
	allow := func(server, tool string) string {
		return "\n[mcp_servers." + server + ".tools." + tool + "]\napproval_mode = \"approve\"\n"
	}
	r := newSharedRepo(t)
	r.write(file, "model = \"o3\"\n\n[mcp_servers.postgres-local]\ncommand = \"postgres-local\"\n"+allow("postgres-local", "query"))
	r.render(r.opts)
	r.write(file, r.read(file)+allow("notion", "search")+strings.TrimSuffix(allow("notion", "\"create page\""), "\n"))
	before := r.read(file)
	r.render(r.opts)
	if got := r.read(file); got != before {
		t.Errorf("nothing changed, and the file is new: %s", got)
	}

	entry := func(server string) map[string]any {
		t.Helper()
		tables, err := CodexServerTables(r.read(file))
		if err != nil {
			t.Fatal(err)
		}
		table, _ := tables[server].(map[string]any)
		return table
	}
	for _, step := range []struct {
		name    string
		servers map[string]bool
	}{{"a new server", map[string]bool{"notion": true, "linear": true}}, {"the server goes away", map[string]bool{"linear": true}}} {
		repo := r.m.Repos["web-app"]
		repo.Servers = map[string]manifest.ServerToggle{}
		for server := range step.servers {
			r.m.Servers[server] = manifest.ServerConfig{Transport: "http", URL: "https://" + server + ".example.com/mcp", BrokerID: server, AuthTier: "broker"}
			repo.Servers[server] = manifest.ServerToggle{Enabled: true}
		}
		r.m.Repos["web-app"] = repo
		r.render(r.opts)
		text := r.read(file)
		for _, tool := range []string{"search", "\"create page\""} {
			if n := strings.Count(text, allow("notion", tool)); (n == 1) != step.servers["notion"] {
				t.Errorf("%s: %d answers for %s: %s", step.name, n, tool, text)
			}
		}
		if notion := entry("notion"); (notion["url"] != nil) != step.servers["notion"] || (notion == nil) == step.servers["notion"] {
			t.Errorf("%s: Codex does not start with half an entry: %v", step.name, notion)
		}
		if entry("linear")["url"] == nil || strings.Count(text, allow("postgres-local", "query")) != 1 || !strings.HasPrefix(text, "model = \"o3\"\n") {
			t.Errorf("%s: the rest is wrong: %s", step.name, text)
		}
	}
}

// The answer of the user does not make an entry of somebody else into one of MCPScope.
func TestAnAnswerIsNoEntry(t *testing.T) {
	const file, answer = ".codex/config.toml", "[mcp_servers.notion.tools.search]\napproval_mode = \"approve\"\n"
	r := newSharedRepo(t)
	r.write(file, answer)
	r.render(r.opts)
	if text := r.read(file); !strings.Contains(text, "/s/notion") || strings.Count(text, answer) != 1 {
		t.Errorf("only the answer was there, so the entry has room: %s", text)
	}

	changed := strings.Replace(r.read(file), "[mcp_servers.notion]\n", "[mcp_servers.notion]\nenabled = false\n", 1)
	r.write(file, changed)
	if rep, err := Render(r.m, r.opts); err != nil || !rep.Refused || r.read(file) != changed {
		t.Errorf("somebody changed the entry itself: %+v, %v", rep, err)
	}
}
