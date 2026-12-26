package renderer

import (
	"encoding/json"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/brandonwie/mcpscope/internal/manifest"
)

// This file uses only what version 0.3 had too, so that it can run against the old code and
// show which rules that broke.

const agyConfig = pluginDir + "/mcp_config.json"

// sharedRepo is a connected repository with one server through MCPScope.
type sharedRepo struct {
	t               *testing.T
	dir, home       string
	m               *manifest.Manifest
	opts            Options
	configs         []string // the files with servers, below dir
	postgres, extra string   // servers of the owner
}

func newSharedRepo(t *testing.T) *sharedRepo {
	t.Helper()
	home := t.TempDir()
	home, _ = filepath.EvalSymlinks(home)
	for _, v := range []string{"HOME", "CLAUDE_CONFIG_DIR"} {
		t.Setenv(v, home)
	}
	t.Setenv("MCPSCOPE_STATE_DIR", filepath.Join(home, "state"))
	t.Setenv("CODEX_HOME", "")
	r := &sharedRepo{t: t, home: home, dir: filepath.Join(home, "web-app"), opts: Options{EnsureExclude: true},
		configs:  []string{".mcp.json", ".codex/config.toml", agyConfig, ".opencode/opencode.json"},
		postgres: `{ "command": "postgres-local", "args": ["--port", "5432"] }`,
		extra:    `{"command": "playwright"}`,
	}
	if err := os.MkdirAll(r.dir, 0o755); err != nil {
		t.Fatal(err)
	}
	initGitRepo(t, r.dir)
	r.m = &manifest.Manifest{
		SchemaVersion: manifest.SchemaVersion, Broker: manifest.DefaultBroker(),
		Servers: map[string]manifest.ServerConfig{"notion": {Transport: "http", URL: "https://mcp.notion.com/mcp", BrokerID: "notion", AuthTier: "broker"}},
		Repos: map[string]manifest.RepoConfig{"web-app": {Path: "$HOME/web-app", Vendors: []string{"claude", "codex", "agy", "opencode"},
			Servers: map[string]manifest.ServerToggle{"notion": {Enabled: true}}}},
	}
	return r
}

func (r *sharedRepo) write(rel, text string) {
	r.t.Helper()
	path := filepath.Join(r.dir, rel)
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		r.t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(text), 0o644); err != nil {
		r.t.Fatal(err)
	}
}

func (r *sharedRepo) read(rel string) string {
	r.t.Helper()
	raw, err := os.ReadFile(filepath.Join(r.dir, rel))
	if err != nil {
		r.t.Fatal(err)
	}
	return string(raw)
}

func (r *sharedRepo) render(o Options) *Report {
	r.t.Helper()
	o.EnsureExclude = true
	rep, err := Render(r.m, o)
	if err != nil || rep.Refused {
		r.t.Fatalf("%+v %v", rep, err)
	}
	return rep
}

func (r *sharedRepo) clean() *Report {
	r.t.Helper()
	rep, err := CleanRepo(r.m, "web-app")
	if err != nil || rep.Refused {
		r.t.Fatalf("%+v %v", rep, err)
	}
	return rep
}

// ownFiles writes a config of the owner for each agent and returns their text.
func (r *sharedRepo) ownFiles() map[string]string {
	r.t.Helper()
	files := map[string]string{
		".mcp.json":                "{\n\t\"$schema\": \"https://example.com/mcp.json\",\n\t\"mcpServers\": {\n\t\t\"postgres-local\": " + r.postgres + "\n\t},\n\t\"allow\": [1.50, \"<b>\"]\n}\n",
		".codex/config.toml":       "model = \"gpt\" # mine\n[mcp_servers.postgres-local]\ncommand = \"postgres-local\"\n",
		agyConfig:                  `{"mcpServers":{"postgres-local":` + r.postgres + `},"note":"mine"}`,
		pluginDir + "/plugin.json": `{"name":"mcpscope-repo","description":"MCPScope managed per-repo MCP plugin"}`,
		".opencode/opencode.json":  "{\n    \"theme\": \"mine\",\n    \"mcp\": {\"timeout\": 5}\n}",
	}
	for rel, text := range files {
		r.write(rel, text)
	}
	return files
}

