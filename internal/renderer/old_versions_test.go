package renderer

import (
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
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

// In version 0.3 a worktree with an entry of its own also wrote into the main folder, and turned off there what it did
// not have itself. MCPScope took that for a change of the owner, so Codex stayed without the server until somebody acted.
func TestWhatVersion03TurnedOffInTheMainFolder(t *testing.T) {
	const file = ".codex/config.toml"
	for _, by := range []string{"version 0.3", "the owner"} {
		r := newSharedRepo(t)
		r.m.Repos["web-app-fix"] = manifest.RepoConfig{Path: "$HOME/web-app-fix", Vendors: []string{"codex"}}
		r.render(Options{RepoFilter: "web-app"})
		off := regexp.MustCompile(`(?s)(\[mcp_servers.notion\]\n).*`).ReplaceAllString(r.read(file), "${1}enabled = false\n")
		r.write(file, off)
		path := filepath.Join(r.dir, file)
		r.receipts(func(files map[string]any) { delete(files[path].(map[string]any), "joined") })
		if by == "version 0.3" {
			doc, err := parseCodex(off)
			r.must(err)
			worktree := encode(map[string]receipt03{path: {Path: path, Vendor: "codex", SHA: digest([]byte(off)), Servers: doc.serverHashes(nil)}})
			r.must(os.WriteFile(filepath.Join(manifest.ReceiptsDir(manifest.DefaultStateDir()), "web-app-fix.json"), worktree, 0o600))
		}
		_, err := Render(r.m, Options{RepoFilter: "web-app", EnsureExclude: true})
		if r.must(err); (r.read(file) == off) != (by == "the owner") {
			t.Errorf("%s turned it off, and now the file is\n%s", by, r.read(file))
		}
	}
}

// receipt03 is what version 0.3 knows of a receipt.
type receipt03 struct {
	Path        string            `json:"path"`
	Vendor      string            `json:"vendor"`
	SHA         string            `json:"sha256"`
	Marker      string            `json:"managed_marker"`
	Preimage    string            `json:"preimage_sha256,omitempty"`
	Passthrough map[string]any    `json:"passthrough,omitempty"`
	Servers     map[string]string `json:"server_hashes,omitempty"`
}

// The service of version 0.3 writes .mcp.json and the two files for Antigravity again as a whole whenever their sum is
// the one in the receipt. It knows only its comment and the servers, so after one pass of a newer version the other
// settings of the owner were gone at the next worktree, without a backup.
func TestVersion03LeavesWhatItDoesNotKnow(t *testing.T) {
	const metadata = pluginDir + "/plugin.json"
	first := func(text, member string) string { return strings.Replace(text, "{", "{"+member+",", 1) }
	server := func(entry string) func(string) string {
		return func(text string) string {
			return strings.Replace(text, `"mcpServers": {`, `"mcpServers": {`+entry+`,`, 1)
		}
	}
	for what, c := range map[string]struct {
		rels   []string
		edit   func(text string) string
		writes bool // version 0.3 may
	}{
		"nothing":                       {[]string{".mcp.json", agyConfig, metadata}, func(text string) string { return text }, true},
		"a server":                      {[]string{".mcp.json", agyConfig}, server(`"figma": {"command": "figma", "timeout": 30}`), true},
		"no comment":                    {[]string{".mcp.json", agyConfig}, func(text string) string { return strings.Replace(text, `"_comment": "`+ownNote+`",`, "", 1) }, true},
		"another setting":               {[]string{".mcp.json", agyConfig, metadata}, func(text string) string { return first(text, `"homepage": "https://example.com"`) }, false},
		"a comment of its own":          {[]string{".mcp.json", agyConfig}, func(text string) string { return strings.Replace(text, ownNote, "ask the team first", 1) }, false},
		"another version":               {[]string{metadata}, func(text string) string { return strings.Replace(text, "0.3.0-dev", "2.0.0", 1) }, false},
		"a second group":                {[]string{".mcp.json", agyConfig}, func(text string) string { return first(text, `"mcpServers": {"figma": {"command": "figma"}}`) }, false},
		"a server twice":                {[]string{".mcp.json", agyConfig}, server(`"figma": {"command": "a"}, "figma": {"command": "b"}`), false},
		"a long number":                 {[]string{".mcp.json", agyConfig}, server(`"figma": {"command": "figma", "team": 9007199254740993}`), false},
		"an own entry of a live server": {[]string{".mcp.json", agyConfig}, server(`"linear": {"command": "linear"}`), false},
	} {
		for _, rel := range c.rels {
			t.Run(what+" in "+rel, func(t *testing.T) {
				r := newSharedRepo(t)
				r.m.Servers["linear"] = manifest.ServerConfig{Transport: "http", URL: "https://mcp.linear.app/mcp", BrokerID: "linear", AuthTier: "broker"}
				r.m.Repos["web-app"].Servers["linear"] = manifest.ServerToggle{Enabled: true, Exposure: "gateway"}
				r.render(Options{})
				text := c.edit(r.read(rel))
				r.write(rel, text)
				path, record := filepath.Join(r.dir, rel), filepath.Join(manifest.ReceiptsDir(manifest.DefaultStateDir()), "web-app.json")
				old := map[string]receipt03{}
				sum := func() string {
					raw, err := os.ReadFile(record)
					r.must(err)
					r.must(json.Unmarshal(raw, &old))
					return old[path].SHA
				}

				r.render(Options{})
				text = r.read(rel) // with the comment again
				if got := sum() == digest([]byte(text)); got != c.writes || sum() == "" {
					t.Errorf("version 0.3 may write %s: %t", text, got)
				}
				before, err := os.Stat(record)
				r.must(err)
				r.render(Options{})
				if after, err := os.Stat(record); err != nil || !os.SameFile(before, after) || !after.ModTime().Equal(before.ModTime()) {
					t.Errorf("the receipts are written again: %v", err)
				}

				// Its refusal keeps only the fields that it knows. The next version has to find its way from them.
				r.must(os.WriteFile(record, encode(old), 0o600))
				r.render(Options{})
				if got := sum() == digest([]byte(text)); got != c.writes || r.read(rel) != text {
					t.Errorf("after the way back, it may write %s: %t", r.read(rel), got)
				}
				r.clean()
				if raw, err := os.ReadFile(path); !c.writes && (err != nil || strings.Contains(string(raw), "Bearer")) && rel != metadata {
					t.Errorf("after the clean: %s %v", raw, err)
				}
			})
		}
	}
}
