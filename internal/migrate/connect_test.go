package migrate

import (
	"encoding/json"
	"errors"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/brandonwie/mcpscope/internal/manifest"
)

func dryRun(o *AdoptOptions) { o.DryRun = true }

// mentions fails when an error does not have all words.
func (s *sandbox) mentions(err error, words ...string) {
	s.Helper()
	if err == nil {
		s.Fatalf("no error, but one with %q was expected", words)
	}
	for _, w := range words {
		if !strings.Contains(err.Error(), w) {
			s.Errorf("the error does not say %q: %v", w, err)
		}
	}
}

// answer returns a report as the app gets it.
func (s *sandbox) answer(rep *AdoptReport) (fields map[string]any) {
	s.Helper()
	raw, err := json.Marshal(rep)
	s.must(err)
	s.must(json.Unmarshal(raw, &fields))
	for name, value := range fields {
		if value == nil {
			s.Errorf("%s is null", name)
		}
	}
	return fields
}

// Two folders can have the same name. The second one took the entry of the first, without a word.
func TestASecondFolderWithTheSameName(t *testing.T) {
	s := newSandbox(t)
	s.save(catalog("notion"))
	first, second := s.newRepo("one/web-app"), s.newRepo("two/web-app")
	s.connect(first, with("notion"))
	was, files := s.settings().Repos["web-app"], s.tree(first)

	plan, err := Adopt(s.options(second, with("notion"), dryRun))
	s.must(err)
	if plan.Slug != "web-app-2" {
		t.Errorf("the dry run shows the name %s", plan.Slug)
	}
	before := s.tree(s.home)
	_, err = Adopt(s.options(second, func(o *AdoptOptions) { o.Slug = "Web App" }))
	s.mentions(err, "web-app", "~/one/web-app", "--slug")
	s.same("after the refusal", s.tree(s.home), before)

	for range 2 { // the second time it has the name already
		if rep := s.connect(second, with("notion")); rep.Slug != "web-app-2" {
			t.Errorf("the second folder is called %s", rep.Slug)
		}
	}
	repos := s.settings().Repos
	if len(repos) != 2 || !reflect.DeepEqual(repos["web-app"], was) || repos["web-app-2"].Path != manifest.ContractHome(second) {
		t.Errorf("connected: %+v", repos)
	}
	s.same("the first folder", s.tree(first), files)
	if text := s.read(filepath.Join(second, ".mcp.json")); !strings.Contains(text, "/web-app-2/") {
		t.Errorf("the second folder uses another entry: %s", text)
	}
}

// Connecting a repository again gave it all agents, turned its servers on and forgot the way that
// Claude Code gets them.
func TestConnectingAgainKeepsTheChoices(t *testing.T) {
	s := newSandbox(t)
	s.save(catalog("notion", "linear"))
	web := s.newRepo("web-app")
	s.connect(web, with("notion", "linear"), func(o *AdoptOptions) { o.Vendors = []string{"claude", "codex"} })
	m := s.settings()
	was := m.Repos["web-app"]
	was.ClaudeLocalFallback, was.Worktrees = true, "none"
	was.Servers["notion"] = manifest.ServerToggle{Enabled: false}
	was.Servers["linear"] = manifest.ServerToggle{Enabled: true, Exposure: "gateway"}
	m.Repos["web-app"] = was
	s.save(m)
	// Both servers are in a file of the folder again.
	s.write(filepath.Join(web, ".cursor", "mcp.json"), `{"mcpServers": {`+notionEntry+`, `+linearEntry+`}}`)

	s.connect(web, takeover)
	if got := s.settings().Repos["web-app"]; !reflect.DeepEqual(got, was) {
		t.Errorf("without a flag the entry changed\n got  %+v\n want %+v", got, was)
	}
	s.connect(web, takeover, with("notion"), func(o *AdoptOptions) { o.Vendors = []string{"codex"} })
	was.Vendors, was.Servers["notion"] = []string{"codex"}, manifest.ServerToggle{Enabled: true}
	if got := s.settings().Repos["web-app"]; !reflect.DeepEqual(got, was) {
		t.Errorf("the flags changed more than they say\n got  %+v\n want %+v", got, was)
	}
	if text := s.read(filepath.Join(web, ".mcp.json")); text != "" {
		t.Errorf("Claude Code left, but its file stays: %s", text)
	}
}