// While somebody merges two files by hand, a name can be there twice. The last one counts for the
// agents, and only that one is from MCPScope. The same is true for the group around it, and for the comment.
func TestCleanLeavesADraftWithTheSameName(t *testing.T) {
	for ours, draft := range map[string]string{
		`"notion": {`:     `"notion": {"command": "my-draft"}, `,
		`"mcpServers": {`: `"mcpServers": {"figma": {"command": "my-draft"}}, `,
		`"_comment": "`:   `"_comment": "my-draft", `,
	} {
		r := newSharedRepo(t)
		r.write(".mcp.json", "{\n  \"inputs\": []\n}\n")
		r.render(Options{})
		text := r.read(".mcp.json")
		if strings.Count(text, ours) != 1 {
			t.Fatal(text)
		}
		r.write(".mcp.json", strings.Replace(text, ours, draft+ours, 1))
		r.clean()
		if text := r.read(".mcp.json"); !strings.Contains(text, strings.TrimSuffix(draft, ", ")) || strings.Contains(text, "mcpscope") {
			t.Errorf("after the clean:\n%s", text)
		}
	}
}

// Their owner has to say which one of two entries counts for him. A takeover replaced the last one, and the other one stayed
// behind it. Where MCPScope does not need the name, it leaves both alone.
func TestAnEntryThatIsThereTwiceIsNotTaken(t *testing.T) {
	const twice = `"NAME": {"command": "my-own"}, "NAME": {"url": "https://mcp.notion.com/mcp"}`
	for rel, text := range map[string]string{
		".mcp.json":               `{"mcpServers": {` + twice + `}}`,
		agyConfig:                 `{"mcpServers": {` + twice + `}}`,
		".opencode/opencode.json": `{"mcp": {"servers": {` + twice + `}}}`,
	} {
		r := newSharedRepo(t)
		needed := strings.ReplaceAll(text, "NAME", "notion")
		r.write(rel, needed)
		for _, o := range []Options{r.opts, {Takeover: true}} {
			rep, err := Render(r.m, o)
			if a := r.about(rep, rel); err != nil || !rep.Refused || a.Status != "refused_foreign" || a.Repair != "" || a.Detail != "the file has the entry notion twice, and MCPScope does not know which one counts for you. Delete the other one" {
				t.Errorf("%+v %v", a, err)
			}
			if got := r.read(rel); got != needed {
				t.Errorf("%s changed: %s", rel, got)
			}
		}
		other := strings.ReplaceAll(text, "NAME", "playwright")
		r.write(rel, other)
		r.render(Options{Takeover: true})
		if got := r.read(rel); strings.Count(got, `"playwright"`) != 2 || !strings.Contains(got, "/s/notion") {
			t.Errorf("%s does not have all: %s", rel, got)
		}
		if r.clean(); r.read(rel) != other {
			t.Errorf("after the clean: %s", r.read(rel))
		}
	}
}

// T1: taking MCPScope out of a repository deleted .mcp.json and the Antigravity config with
// the owner's servers in them.
func TestCleanLeavesTheOwnersFilesAsTheyWere(t *testing.T) {
	r := newSharedRepo(t)
	wt := filepath.Join(r.home, "web-app-fix")
	runGit(t, r.dir, "worktree", "add", "-b", "fix", wt)
	files := r.ownFiles()
	if err := os.WriteFile(filepath.Join(wt, ".mcp.json"), []byte(files[".mcp.json"]), 0o644); err != nil {
		t.Fatal(err)
	}
	exclude := r.read(".git/info/exclude")

	r.render(Options{Takeover: true})
	for _, rel := range r.configs {
		if text := r.read(rel); !strings.Contains(text, "/mcp/r/web-app/s/notion") {
			t.Fatalf("%s has no server from MCPScope: %s", rel, text)
		}
	}
	r.clean()
	for _, rel := range r.configs {
		if text := r.read(rel); text != files[rel] {
			t.Errorf("%s is not as it was before:\n%s\nwant\n%s", rel, text, files[rel])
		}
	}
	if raw, err := os.ReadFile(filepath.Join(wt, ".mcp.json")); err != nil || string(raw) != files[".mcp.json"] {
		t.Errorf("the worktree is not as it was before: %s %v", raw, err)
	}
	if text := r.read(".git/info/exclude"); text != exclude {
		t.Errorf("lines stayed in the exclude file: %q", text)
	}
}

