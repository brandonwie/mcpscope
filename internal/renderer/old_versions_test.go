package renderer

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/brandonwie/mcpscope/internal/manifest"
)

// version03 writes a config file as version 0.3 does, as a whole. Its receipt says nothing about single entries, but
// after a way back it still has the hashes of the newer version. edit is what somebody did with the file after that.
func (r *sharedRepo) version03(rel, receipt string, edit func(servers map[string]any)) (text string) {
	r.t.Helper()
	address := func(path string) map[string]any {
		entry := map[string]any{"url": "http://127.0.0.1:8787/mcp/r/web-app" + path, "headers": map[string]any{"Authorization": "Bearer x"}}
		if rel == ".mcp.json" {
			entry["type"] = "http"
		}
		return entry
	}
	own := map[string]any{"figma": map[string]any{"command": "figma"}}
	servers := map[string]any{
		"mcpscope": address("/gateway"), "notion": address("/s/notion"), "figma": own["figma"],
		"sentry": map[string]any{"command": "sentry-mcp", "args": []string{}, "env": map[string]any{"API_KEY": "${API_KEY}"}},
		"playwright": map[string]any{"command": "/old/place/mcpscope", "env": map[string]any{"DEBUG": "off", "TEAM": "${TEAM}"},
			"args": []string{"stdio-shim", "--repo", "web-app", "--server", "playwright", "--", "npx", "@playwright/mcp"}},
	}
	servers["mcpscope"].(map[string]any)["headers"].(map[string]any)["X-MCPScope-Worktree"] = r.dir
	write := func() string {
		text := string(encode(map[string]any{"_comment": "mcpscope-generated: managed by MCPScope", "mcpServers": servers}))
		r.write(rel, text)
		return text
	}
	written := write()
	r.receipts(func(files map[string]any) {
		path := filepath.Join(r.dir, rel)
		rec := files[path].(map[string]any)
		rec["sha256"], rec["passthrough"] = digest([]byte(written)), own
		delete(rec, "by_entry")
		switch receipt {
		case "its receipt":
			delete(rec, "server_hashes")
		case "no receipt":
			delete(files, path)
		}
	})
	edit(servers)
	return write()
}