// The question before --prune-global named files that stay as they are, and did not name an entry
// that it removed.
func TestPruneRemovesExactlyWhatItNames(t *testing.T) {
	s := newSandbox(t)
	s.save(catalog("notion", "linear"))
	web := s.newRepo("web-app")
	claude, codex := filepath.Join(s.home, ".claude.json"), filepath.Join(s.home, ".codex", "config.toml")
	cursor := filepath.Join(s.home, ".cursor", "mcp.json")
	vscode := filepath.Join(s.home, "Library", "Application Support", "Code", "User", "mcp.json")
	other := `"/other": {"mcpServers": {` + notionEntry + `}}`
	figma := `"figma": {"type": "http", "url": "https://mcp.figma.com/mcp"}`
	s.write(claude, `{"mcpServers": {`+notionEntry+`, `+figma+`, `+postgresEntry+`}, "projects": {"`+web+`": {"mcpServers": {`+linearEntry+`}}, `+other+`}}`)
	s.write(codex, "[mcp_servers.work-notes]\nurl = \"https://mcp.notion.com/mcp\"\n")
	s.write(cursor, `{"mcpServers": {`+notionEntry+`}}`)
	s.write(vscode, `{"servers": {`+notionEntry+`}}`)
	untouched := s.tree(filepath.Dir(cursor), filepath.Dir(vscode))
	prune := func(o *AdoptOptions) { o.PruneGlobal = true }

	plan, err := Adopt(s.options(web, with("notion", "linear"), prune, dryRun))
	s.must(err)
	want := "This removes notion from ~/.claude.json and work-notes from ~/.codex/config.toml. Repositories that are not connected lose them too." +
		" It also removes linear from Claude Code's own entry for this folder in ~/.claude.json."
	if len(plan.Risks) != 1 || plan.Risks[0].Code != "prune" || plan.Risks[0].Message != want {
		t.Errorf("got  %+v\nwant %s", plan.Risks, want)
	}
	if _, err := Adopt(s.options(web, with("notion", "linear"), prune)); !errors.Is(err, ErrNeedsConfirmation) {
		t.Errorf("no question: %v", err)
	}
	rep := s.connect(web, with("notion", "linear"), prune, func(o *AdoptOptions) { o.Confirm = []string{"prune"} })
	if len(rep.PrunedGlobal) != 3 || !slices.Equal(plan.PrunedGlobal, rep.PrunedGlobal) {
		t.Errorf("the dry run lists %q, and the change %q", plan.PrunedGlobal, rep.PrunedGlobal)
	}
	if got, want := s.read(claude), `{"mcpServers": {`+figma+`, `+postgresEntry+`}, "projects": {"`+web+`": {"mcpServers": {}}, `+other+`}}`; got != want {
		t.Errorf("got  %s\nwant %s", got, want)
	}
	if text := s.read(codex); strings.Contains(text, "mcp.notion.com") {
		t.Errorf("the entry with the same address stays: %s", text)
	}
	s.same("Cursor and VS Code", s.tree(filepath.Dir(cursor), filepath.Dir(vscode)), untouched)
}