// When nothing is left, a file that MCPScope made goes away, and one of the owner stays. Before, his Codex config went away,
// and then a restore could not tell that he had taken a server out of it himself.
func TestCleanRemovesOnlyFilesThatMCPScopeMade(t *testing.T) {
	r := newSharedRepo(t)
	r.render(Options{})
	r.clean()
	for _, rel := range r.configs {
		if _, err := os.Stat(filepath.Join(r.dir, rel)); !os.IsNotExist(err) {
			t.Errorf("%s stays: %v", rel, err)
		}
	}
	const server = `"notion": {"url": "https://mcp.notion.com/mcp"}`
	for rel, text := range map[string][2]string{
		".mcp.json":               {`{"mcpServers": {` + server + `}}`, `{"mcpServers": {}}`},
		".codex/config.toml":      {"[mcp_servers.notion]\nurl = \"https://mcp.notion.com/mcp\"\n", ""},
		agyConfig:                 {`{"mcpServers": {` + server + `}}`, `{"mcpServers": {}}`},
		".opencode/opencode.json": {`{"mcp": {"servers": {` + server + `}}}`, `{"mcp": {"servers": {}}}`},
	} {
		r.write(rel, text[0])
		r.render(Options{Takeover: true})
		if r.clean(); r.read(rel) != text[1] {
			t.Errorf("%s is %q, want %q", rel, r.read(rel), text[1])
		}
	}
}

// T1 and T2: servers that the owner adds later, in files that MCPScope made, are the owner's.
func TestServersAddedByHandStay(t *testing.T) {
	r := newSharedRepo(t)
	r.render(Options{})
	r.write(".codex/config.toml", r.read(".codex/config.toml")+"[mcp_servers.playwright]\ncommand = \"playwright\"\n")
	for _, rel := range []string{".mcp.json", agyConfig, ".opencode/opencode.json"} {
		r.write(rel, strings.Replace(r.read(rel), `"notion": {`, `"playwright": `+r.extra+`, "notion": {`, 1))
	}
	stays := func(when string) {
		t.Helper()
		for _, rel := range r.configs {
			if !strings.Contains(r.read(rel), "playwright") {
				t.Errorf("%s: %s lost the owner's server", when, rel)
			}
		}
	}
	if rep, err := Render(r.m, r.opts); err != nil || rep.Refused || rep.Drifted {
		t.Errorf("a server beside MCPScope's own is in its way: %+v %v", rep, err)
	}
	stays("rewriting the config files")
	r.render(Options{Takeover: true})
	stays("connecting again")

	rep := r.clean()
	stays("taking MCPScope out")
	for _, rel := range r.configs {
		if text := r.read(rel); strings.Contains(text, "/mcp/r/") || strings.Contains(text, "mcpscope-generated") {
			t.Errorf("%s still has something of MCPScope: %s\n%+v", rel, text, rep.Actions)
		}
	}
}

// T3: connecting dropped every key of .mcp.json except the servers.
func TestTakeoverKeepsTheRestOfTheFile(t *testing.T) {
	r := newSharedRepo(t)
	before := "{\n   \"zebra\": {\"b\": 1, \"a\": 12345678901234567890},\n   \"mcpServers\": {\n      \"notion\": {\"url\": \"https://mcp.notion.com/mcp\"},\n      \"postgres-local\": " + r.postgres + "\n   },\n   \"allow\": [ \"a&b\" ]\n}\n"
	r.write(".mcp.json", before)
	r.render(Options{Takeover: true})
	after := r.read(".mcp.json")
	for _, part := range []string{
		"   \"zebra\": {\"b\": 1, \"a\": 12345678901234567890},\n   \"mcpServers\": {\n      \"notion\": {",
		"      \"postgres-local\": " + r.postgres,
		"\n   },\n   \"allow\": [ \"a&b\" ]\n}\n",
	} {
		if !strings.Contains(after, part) {
			t.Errorf("the rest of the file changed:\n%s\nwas\n%s", after, before)
		}
	}
	if strings.Contains(after, "mcp.notion.com") || !strings.Contains(after, "/mcp/r/web-app/s/notion") {
		t.Errorf("notion does not go through MCPScope:\n%s", after)
	}
}

