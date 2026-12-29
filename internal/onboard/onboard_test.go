package onboard

import (
	"bytes"
	"cmp"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/brandonwie/mcpscope/internal/manifest"
	"github.com/brandonwie/mcpscope/internal/migrate"
	"github.com/brandonwie/mcpscope/internal/oauth"
	"github.com/brandonwie/mcpscope/internal/renderer"
)

func TestInventorySkipsDisabledAGYPlugin(t *testing.T) {
	home := t.TempDir()
	dir := filepath.Join(home, ".gemini/config")
	if err := os.MkdirAll(filepath.Join(dir, "plugins", "inactive"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(t.TempDir(), filepath.Join(dir, "plugins", "active")); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"active", "inactive"} {
		folder := filepath.Join(dir, "plugins", name)
		if err := os.WriteFile(filepath.Join(folder, "mcp_config.json"), []byte(`{"mcpServers":{"`+name+`":{"command":"echo"}}}`), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(dir, "config.json"), []byte(`{"plugins":{"inactive":{"enabled":false}}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "plugins", ".DS_Store"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	plan, err := Scan(Options{HomeDir: home})
	if err != nil || len(plan.Warnings) != 0 || len(plan.SourcesScanned) != 1 || len(plan.Candidates) != 1 || plan.Candidates[0].Name != "active" {
		t.Fatalf("unexpected plugin inventory: %+v, %v", plan, err)
	}
}

func TestInventoryAndReversibleImport(t *testing.T) {
	home := t.TempDir()
	state := filepath.Join(home, "state")
	o := Options{HomeDir: home, AppSupportDir: filepath.Join(home, "apps"), ManifestPath: filepath.Join(state, "manifest.json"), StateDir: state}
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	read := func(path string) []byte { t.Helper(); b, err := os.ReadFile(path); must(err); return b }
	const key = "raw-private-value"
	files := map[string]string{
		".claude.json": `{"unrelated":123456789123456789,"projects":{"/never/visit":{"mcpServers":{"local":{"command":"echo"}}}},"mcpServers":{"docs":{"url":"https://example.com/mcp"},"private":{"url":"https://private.example/mcp","headers":{"X-Api-Key":"raw-private-value","X-Workspace":"org"}},"disabled":{"disabled":true,"command":"foo"},"already":{"url":"http://localhost:9999/mcp/r/app/s/docs"},"mcpscope":{"command":"bad"}}}`,
		".codex/config.toml": `model = "preserve"
[mcp_servers.alias]
url = "https://EXAMPLE.com:443/mcp/"
[mcp_servers.codexkey]
url = "https://codex.example/"
http_headers = { Authorization = "Bearer raw-private-value" }
[mcp_servers.cli]
command = "echo"
args = ["a", "b"]
[mcp_servers.cli.env]
LANG = "en"
`,
		".gemini/config/mcp_config.json":              `{"mcpServers":{"agy":{"serverUrl":"https://agy.example"}},"other":true}`,
		".gemini/antigravity/mcp_config.json":         `{"mcpServers":{"legacy":{"command":"legacy"}}}`,
		".gemini/config/plugins/test/mcp_config.json": `{"mcpServers":{"plugin":{"url":"https://plugin.example"}}}`,
		".cursor/mcp.json":                            `{"mcpServers":{"unsafe":{"command":"npx","args":["--api-key","raw-private-value"]}}}`,
		"apps/Code/User/mcp.json":                     `{"servers":{"vs":{"url":"https://vs.example"}}}`,
		"apps/Claude/claude_desktop_config.json":      `{"mcpServers":{"desktop":{"command":"echo","args":["a","b"],"env":{"LANG":"en"}}}}`,
	}
	write := func(path, raw string) {
		must(os.MkdirAll(filepath.Dir(path), 0700))
		must(os.WriteFile(path, []byte(raw), 0600))
	}
	for rel, raw := range files {
		write(filepath.Join(home, rel), raw)
	}
	must(manifest.Save(o.ManifestPath, &manifest.Manifest{SchemaVersion: 1, Broker: manifest.DefaultBroker()}))
	before := read(o.ManifestPath)
	store, err := oauth.NewStore(state)
	must(err)
	must(store.Put(oauth.TokenRecord{ServerID: "old", UpstreamURL: "https://old.example", AccessToken: "preserve"}))
	vault := filepath.Join(manifest.VaultDir(state), "tokens.enc")
	encrypted := read(vault)
	p, err := Scan(o)
	must(err)
	out, err := json.Marshal(p)
	must(err)
	if bytes.Contains(out, []byte(key)) || len(p.SourcesScanned) != 8 || len(p.ProjectHints) != 1 || len(p.Warnings) != 1 || len(p.Candidates) != 9 {
		t.Fatalf("unexpected plan %s", out)
	}
	byID := map[string]Candidate{}
	for _, c := range p.Candidates {
		byID[c.ID] = c
	}
	if len(byID["docs"].Sources) != 2 || len(byID["cli"].Sources) != 2 || !byID["private"].VaultImportable || !byID["unsafe"].HasInlineSecrets || byID["unsafe"].Importable {
		t.Fatal("incorrect grouping or classification")
	}
	opts := ApplyOptions{Options: o, PlanSHA: p.PlanSHA256, PruneGlobal: true, DryRun: true}
	dry, err := Apply(opts)
	must(err)
	if len(dry.VaultedServers) != 0 || !bytes.Equal(read(o.ManifestPath), before) {
		t.Fatal("dry run mutated catalog")
	}
	opts.DryRun = false
	opts.VaultHeaders = true
	claude := filepath.Join(home, ".claude.json")
	write(claude, strings.ReplaceAll(files[".claude.json"], key, "changed"))
	if _, err := Apply(opts); err == nil {
		t.Fatal("missed secret-only drift")
	}
	write(claude, files[".claude.json"])
	r, err := Apply(opts)
	must(err)
	result, err := json.Marshal(r)
	must(err)
	if len(r.VaultedServers) != 2 || len(r.PrunedGlobal) != 4 || bytes.Contains(result, []byte(key)) || bytes.Contains(read(o.ManifestPath), []byte(key)) || bytes.Contains(read(vault), []byte(key)) {
		t.Fatal("incorrect apply result or secret exposure")
	}
	m, err := manifest.Load(o.ManifestPath)
	must(err)
	srv := m.Servers["private"]
	if v, ok := store.GetHeader(srv.Headers["X-Api-Key"], srv.URL); !ok || v != key || srv.Headers["X-Workspace"] != "org" {
		t.Fatal("missing vaulted credential")
	}
	if bytes.Contains(read(claude), []byte(key)) || !bytes.Contains(read(claude), []byte("123456789123456789")) || !bytes.Contains(read(claude), []byte("projects")) {
		t.Fatal("unsafe JSON pruning")
	}
	codex := string(read(filepath.Join(home, ".codex/config.toml")))
	if strings.Contains(codex, "alias") || strings.Contains(codex, key) || !strings.Contains(codex, "cli.env") {
		t.Fatal("unsafe TOML pruning")
	}
	_, err = migrate.Restore(state, r.BackupID)
	must(err)
	for rel, raw := range files {
		if string(read(filepath.Join(home, rel))) != raw {
			t.Error("restore failed", rel)
		}
	}
	if !bytes.Equal(read(o.ManifestPath), before) || !bytes.Equal(read(vault), encrypted) || store.HasAllVaultedHeaders(srv) {
		t.Fatal("manifest or vault restore failed")
	}
}

func TestRollbackRestoresAbsentDestinationsAndSymlink(t *testing.T) {
	home := t.TempDir()
	path := filepath.Join(home, "manifest.json")
	vault := filepath.Join(manifest.VaultDir(home), "tokens.enc")
	original := filepath.Join(home, "config")
	link := filepath.Join(home, ".claude.json")
	if err := os.Symlink(original, link); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(original, []byte("before"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(vault), 0700); err != nil {
		t.Fatal(err)
	}
	failure := errors.New("simulated write failure")
	after := &manifest.Manifest{SchemaVersion: manifest.SchemaVersion, Broker: manifest.DefaultBroker()}
	_, err := migrate.OnboardTransaction(home, path, vault, "sha", after, []string{link}, func() error { return nil }, func(opts renderer.Options) error {
		return cmp.Or(
			manifest.Save(path, after),
			os.WriteFile(vault, []byte("changed"), 0600),
			migrate.WriteGlobalConfigVerified(opts, link, "", 0, []byte("before"), []byte("changed")),
			failure,
		)
	})
	if !errors.Is(err, failure) {
		t.Fatal("write failure lost", err)
	}
	for _, dest := range []string{path, vault} {
		if _, err := os.Stat(dest); !errors.Is(err, os.ErrNotExist) {
			t.Error("failed to restore absent destination", dest)
		}
	}
	if target, err := os.Readlink(link); err != nil || target != original {
		t.Fatal("lost symlink")
	}
	if raw, err := os.ReadFile(original); err != nil || string(raw) != "before" {
		t.Fatal("lost referent")
	}
}

func TestPhase4ReviewRegressions(t *testing.T) {
	home := t.TempDir()
	state := filepath.Join(home, "state")
	o := Options{HomeDir: home, AppSupportDir: filepath.Join(home, "apps"), ManifestPath: filepath.Join(state, "manifest.json"), StateDir: state}
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	write := func(rel, raw string) {
		p := filepath.Join(home, rel)
		must(os.MkdirAll(filepath.Dir(p), 0700))
		must(os.WriteFile(p, []byte(raw), 0600))
	}

	// 1. P0 custom API-key header names (Ocp-Apim-Subscription-Key, X-Auth-Key) MUST NOT leak into manifest.json,
	//    multi-account vaulted_header servers + distinct stdio env secret refs MUST NOT collide,
	//    Codex multiline strings + array trailing comments + [projects."..."] hints MUST parse,
	//    embedded $HOME paths MUST contract, and mcpServers:null + &/< HTML chars MUST prune cleanly!
	write(".claude.json", `{
  "note": "a & b < c",
  "mcpServers": null,
  "servers": {
    "azure": {"url": "https://azure.example/mcp", "headers": {"Ocp-Apim-Subscription-Key": "azure-secret-9999"}},
    "linear-work": {"url": "https://mcp.linear.app/mcp", "headers": {"X-Auth-Key": "work-key-1111"}},
    "pg-prod": {"command": "uvx", "args": ["pg-mcp", "--cfg=`+home+`/prod.toml"], "env": {"DSN": "secret:/prod/db"}},
    "forbid": {"url": "https://forbid.example/mcp", "headers": {"Host": "evil.example"}}
  }
}`)
	write(".codex/config.toml", `
[projects."/work/my-repo"]
trust_level = "trusted"

[mcp_servers.linear-personal]
url = """
https://mcp.linear.app/mcp"""
http_headers = { "X-Auth-Key" = "personal-key-2222" }

[mcp_servers.pg-staging]
command = "uvx"
args = [
  "pg-mcp", # trailing inline comment
  "--cfg=`+home+`/prod.toml" # trailing comment without comma
]
[mcp_servers.pg-staging.env]
DSN = "secret:/staging/db"
`)

	plan, err := Scan(o)
	must(err)
	// Verify Codex project hint extracted
	foundCodexProj := false
	for _, h := range plan.ProjectHints {
		if h.Vendor == "codex" && h.RepoPath == "/work/my-repo" {
			foundCodexProj = true
		}
	}
	if !foundCodexProj {
		t.Fatalf("missing Codex [projects] hint: %+v", plan.ProjectHints)
	}
	byName := map[string]Candidate{}
	for _, c := range plan.Candidates {
		byName[c.Name] = c
	}
	for _, name := range []string{"azure", "linear-work", "linear-personal"} {
		c, ok := byName[name]
		if !ok || c.SuggestedAuthTier != "vaulted_header" || !c.VaultImportable || c.Importable {
			t.Fatalf("expected %s to fail closed as vaulted_header, got %+v", name, c)
		}
	}
	if _, forbiddenPresent := byName["forbid"]; forbiddenPresent {
		t.Fatal("forbidden Host header server must be skipped")
	}
	for _, name := range []string{"pg-prod", "pg-staging"} {
		c, ok := byName[name]
		if !ok || !c.Importable || c.SkipReason != "" {
			t.Fatalf("distinct stdio env ref server %s should be importable without collision: %+v", name, c)
		}
	}

	// Apply WITHOUT --vault-headers: azure/linear-work/linear-personal MUST be skipped (ZERO secret leak!).
	resNoVault, err := Apply(ApplyOptions{Options: o, PlanSHA: plan.PlanSHA256, VaultHeaders: false, DryRun: true})
	must(err)
	if len(resNoVault.VaultedServers) != 0 || len(resNoVault.ImportedServers) != 2 {
		t.Fatalf("expected only 2 stdio servers imported without --vault-headers, got %+v", resNoVault)
	}

	// Apply WITH --vault-headers + --prune-global: all 5 import cleanly, ZERO raw keys in manifest, &/< preserved!
	res, err := Apply(ApplyOptions{Options: o, PlanSHA: plan.PlanSHA256, VaultHeaders: true, PruneGlobal: true})
	must(err)
	if len(res.VaultedServers) != 3 || len(res.ImportedServers) != 5 {
		t.Fatalf("expected 3 vaulted + 5 total imported, got %+v", res)
	}
	manRaw, err := os.ReadFile(o.ManifestPath)
	must(err)
	for _, secret := range []string{"azure-secret-9999", "work-key-1111", "personal-key-2222"} {
		if bytes.Contains(manRaw, []byte(secret)) {
			t.Fatalf("P0 SECRET LEAK in manifest.json: %s", secret)
		}
	}
	claudeAfter, err := os.ReadFile(filepath.Join(home, ".claude.json"))
	must(err)
	if !bytes.Contains(claudeAfter, []byte(`"a & b < c"`)) {
		t.Fatalf("pruneJSON HTML-escaped unrelated fields: %s", string(claudeAfter))
	}
}

// The file belongs to the owner: the order of its fields and their form stay.
func TestPruningKeepsTheRestOfTheFile(t *testing.T) {
	const before = `{
	"zeta": {"big": 12345678901234567890, "b": 1,   "a": "x < y"},
	"mcpServers": {
		"notion": {"url": "https://mcp.example.com/notion"},
		"mine": {"command": "my-tool", "args": ["--a", "--b"]}
	},
	"alpha": [1, 2,3]
}
`
	want := strings.Replace(before, "\t\t\"notion\": {\"url\": \"https://mcp.example.com/notion\"},\n", "", 1)
	if after, _, err := pruneFile("claude.json", []byte(before), map[string]bool{"notion": true}); err != nil || string(after) != want {
		t.Errorf("%v\n%s", err, after)
	}
	if _, _, err := pruneFile("claude.json", []byte(before), map[string]bool{"linear": true}); err == nil {
		t.Error("a server that is not there")
	}
}

// A name can be in the file twice, such as after a merge by hand. Only its owner knows which one counts for him, and the
// import took both.
func TestPruningLeavesAServerThatIsThereTwice(t *testing.T) {
	const docs = `"docs":{"command":"my-docs"},"docs":{"url":"https://docs.example/mcp"}`
	o := newOptions(t, map[string]string{".claude.json": `{"mcpServers":{` + docs + `,"figma":{"url":"https://figma.example/mcp"}}}`}, map[string]manifest.ServerConfig{})
	claude := filepath.Join(o.HomeDir, ".claude.json")
	for _, pruned := range [][]string{{claude}, {}} { // the second time nothing is left to do
		r, err := Apply(ApplyOptions{Options: o, PruneGlobal: true})
		if err != nil {
			t.Fatal(err)
		}
		if text, err := os.ReadFile(claude); err != nil || string(text) != `{"mcpServers":{`+docs+`}}` {
			t.Errorf("%s %v", text, err)
		}
		says := "~/.claude.json: the file has the entry docs twice, and MCPScope does not know which one counts for you. Delete the other one. Until then they stay."
		if !slices.Equal(r.PrunedGlobal, pruned) || !slices.Equal(r.Warnings, []string{says}) {
			t.Errorf("%+v", r)
		}
	}
}

// Somebody can import first, and decide later that the old global entries go away.
func TestPruningAfterAnEarlierImport(t *testing.T) {
	home := t.TempDir()
	o := Options{HomeDir: home, AppSupportDir: filepath.Join(home, "apps"), ManifestPath: filepath.Join(home, "state", "manifest.json"), StateDir: filepath.Join(home, "state")}
	claude, codex := filepath.Join(home, ".claude.json"), filepath.Join(home, ".codex", "config.toml")
	read := func(path string) string { raw, _ := os.ReadFile(path); return string(raw) }
	write := func(path, text string) {
		t.Helper()
		if err := errors.Join(os.MkdirAll(filepath.Dir(path), 0o700), os.WriteFile(path, []byte(text), 0o600)); err != nil {
			t.Fatal(err)
		}
	}
	apply := func(prune bool) *ApplyResult {
		t.Helper()
		r, err := Apply(ApplyOptions{Options: o, VaultHeaders: !prune, PruneGlobal: prune})
		if err != nil {
			t.Fatal(err)
		}
		return r
	}
	const entries = `{"mcpServers":{"docs":{"url":"https://docs.example/mcp"},"figma":{"url":"https://figma.example/mcp","headers":{"X-Api-Key":"made-up-key-1"}},"mine":{"command":"my-tool"}}}`
	write(claude, entries)
	write(codex, "model = \"o3\"\n[mcp_servers.docs]\nurl = \"https://docs.example/mcp\"\n")
	if r := apply(false); len(r.ImportedServers) != 3 || read(claude) != entries {
		t.Fatalf("the first import: %+v", r)
	}

	write(claude, strings.Replace(entries, "made-up-key-1", "made-up-key-2", 1)) // MCPScope does not have this one
	r := apply(true)
	if text := read(claude) + read(codex); strings.Contains(text, "docs.example") || !strings.Contains(text, "made-up-key-2") || !strings.Contains(text, "my-tool") {
		t.Errorf("wrong entries went away: %s", text)
	}
	if len(r.PrunedGlobal) != 2 || len(r.Warnings) != 1 || !strings.Contains(r.Warnings[0], "figma stays") {
		t.Errorf("%+v", r)
	}

	write(claude, entries)
	if r := apply(true); len(r.Warnings) != 0 || read(claude) != `{"mcpServers":{"mine":{"command":"my-tool"}}}` || read(codex) != "model = \"o3\"\n" {
		t.Errorf("%+v, %s, %s", r, read(claude), read(codex))
	}
}

func TestPlanHashTracksOnlyMCPEntries(t *testing.T) {
	home := t.TempDir()
	o := Options{HomeDir: home, AppSupportDir: filepath.Join(home, "apps")}
	plan := func(claude, codex string) string {
		t.Helper()
		for rel, raw := range map[string]string{".claude.json": claude, ".codex/config.toml": codex} {
			path := filepath.Join(home, rel)
			if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(path, []byte(raw), 0o600); err != nil {
				t.Fatal(err)
			}
		}
		p, err := Scan(o)
		if err != nil {
			t.Fatal(err)
		}
		return p.PlanSHA256
	}
	const claude = `{"numStartups":1,"mcpServers":{"a":{"command":"echo"}}}`
	const codex = "model = \"one\"\n\n[mcp_servers.b]\ncommand = \"echo\"\n"
	base := plan(claude, codex)
	if plan(strings.Replace(claude, ":1,", ":2,", 1), strings.Replace(codex, "one", "two", 1)) != base {
		t.Error("unrelated state changed the plan")
	}
	if plan(strings.Replace(claude, "echo", "other", 1), codex) == base {
		t.Error("a Claude server change did not change the plan")
	}
	if plan(claude, strings.Replace(codex, "echo", "other", 1)) == base {
		t.Error("a Codex server change did not change the plan")
	}
}

func TestImportLeavesAnIncompleteKeyInPlace(t *testing.T) {
	for _, value := range []string{"", "   ", "Bearer ", "basic", "TOKEN"} {
		t.Run(value, func(t *testing.T) {
			entry := `"notion":{"url":"https://notion.example.com/mcp","headers":{"Authorization":"` + value + `"}}`
			o := newOptions(t, map[string]string{".claude.json": `{"mcpServers":{` + entry +
				`,"linear":{"url":"https://linear.example.com/mcp","headers":{"Authorization":"Bearer made-up"}}}}`}, nil)
			plan, err := Scan(o)
			if err != nil {
				t.Fatal(err)
			}
			if !slices.ContainsFunc(plan.Candidates, func(c Candidate) bool {
				return c.Name == "notion" && !c.Importable && !c.VaultImportable && strings.Contains(c.Reason, "key")
			}) {
				t.Error("the preview did not explain the missing key")
			}
			r, err := Apply(ApplyOptions{Options: o, VaultHeaders: true, PruneGlobal: true})
			if err != nil {
				t.Fatal(err)
			}
			if !slices.Equal(r.ImportedServers, []string{"linear"}) || !slices.Equal(r.VaultedServers, []string{"linear"}) {
				t.Errorf("imported %v, stored keys for %v", r.ImportedServers, r.VaultedServers)
			}
			if raw, err := os.ReadFile(filepath.Join(o.HomeDir, ".claude.json")); err != nil || string(raw) != `{"mcpServers":{`+entry+`}}` {
				t.Errorf("did not keep just the incomplete entry: %v", err)
			}
		})
	}
}

func TestPruneRetriesOnlyAnUnrelatedAgentSave(t *testing.T) {
	const notion = `"notion":{"url":"https://notion.example.org/mcp"}`
	const linear = `"linear":{"url":"https://linear.example.org/mcp"}`
	const before = `{"uses":1,"mcpServers":{` + notion + "," + linear + "}}"
	for _, changed := range []bool{false, true} {
		o := newOptions(t, map[string]string{".claude.json": before}, nil)
		i, err := inspect(o)
		if err != nil {
			t.Fatal(err)
		}
		changes, err := i.prepare(ApplyOptions{Options: o, PruneGlobal: true}, &ApplyResult{})
		if err != nil {
			t.Fatal(err)
		}
		file := filepath.Join(o.HomeDir, ".claude.json")
		saved := `{"uses":2,"mcpServers":{` + linear + "," + notion + "}}"
		if changed {
			saved = strings.Replace(saved, "notion.example", "linear.example", 1)
		}
		calls := 0
		opts := renderer.Options{Writing: func(_ renderer.Write, publish func() error) error {
			calls++
			if calls == 1 {
				if err := os.WriteFile(file, []byte(saved), 0o600); err != nil {
					return err
				}
			}
			return publish()
		}}
		err = i.writePruned(opts, file, changes)
		raw, readErr := os.ReadFile(file)
		if readErr != nil || (err != nil) != changed || changed && string(raw) != saved ||
			!changed && (calls != 2 || string(raw) != `{"uses":2,"mcpServers":{}}`) {
			t.Errorf("server changed %v: %v, %v, %d writes, got %s", changed, err, readErr, calls, raw)
		}
	}
}