// MCPScope writes into the main folder of a repository and into all of its worktrees. A folder
// below it was connected all the same: the files went elsewhere, and its own ones stayed visible
// to Git with the access token in them.
func TestOnlyWholeRepositoriesAreConnected(t *testing.T) {
	s := newSandbox(t)
	s.save(catalog("notion"))
	web := s.newRepo("web-app")
	below := filepath.Join(web, "services", "api")
	s.write(filepath.Join(below, ".mcp.json"), `{"mcpServers": {`+notionEntry+`}}`)
	plain := filepath.Join(s.home, "docs-site")
	s.write(filepath.Join(plain, ".mcp.json"), `{"mcpServers": {`+notionEntry+`}}`)
	before := s.tree(s.home)

	for _, change := range []func(*AdoptOptions){dryRun, takeover} {
		rep, err := Adopt(s.options(below, change))
		s.mentions(err, "~/web-app/services/api", "mcpscope adopt ~/web-app")
		if got := s.answer(rep)["use_path"]; got != web {
			t.Errorf("the answer names %v and not the repository", got)
		}
		_, err = Adopt(s.options(plain, change))
		s.mentions(err, "~/docs-site is not a Git repository", "git init", "--shadow")
	}
	s.same("after the refusals", s.tree(s.home), before)

	// Read only, MCPScope writes nothing there, so it does not need Git.
	s.connect(plain, func(o *AdoptOptions) { o.ShadowOnly = true })
	if got := s.settings().Repos["docs-site"]; len(got.Vendors) != 0 || !got.Servers["notion"].Enabled {
		t.Errorf("%+v", got)
	}
}

// A linked worktree that was connected before its main folder wrote into the main folder too.
func TestAWorktreeOnItsOwnChangesNothingOutside(t *testing.T) {
	s := newSandbox(t)
	s.save(catalog("notion", "linear"))
	web := s.newRepo("web-app")
	login, search := s.worktree(web, "web-app-login"), s.worktree(web, "web-app-search")
	outside := s.tree(web, search)
	alone := func(o *AdoptOptions) { o.Confirm = []string{"worktree"} }

	_, err := Adopt(s.options(login, with("notion")))
	s.mentions(err, "web-app-login is a linked worktree", "~/web-app", "--confirm worktree")
	if !errors.Is(err, ErrNeedsConfirmation) {
		t.Errorf("wrong error: %v", err)
	}
	s.connect(login, with("notion"), alone)
	files := s.tree(web, search)
	exclude := filepath.Join(web, ".git", "info", "exclude") // all worktrees share it
	outside[exclude] = files[exclude]
	s.same("the other folders", files, outside)

	// The main folder can come later. It leaves this worktree alone and keeps the other one.
	own := s.tree(login)
	s.connect(web, with("linear"))
	s.same("the worktree on its own", s.tree(login), own)
	if text := s.read(filepath.Join(search, ".mcp.json")); !strings.Contains(text, "/web-app/") {
		t.Errorf("the other worktree does not belong to the main folder: %s", text)
	}
}

// One file in the way ended with "renderer refused one or more target paths", or with an advice
// that did not name the file.
func TestConnectNamesTheFilesInTheWay(t *testing.T) {
	s := newSandbox(t)
	s.save(catalog("notion"))
	web := s.newRepo("web-app")
	login := s.worktree(web, "web-app-login")
	s.write(filepath.Join(web, ".mcp.json"), `{"mcpServers": {"notion": {"command": "my-notion"}}}`)
	s.write(filepath.Join(login, ".codex", "config.toml"), "[mcp_servers.notion]\ncommand = \"my-notion\"\n")
	before := s.tree(s.home)
	for _, change := range []func(*AdoptOptions){dryRun, func(*AdoptOptions) {}} {
		_, err := Adopt(s.options(web, with("notion"), change))
		s.mentions(err, "~/web-app/.mcp.json", "~/web-app-login/.codex/config.toml", "the entry notion", "mcpscope adopt ~/web-app --takeover-foreign")
		if !errors.Is(err, ErrTakeoverRequired) {
			t.Errorf("wrong error: %v", err)
		}
	}
	s.same("after the refusals", s.tree(s.home), before)
	if list, err := ListBackups(s.state); err != nil || len(list) != 0 {
		t.Errorf("a change that never began left a backup: %v %v", list, err)
	}
	s.connect(web, with("notion"), takeover)
}