// A takeover replaces only what MCPScope answers for. An own sign-in server, and one that is
// kept from an agent, would be gone for that agent otherwise.
func TestTakeoverKeepsServersThatMCPScopeDoesNotServe(t *testing.T) {
	r := newSharedRepo(t)
	r.m.Servers["github"] = manifest.ServerConfig{Transport: "http", URL: "https://api.githubcopilot.com/mcp", AuthTier: "vendor_managed"}
	r.m.Servers["figma"] = manifest.ServerConfig{Transport: "http", URL: "https://mcp.figma.com/mcp", BrokerID: "figma", AuthTier: "broker", Vendors: []string{"codex"}}
	for _, name := range []string{"github", "figma"} {
		r.m.Repos["web-app"].Servers[name] = manifest.ServerToggle{Enabled: true}
	}
	r.write(".mcp.json", `{"mcpServers":{"github":{"url":"https://api.githubcopilot.com/mcp"},"figma":{"url":"https://mcp.figma.com/mcp"}}}`)
	r.render(Options{Takeover: true})
	for _, url := range []string{"https://api.githubcopilot.com/mcp", "https://mcp.figma.com/mcp"} {
		if !strings.Contains(r.read(".mcp.json"), url) {
			t.Errorf("Claude Code lost %s: %s", url, r.read(".mcp.json"))
		}
	}
}

