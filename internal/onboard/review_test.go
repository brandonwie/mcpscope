package onboard

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/brandonwie/mcpscope/internal/manifest"
)

// newOptions makes a home folder with the given agent settings and a settings file with servers.
func newOptions(t *testing.T, files map[string]string, servers map[string]manifest.ServerConfig) Options {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	state := filepath.Join(home, ".mcpscope")
	o := Options{HomeDir: home, AppSupportDir: filepath.Join(home, "apps"), ManifestPath: filepath.Join(state, "manifest.json"), StateDir: state}
	for rel, body := range files {
		path := filepath.Join(home, rel)
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	save(t, o, &manifest.Manifest{SchemaVersion: manifest.SchemaVersion, Broker: manifest.DefaultBroker(), Servers: servers})
	return o
}

func save(t *testing.T, o Options, m *manifest.Manifest) {
	t.Helper()
	if err := manifest.Save(o.ManifestPath, m); err != nil {
		t.Fatal(err)
	}
}

func remote(url string) manifest.ServerConfig {
	return manifest.ServerConfig{Transport: "http", URL: url, AuthTier: "broker"}
}

// Between a review and its import, people use switches, and agents open folders. Only a change of
// something that the import touches may ask them to review again.
func TestPlanSurvivesUnrelatedChanges(t *testing.T) {
	const notion = `"notion":{"type":"http","url":"https://mcp.notion.com/mcp"}`
	for name, tc := range map[string]struct {
		change func(t *testing.T, o Options, m *manifest.Manifest)
		stale  bool
	}{
		"nothing": {func(*testing.T, Options, *manifest.Manifest) {}, false},
		"a switch": {func(t *testing.T, o Options, m *manifest.Manifest) {
			m.Repos["web-app"].Servers["linear"] = manifest.ServerToggle{Enabled: false}
			save(t, o, m)
		}, false},
		"another server": {func(t *testing.T, o Options, m *manifest.Manifest) {
			m.Servers["sentry"] = remote("https://mcp.sentry.dev/mcp")
			save(t, o, m)
		}, false},
		"a folder that Claude Code opened": {func(t *testing.T, o Options, m *manifest.Manifest) {
			write(t, filepath.Join(o.HomeDir, ".claude.json"), `{"mcpServers":{`+notion+`},"projects":{"/srv/api-server":{"mcpServers":{"figma":{"command":"figma-mcp"}}}}}`)
		}, false},
		"the same server": {func(t *testing.T, o Options, m *manifest.Manifest) {
			m.Servers["notion-work"] = remote("https://mcp.notion.com/mcp")
			save(t, o, m)
		}, true},
		"the same name": {func(t *testing.T, o Options, m *manifest.Manifest) {
			m.Servers["notion"] = remote("https://notion.example.com/mcp")
			save(t, o, m)
		}, true},
	} {
		t.Run(name, func(t *testing.T) {
			o := newOptions(t, map[string]string{".claude.json": `{"mcpServers":{` + notion + `}}`}, map[string]manifest.ServerConfig{"linear": remote("https://mcp.linear.app/mcp")})
			m, err := manifest.Load(o.ManifestPath)
			if err != nil {
				t.Fatal(err)
			}
			m.Repos["web-app"] = manifest.RepoConfig{Path: "/srv/web-app", Vendors: []string{"claude"}, Servers: map[string]manifest.ServerToggle{"linear": {Enabled: true}}}
			save(t, o, m)
			plan, err := Scan(o)
			if err != nil {
				t.Fatal(err)
			}
			tc.change(t, o, m)
			r, err := Apply(ApplyOptions{Options: o, PlanSHA: plan.PlanSHA256})
			if tc.stale {
				if err == nil || !strings.Contains(err.Error(), "plan SHA mismatch") {
					t.Fatalf("the plan is stale, but the import ended with %v", err)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			after, err := manifest.Load(o.ManifestPath)
			if err != nil {
				t.Fatal(err)
			}
			if after.Servers["notion"].URL == "" || len(after.Servers) != len(m.Servers)+1 || after.Repos["web-app"].Servers["linear"] != m.Repos["web-app"].Servers["linear"] {
				t.Errorf("the import lost a change: %+v", after)
			}
			// The Mac app cannot read null where it expects a list.
			if raw, _ := json.Marshal(r); strings.Contains(string(raw), "null") {
				t.Errorf("the report has a list that is null: %s", raw)
			}
		})
	}
}

func write(t *testing.T, path, body string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
}

// A broken settings file must not hide healthy candidates from the other agents.
// Its contents can change the review, even when it still cannot be parsed.
func TestReviewSkipsDamagedSettingsAndKeepsHealthyServers(t *testing.T) {
	o := newOptions(t, map[string]string{
		".claude.json":       `{"mcpServers":{"notes":{"type":"http","url":"https://notes.example/mcp"}}}`,
		".codex/config.toml": "[mcp_servers.unfinished",
		".cursor/mcp.json":   "",
	}, nil)
	large := filepath.Join(o.HomeDir, ".cursor", "mcp.json")
	if err := os.Truncate(large, maxGlobalConfigBytes+1); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(o.AppSupportDir, "Code", "User", "mcp.json"), 0o700); err != nil {
		t.Fatal(err)
	}
	scan := func() string {
		t.Helper()
		plan, err := Scan(o)
		if err != nil {
			t.Fatal(err)
		}
		if len(plan.Candidates) != 1 || plan.Candidates[0].ID != "notes" || !plan.Candidates[0].Importable {
			t.Fatalf("the valid server did not survive: %+v", plan.Candidates)
		}
		for _, reason := range []string{"has a mistake", "larger than 4 MB", "not a normal file"} {
			if !strings.Contains(strings.Join(plan.Warnings, "\n"), reason) {
				t.Fatalf("no warning for %q: %v", reason, plan.Warnings)
			}
		}
		return plan.PlanSHA256
	}
	before := scan()
	write(t, filepath.Join(o.HomeDir, ".codex", "config.toml"), "[mcp_servers.changed")
	if before == scan() {
		t.Fatal("a changed file that still cannot be read kept the old plan")
	}
}

// A line without a reason looks broken, and a new name surprises people later.
func TestEveryCandidateHasAReasonAndAFinalName(t *testing.T) {
	o := newOptions(t, map[string]string{
		".claude.json": `{"mcpServers":{
			"linear":{"type":"http","url":"https://mcp.linear.app/mcp"},
			"notion":{"type":"http","url":"https://mcp.notion.com/mcp"},
			"Notion Work":{"type":"http","url":"https://work.example.com/mcp"},
			"figma":{"type":"http","url":"https://mcp.figma.com/mcp","headers":{"X-Figma-Token":"hunter2horse"}},
			"github":{"type":"http","url":"https://api.githubcopilot.com/mcp/"},
			"github-work":{"type":"http","url":"https://github.example.com/mcp","headers":{"Authorization":"op://work/github/key"}},
			"sentry":{"command":"sentry-mcp","args":["--token","hunter2horse"]},
			"figma-local":{"args":["x"]},
			"postgres-local":{"command":"/Users/alice/bin/postgres-mcp"},
			"playwright":{"type":"http","url":"https://playwright.example.com/mcp","headers":{"X-Region":"eu"}},
			"docs":{"type":"http","url":"https://docs.example.com/mcp","headers":{"X-Workspace":"/Users/alice/work"}},
			"docs-twice":{"type":"http","url":"https://twice.example.com/mcp","headers":{"X-Api-Key":"hunter2horse","X.Api.Key":"hunter2horse"}},
			"figma-key":{"type":"http","url":"https://figma.example.com/mcp?exaApiKey=hunter2horse"},
			"figma-plain":{"type":"http","url":"http://figma.example.com/mcp"},
			"figma-env":{"type":"http","url":"https://env.example.com/mcp","headers":{"Authorization":"Bearer ${FIGMA_TOKEN}"}},
			"figma-default":{"type":"http","url":"https://default.example.com/mcp","headers":{"X-Region":"${REGION:-eu}"}},
			"figma-helper":{"type":"http","url":"https://helper.example.com/mcp","headersHelper":"/opt/bin/get-headers.sh"},
			"figma-host":{"type":"http","url":"https://${FIGMA_HOST}/mcp"},
			"sentry-env":{"command":"sentry-mcp","args":["--token","${SENTRY_TOKEN}"]},
			"sentry-json":{"command":"sentry-mcp","args":["--config","{\"apiKey\":\"hunter2horse\"}"]},
			"redis":{"command":"redis-mcp","args":["redis://:hunter2horse@localhost:6379/0"]}
		}}`,
		".codex/config.toml": `[mcp_servers.linear-env]
url = "https://linear.example.com/mcp"
bearer_token_env_var = "LINEAR_TOKEN" # from the shell
`,
		"apps/Code/User/mcp.json": `{"servers":{ // VS Code asks for the key
			"sentry-input":{"command":"sentry-mcp","args":["--token","${input:token}"]},
		}}`,
		".cursor/mcp.json": `{"mcpServers":{"playwright":{"type":"http","url":"https://playwright.example.com/mcp","headers":{"X-Region":"us"}}}}`,
	}, map[string]manifest.ServerConfig{"linear-work": remote("https://mcp.linear.app/mcp"), "notion": remote("https://notion.example.com/mcp")})
	plan, err := Scan(o)
	if err != nil {
		t.Fatal(err)
	}
	raw, err := json.Marshal(plan)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(raw), "hunter2horse") || strings.Contains(string(raw), "null") {
		t.Errorf("the plan shows a secret or null: %s", raw)
	}
	var doc struct{ Candidates []map[string]any }
	if err := json.Unmarshal(raw, &doc); err != nil {
		t.Fatal(err)
	}
	const elsewhere = "The agent takes the key for this server from somewhere else, so MCPScope leaves it alone."
	want := map[string][2]string{ // name in the agent: name in MCPScope, reason
		"linear":         {"linear-work", "Already in MCPScope, as linear-work."},
		"notion":         {"notion-2", "Ready to import. In MCPScope it is called notion-2."},
		"Notion Work":    {"notion-work", "Ready to import. In MCPScope it is called notion-work."},
		"figma":          {"figma", "This server needs its key. To import it, also store the keys (--vault-headers)."},
		"github":         {"github", "Each agent signs in to this server itself. MCPScope leaves it alone."},
		"github-work":    {"github-work", elsewhere},
		"sentry":         {"sentry", "The entry contains a key or password. MCPScope does not copy it."},
		"figma-local":    {"figma-local", "The entry has no command."},
		"postgres-local": {"postgres-local", "The entry has a name, a path or a value that MCPScope cannot store."},
		"playwright":     {"playwright", "Your agents use different keys or settings for this server. Make them the same first."},
		"docs":           {"docs", "The entry has a name, a path or a value that MCPScope cannot store."},
		"docs-twice":     {"docs-twice", "The entry has a name, a path or a value that MCPScope cannot store."}, // both keys would get the same name
		"figma-env":      {"figma-env", elsewhere},
		"figma-default":  {"figma-default", elsewhere},
		"figma-helper":   {"figma-helper", elsewhere},
		"sentry-env":     {"sentry-env", "Ready to import."},
		"sentry-json":    {"sentry-json", "The entry contains a key or password. MCPScope does not copy it."},
		"redis":          {"redis", "The entry contains a key or password. MCPScope does not copy it."},
		"linear-env":     {"linear-env", elsewhere},
		"sentry-input":   {"sentry-input", elsewhere},
	}
	for _, c := range doc.Candidates {
		name, _ := c["name"].(string)
		if got := [2]any{c["final_name"], c["reason"]}; got != [2]any{want[name][0], want[name][1]} || c["id"] != c["final_name"] {
			t.Errorf("%s: got %q, want %q", name, got, want[name])
		}
		delete(want, name)
	}
	if len(want) > 0 {
		t.Errorf("not in the plan: %v", want)
	}
	if all := strings.Join(plan.Warnings, "\n"); len(plan.Warnings) != 3 || !strings.Contains(all, "skipped figma-key in ~/.claude.json, because its address contains a key") ||
		!strings.Contains(all, "skipped figma-host in ~/.claude.json, because the agent fills in a part of its address") || !strings.Contains(all, "skipped figma-plain in ~/.claude.json, because MCPScope cannot use its address") {
		t.Errorf("the warnings do not name what is missing: %s", all)
	}
}

func TestAServerNameCannotRewriteAWarning(t *testing.T) {
	o := newOptions(t, map[string]string{".claude.json": `{"mcpServers":{"notion\u001b[2J":{"type":"http","url":"http://mcp.notion.com/mcp"}}}`}, map[string]manifest.ServerConfig{})
	plan, err := Scan(o)
	if err != nil {
		t.Fatal(err)
	}
	if len(plan.Warnings) != 1 || !strings.Contains(plan.Warnings[0], "notion") || strings.Contains(plan.Warnings[0], "\x1b") {
		t.Errorf("%q", plan.Warnings)
	}
}

// An import copies the address and the access of a server. What else an entry says stays behind.
func TestTheImportNamesTheSettingsThatItDoesNotCopy(t *testing.T) {
	o := newOptions(t, map[string]string{
		".codex/config.toml": "[mcp_servers.linear]\nurl = \"https://linear.example.com/mcp\"\nenabled_tools = [\"search\"]\n\n[mcp_servers.playwright]\ncommand = \"npx\"\nargs = [\"playwright-mcp\"]\ncwd = \"/srv\"\nstartup_timeout_sec = 20\n",
		".claude.json":       `{"mcpServers":{"notion":{"type":"http","url":"https://mcp.notion.com/mcp"}}}`,
	}, map[string]manifest.ServerConfig{})
	plan, err := Scan(o)
	if err != nil {
		t.Fatal(err)
	}
	want := []string{
		"MCPScope does not keep enabled_tools of linear in ~/.codex/config.toml.",
		"MCPScope does not keep cwd and startup_timeout_sec of playwright in ~/.codex/config.toml.",
	}
	if !slices.Equal(plan.Warnings, want) {
		t.Errorf("%q", plan.Warnings)
	}
}

func TestImportKeepsDifferentAccountsWithTheSameName(t *testing.T) {
	const first = `{"mcpServers":{"notion":{"url":"https://notion.example.org/mcp","headers":{"Authorization":"Bearer first-example"}}}}`
	const second = "[mcp_servers.notion]\nurl = \"https://notion.example.org/mcp\"\nhttp_headers = { Authorization = \"Bearer second-example\" }\n"
	o := newOptions(t, map[string]string{".claude.json": first, ".codex/config.toml": second}, nil)
	plan, err := Scan(o)
	if err != nil {
		t.Fatal(err)
	}
	raw, err := json.Marshal(plan)
	if err != nil || !strings.Contains(string(raw), "accounts") || strings.Contains(string(raw), "-example") {
		t.Fatal("the plan must explain the two accounts without either key")
	}
	rep, err := Apply(ApplyOptions{Options: o, PlanSHA: plan.PlanSHA256, VaultHeaders: true, PruneGlobal: true})
	if err != nil || len(rep.ImportedServers)+len(rep.PrunedGlobal) != 0 {
		t.Errorf("import must leave both accounts in place: %v, %+v", err, rep)
	}
}