// Version 0.3 wrote two files as a whole, so for MCPScope an entry in them was its own. What somebody had added to it, such
// as a timeout, was gone after the update without a word. And after a way back to version 0.3 and a second update,
// MCPScope said that somebody else had changed the files. Later it looked for additions, and another value was still gone.
func TestAFileOfVersion03(t *testing.T) {
	of := func(servers map[string]any, name string) map[string]any { return servers[name].(map[string]any) }
	for name, c := range map[string]struct {
		edit    func(servers map[string]any)
		changed string // the entry that somebody added something to
	}{
		"as it was written":           {func(map[string]any) {}, ""},
		"with one more server":        {func(s map[string]any) { s["github"] = map[string]any{"command": "github"} }, ""},
		"with a timeout":              {func(s map[string]any) { of(s, "notion")["timeout"] = 60000 }, "notion"},
		"with a header":               {func(s map[string]any) { of(of(s, "notion"), "headers")["X-Team"] = "web" }, "notion"},
		"with a timeout of a command": {func(s map[string]any) { of(s, "sentry")["timeout"] = 60000 }, "sentry"},
		"with a variable":             {func(s map[string]any) { of(of(s, "sentry"), "env")["DEBUG"] = "1" }, "sentry"},
		"with another type":           {func(s map[string]any) { of(s, "notion")["type"] = "sse" }, "notion"},
		"with a command beside it":    {func(s map[string]any) { of(s, "notion")["command"] = "notion" }, "notion"},
		"with another token":          {func(s map[string]any) { of(of(s, "notion"), "headers")["Authorization"] = "Bearer ${TEAM_KEY}" }, "notion"},
		"with another command":        {func(s map[string]any) { of(s, "sentry")["command"] = "my-sentry" }, "sentry"},
		"with an argument":            {func(s map[string]any) { of(s, "sentry")["args"] = []string{"--read-only"} }, "sentry"},
		"with another value":          {func(s map[string]any) { of(of(s, "sentry"), "env")["API_KEY"] = "${TEAM_KEY}" }, "sentry"},
		"with an argument behind MCPScope": {func(s map[string]any) {
			of(s, "playwright")["args"] = append(of(s, "playwright")["args"].([]string), "--headless")
		}, "playwright"},
		"with another value behind MCPScope": {func(s map[string]any) { of(of(s, "playwright"), "env")["DEBUG"] = "on" }, "playwright"},
	} {
		for _, rel := range []string{".mcp.json", agyConfig} {
			for _, receipt := range []string{"its receipt", "its receipt after a way back", "no receipt"} {
				t.Run(name+" "+rel+" with "+receipt, func(t *testing.T) {
					r := newSharedRepo(t)
					r.m.Servers["sentry"] = manifest.ServerConfig{Transport: "stdio", StdioMode: "direct", Command: "sentry-mcp", Env: map[string]string{"API_KEY": "${API_KEY}"}}
					r.m.Servers["playwright"] = manifest.ServerConfig{Transport: "stdio", Command: "npx", Args: []string{"@playwright/mcp"}, Env: map[string]string{"DEBUG": "off", "TEAM": "${TEAM}"}}
					for _, name := range []string{"sentry", "playwright"} {
						r.m.Repos["web-app"].Servers[name] = manifest.ServerToggle{Enabled: true}
					}
					r.render(Options{})
					text := r.version03(rel, receipt, c.edit)
					servers := func() map[string]any { return readJSON(t, filepath.Join(r.dir, rel))["mcpServers"].(map[string]any) }

					rep, err := Render(r.m, r.opts)
					r.must(err)
					if c.changed != "" {
						want := changedReason([]string{c.changed})
						if a := r.about(rep, rel); a.Status != "refused_drift" || a.Detail != want || r.read(rel) != text {
							t.Errorf("%+v\n%s", a, r.read(rel))
						}
						// A disconnect takes an address out also when somebody changed it, and it says that before.
						reasons, err := ChangedEntries(r.m, "web-app", Agents, r.opts)
						if named := reasons[filepath.Join(r.dir, rel)] == want; err != nil || named != (c.changed != "sentry" && receipt != "no receipt") {
							t.Errorf("before a disconnect: %q %v", reasons, err)
						}
						rep = r.render(Options{Takeover: true})
					}
					if rep.Refused || r.render(Options{CheckOnly: true}).Drifted {
						t.Fatalf("%+v", rep)
					}
					now := servers()
					for _, own := range []string{"figma", "github"} {
						if strings.Contains(text, own) != (now[own] != nil) {
							t.Errorf("%s: %v", own, now[own])
						}
					}
					if got := slices.Contains(sortedKeys(of(now, "sentry")), "cwd"); got != (rel == agyConfig) || strings.Contains(r.read(rel), "Bearer x\"") {
						t.Errorf("an entry of version 0.3 stayed: %v", now)
					}
				})
			}
		}
	}
}

// Version 0.2 wrote its tables first and the text of the owner behind them, so the model of the owner became a part of
// its last table. With the update, that line was gone. The update takes its tables over as a whole, as it does with the
// other files that version 0.2 made.
func TestACodexFileOfVersion02(t *testing.T) {
	r := newSharedRepo(t)
	r.write(".local/mcpscope/codex/config.toml", `# mcpscope-managed-mcp-ids-v1: notion, sentry
# mcpscope-generated: managed by mcpscope; unrelated tables are preserved.

[mcp_servers.sentry]
enabled = false

[mcp_servers.notion]
url = "http://127.0.0.1:8787/mcp/s/notion"
tool_timeout_sec = 60

# mine
model = "o3"
notify = [
  "say",
]

[mcp_servers.figma]
command = "figma"
`)
	r.must(os.Symlink(filepath.Join(".local", "mcpscope", "codex"), filepath.Join(r.dir, ".codex")))
	r.render(Options{})
	text := r.read(".codex/config.toml")
	own, tables, _ := strings.Cut(text, "[mcp_servers.")
	if !strings.Contains(own, "# mine\nmodel = \"o3\"\nnotify = [\n  \"say\",\n]\n") || !strings.HasPrefix(tables, "figma]\ncommand = \"figma\"\n") {
		t.Errorf("the settings of the owner are not at the top:\n%s", text)
	}
	if strings.Contains(text, "tool_timeout_sec") || strings.Contains(text, "sentry") || !strings.Contains(text, "/mcp/r/web-app/s/notion") {
		t.Errorf("the tables are still those of version 0.2:\n%s", text)
	}
}