// Files and receipts as version 0.3 left them.
func TestCleanUnderstandsFilesOfVersion03(t *testing.T) {
	for _, tc := range []struct {
		name   string
		change func(text string) string // what the owner did after 0.3 wrote the file
		gone   bool                     // without a receipt
		want   []string
	}{
		{"unchanged", func(s string) string { return s }, false, []string{"postgres-local"}},
		{"with a server added by hand", func(s string) string {
			return strings.Replace(s, `"mcpServers": {`, `"mcpServers": {"playwright": {"command": "playwright"},`, 1)
		}, false, []string{"playwright", "postgres-local"}},
		{"without its receipt", func(s string) string { return s }, true, []string{"postgres-local"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := newSharedRepo(t)
			r.m.Servers["sentry"] = manifest.ServerConfig{Transport: "stdio", StdioMode: "direct", Command: "sentry"}
			r.m.Repos["web-app"].Servers["sentry"] = manifest.ServerToggle{Enabled: true}
			own := map[string]any{"postgres-local": map[string]any{"command": "postgres-local"}}
			entry := func(path string) map[string]any {
				return map[string]any{"type": "http", "url": "http://127.0.0.1:8787/mcp/r/web-app" + path, "headers": map[string]string{"Authorization": "Bearer x"}}
			}
			raw := encode(map[string]any{"_comment": "mcpscope-generated: managed by MCPScope", "mcpServers": map[string]any{
				"mcpscope": entry("/gateway"), "notion": entry("/s/notion"), "postgres-local": own["postgres-local"],
				"sentry": map[string]any{"command": "sentry", "args": []string{}},
			}})
			path := filepath.Join(r.dir, ".mcp.json")
			receipts := filepath.Join(manifest.ReceiptsDir(filepath.Join(r.home, "state")), "web-app.json")
			if !tc.gone {
				if err := atomicWriteFile(receipts, encode(map[string]any{path: map[string]any{
					"path": path, "vendor": "claude", "sha256": digest(raw), "managed_marker": "mcpscope-generated", "preimage_sha256": "1", "passthrough": own,
				}}), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			r.write(".mcp.json", tc.change(string(raw)))
			r.clean()
			var doc struct {
				Servers map[string]any `json:"mcpServers"`
			}
			if err := json.Unmarshal([]byte(r.read(".mcp.json")), &doc); err != nil {
				t.Fatal(err)
			}
			if got := slices.Sorted(maps.Keys(doc.Servers)); strings.Join(got, " ") != strings.Join(tc.want, " ") {
				t.Errorf("servers left: %v, want %v\n%s", got, tc.want, r.read(".mcp.json"))
			}
		})
	}
}

// Owners add their tables at the end of a file, behind those of MCPScope. That is no reason to
// write the file again, or to call it out of date.
func TestATableBehindOursStaysWhereItIs(t *testing.T) {
	r := newSharedRepo(t)
	r.render(Options{})
	file := ".codex/config.toml"
	r.write(file, r.read(file)+"\n# mine\n[mcp_servers.postgres-local]\ncommand = \"postgres-local\"\n")
	mine := r.read(file)
	if rep := r.render(Options{CheckOnly: true}); rep.Drifted {
		t.Errorf("out of date: %+v", rep.Actions)
	}
	r.render(Options{})
	if got := r.read(file); got != mine {
		t.Errorf("the file was written again\n got  %s\n want %s", got, mine)
	}
	// With another change it is written, and the table stays too.
	r.m.Servers["linear"] = manifest.ServerConfig{Transport: "http", URL: "https://mcp.linear.app/mcp", BrokerID: "linear", AuthTier: "broker"}
	r.m.Repos["web-app"].Servers["linear"] = manifest.ServerToggle{Enabled: true}
	r.render(Options{})
	for _, want := range []string{"/s/linear", "/s/notion", "[mcp_servers.postgres-local]\ncommand = \"postgres-local\"\n", "# mine\n"} {
		if got := r.read(file); !strings.Contains(got, want) {
			t.Errorf("no %q in %s", want, got)
		}
	}
}

// Codex does not start in a folder where a table says only that a server is off, unless its own
// settings have that server. So every table of MCPScope is a whole one.
func TestCodexGetsWholeTablesOnly(t *testing.T) {
	r := newSharedRepo(t)
	file, servers := ".codex/config.toml", r.m.Repos["web-app"].Servers
	postgres := manifest.ServerConfig{Transport: "stdio", StdioMode: "direct", Command: "postgres-mcp", Args: []string{"--port", "5432"}}
	r.m.Servers["postgres-local"], servers["postgres-local"] = postgres, manifest.ServerToggle{Enabled: true}
	r.render(Options{})
	servers["postgres-local"] = manifest.ServerToggle{}
	r.render(Options{})
	off := "[mcp_servers.postgres-local]\nenabled = false\ncommand = \"postgres-mcp\"\nargs = [\"--port\", \"5432\"]\n"
	if got := r.read(file); !strings.Contains(got, off) {
		t.Errorf("a command that is off\n got  %s\n want %s", got, off)
	}
	// Servers that are for other agents now have none.
	for _, name := range []string{"notion", "postgres-local"} {
		srv := r.m.Servers[name]
		srv.Vendors = []string{"claude"}
		r.m.Servers[name] = srv
	}
	r.render(Options{})
	if got := r.read(file); strings.Contains(got, "[mcp_servers.notion]") || strings.Contains(got, "[mcp_servers.postgres-local]") {
		t.Errorf("servers that are not for Codex:\n%s", got)
	}
}

// Codex reads its own settings too. So a command that is off in a repository has a table in every file
// there, also when it was never on. A table of the owner with this name stays.
func TestACommandThatIsOffIsOffInEveryFileOfCodex(t *testing.T) {
	r := newSharedRepo(t)
	r.m.Servers["postgres-local"] = manifest.ServerConfig{Transport: "stdio", StdioMode: "direct", Command: "postgres-mcp"}
	r.m.Repos["web-app"].Servers["postgres-local"] = manifest.ServerToggle{}
	r.render(Options{})
	runGit(t, r.dir, "worktree", "add", "-b", "fix", filepath.Join(r.home, "web-app-fix"))
	r.render(Options{})
	files := []string{".codex/config.toml", "../web-app-fix/.codex/config.toml"}
	for _, file := range files {
		if got := r.read(file); !strings.Contains(got, "[mcp_servers.postgres-local]\nenabled = false\ncommand = \"postgres-mcp\"\n") {
			t.Errorf("%s does not turn it off:\n%s", file, got)
		}
	}
	if rep := r.render(Options{CheckOnly: true}); rep.Drifted {
		t.Errorf("out of date: %+v", rep.Actions)
	}
	r.clean()
	for _, file := range files {
		if _, err := os.Stat(filepath.Join(r.dir, file)); !os.IsNotExist(err) {
			t.Errorf("%s is still there: %s", file, r.read(file))
		}
	}
	mine := "[mcp_servers.postgres-local]\ncommand = \"my-postgres\"\n"
	r.write(files[0], mine)
	r.render(Options{})
	if got := r.read(files[0]); !strings.Contains(got, mine) || strings.Contains(got, "enabled = false") {
		t.Errorf("the table of the owner changed:\n%s", got)
	}
}

// A linked worktree that is connected as a repository of its own keeps its own entries.
func TestAWorktreeConnectedOnItsOwnBelongsToItself(t *testing.T) {
	r := newSharedRepo(t)
	wt := filepath.Join(r.home, "web-app-fix")
	runGit(t, r.dir, "worktree", "add", "-b", "fix", wt)
	fix := r.m.Repos["web-app"]
	fix.Path, fix.Worktrees = "$HOME/web-app-fix", "none"
	r.m.Repos["web-app-fix"] = fix
	r.render(Options{})
	r.render(Options{})
	text, err := os.ReadFile(filepath.Join(wt, ".mcp.json"))
	if err != nil || !strings.Contains(string(text), "/mcp/r/web-app-fix/s/notion") || strings.Contains(string(text), "/mcp/r/web-app/") {
		t.Fatalf("the worktree does not have its own entries: %s %v", text, err)
	}
	r.clean()
	delete(r.m.Repos, "web-app")
	if after, err := os.ReadFile(filepath.Join(wt, ".mcp.json")); err != nil || string(after) != string(text) {
		t.Errorf("cleaning the main folder changed the other repository: %s %v", after, err)
	}
	if !strings.Contains(r.read(".git/info/exclude"), "/.mcp.json\n") {
		t.Error("Git sees the config of the other repository now, with the access token in it")
	}
}

// Entries in Claude Code's own settings go away too when their worktree is already gone.
func TestCleanReachesSettingsOfAWorktreeThatIsGone(t *testing.T) {
	r := newSharedRepo(t)
	repo := r.m.Repos["web-app"]
	repo.Vendors, repo.ClaudeLocalFallback = []string{"claude"}, true
	r.m.Repos["web-app"] = repo
	r.write(".mcp.json", `{"mcpServers":{}}`)
	runGit(t, r.dir, "add", ".mcp.json")
	runGit(t, r.dir, "commit", "-m", "share")
	wt := filepath.Join(r.home, "web-app-fix")
	runGit(t, r.dir, "worktree", "add", "-b", "fix", wt)
	settings := filepath.Join(r.home, ".claude.json")
	before := "{\n  \"numStartups\": 7,\n  \"projects\": {\n    \"" + r.dir + "\": {\n      \"history\": []\n    }\n  }\n}\n"
	if err := os.WriteFile(settings, []byte(before), 0o600); err != nil {
		t.Fatal(err)
	}
	r.render(Options{})
	if raw, _ := os.ReadFile(settings); strings.Count(string(raw), "/mcp/r/web-app/s/notion") != 2 {
		t.Fatalf("%s", raw)
	}
	runGit(t, r.dir, "worktree", "remove", "--force", wt)
	r.clean()
	if raw, _ := os.ReadFile(settings); string(raw) != before {
		t.Errorf("not as it was before:\n%s\nwant\n%s", raw, before)
	}
}