// The move of the old data stops at the same files.
func TestMoveNamesTheFilesInTheWay(t *testing.T) {
	s := newSandbox(t)
	web := s.newRepo("web-app")
	m := catalog("notion")
	m.Repos["web-app"] = manifest.RepoConfig{Path: web, Vendors: []string{"claude"}, Servers: map[string]manifest.ServerToggle{"notion": {Enabled: true}}}
	s.must(manifest.Save(manifest.LegacyManifestPath(), m))
	s.write(filepath.Join(web, ".mcp.json"), `{"mcpServers": {"notion": {"command": "my-notion"}}}`)
	before := s.tree(s.home)
	_, err := MigrateHome(s.path, false)
	s.mentions(err, "nothing was moved", "~/web-app/.mcp.json", "the entry notion", "mcpscope adopt ~/web-app --takeover-foreign")
	s.same("after the refusal", s.tree(web), treeBelow(before, web))
	if s.read(s.path) != "" {
		t.Error("the new settings exist already")
	}
}

func treeBelow(files map[string]string, dir string) map[string]string {
	below := map[string]string{}
	for path, text := range files {
		if path == dir || strings.HasPrefix(path, dir+"/") {
			below[path] = text
		}
	}
	return below
}

// The connect screen of the app shows these lists. It also looks for the note behind a name that
// MCPScope knows with another address.
func TestConnectSaysWhatHappensToEachServer(t *testing.T) {
	s := newSandbox(t)
	s.save(catalog("notion", "figma"))
	web := s.newRepo("web-app")
	stay := []string{
		`"notion": {"type": "http", "url": "https://notion.example.com/mcp"}`, postgresEntry,
		`"github": {"type": "http", "url": "https://api.githubcopilot.com/mcp"}`,
		`"sentry": {"type": "http", "url": "https://mcp.sentry.dev/mcp", "headers": {"X-Api-Key": "key-1"}}`,
	}
	file := filepath.Join(web, ".mcp.json")
	s.write(file, `{"mcpServers": {`+strings.Join(append([]string{linearEntry}, stay...), ", ")+`}}`)
	for _, change := range []func(*AdoptOptions){dryRun, func(*AdoptOptions) {}} {
		rep := s.connect(web, with("figma"), takeover, change)
		if want := []string{"figma", "linear"}; !slices.Equal(rep.AdoptedServers, want) {
			t.Errorf("through MCPScope: %q", rep.AdoptedServers)
		}
		if want := []string{"github", "notion (catalog URL mismatch)", "postgres-local", "sentry"}; !slices.Equal(rep.PreservedDirect, want) {
			t.Errorf("as before: %q", rep.PreservedDirect)
		}
		if !slices.Equal(rep.SkippedSecretServers, []string{"sentry"}) {
			t.Errorf("with a key: %q", rep.SkippedSecretServers)
		}
	}
	text := s.read(file)
	for _, entry := range stay {
		if !strings.Contains(text, entry) {
			t.Errorf("%s changed: %s", entry, text)
		}
	}
	if strings.Contains(text, "mcp.linear.app") || !strings.Contains(text, "/web-app/s/linear") || !strings.Contains(text, "/web-app/s/figma") {
		t.Errorf("not through MCPScope: %s", text)
	}
}

// The answer did not say which agents MCPScope left out because Git shares their file.
func TestConnectSaysWhichAgentsItLeavesOut(t *testing.T) {
	s := newSandbox(t)
	s.save(catalog("notion"))
	web := s.newRepo("web-app")
	s.write(filepath.Join(web, ".codex", "config.toml"), "model = \"o3\"\n")
	s.git(web, "add", ".codex/config.toml")
	for _, change := range []func(*AdoptOptions){dryRun, func(*AdoptOptions) {}} {
		answer := s.answer(s.connect(web, with("notion"), change))
		skipped, _ := answer["skipped_agents"].([]any)
		if len(skipped) != 1 {
			t.Fatalf("skipped_agents: %v", answer["skipped_agents"])
		}
		note := skipped[0].(map[string]any)
		if note["agent"] != "codex" || note["path"] != filepath.Join(web, ".codex", "config.toml") || !strings.Contains(note["reason"].(string), "Git shares this file") {
			t.Errorf("%v", note)
		}
		if got := answer["agents"]; !reflect.DeepEqual(got, []any{"agy", "claude", "opencode"}) {
			t.Errorf("agents: %v", got)
		}
	}
	if got := s.read(filepath.Join(web, ".codex", "config.toml")); got != "model = \"o3\"\n" {
		t.Errorf("a shared file changed: %s", got)
	}
}
