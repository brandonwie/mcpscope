package renderer

import (
	"errors"
	"maps"
	"os"
	"path/filepath"
	"slices"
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

	text := r.read(file)
	for _, changed := range []string{strings.Replace(text, "[mcp_servers.notion]\n", "[mcp_servers.notion]\nenabled = false\n", 1), byHand["off for Codex"].edit(text)} {
		r.write(file, changed)
		if rep, err := Render(r.m, r.opts); err != nil || !rep.Refused || r.read(file) != changed {
			t.Errorf("somebody changed the entry itself: %+v, %v", rep, err)
		}
	}
}

// An agent that is open when a server leaves can save an answer about it after that. Codex does not start with an
// answer about a server that it does not know. MCPScope said that the file is right, and left it as it was.
func TestAnAnswerThatComesLate(t *testing.T) {
	const file, answer = ".codex/config.toml", "\n[mcp_servers.notion.tools.search]\napproval_mode = \"approve\"\n"
	leave := func(r *sharedRepo) { // MCPScope has no such server any more
		r.m.Servers["linear"] = manifest.ServerConfig{Transport: "http", URL: "https://mcp.linear.app/mcp", BrokerID: "linear", AuthTier: "broker"}
		r.m.Repos["web-app"].Servers["linear"] = manifest.ServerToggle{Enabled: true}
		delete(r.m.Repos["web-app"].Servers, "notion")
		delete(r.m.Servers, "notion")
		r.render(Options{})
	}
	forget := func(r *sharedRepo) { r.must(os.RemoveAll(manifest.ReceiptsDir(manifest.DefaultStateDir()))) }
	withoutCodex := func(r *sharedRepo) {
		before, repo := *r.m, r.m.Repos["web-app"]
		before.Repos = maps.Clone(r.m.Repos)
		repo.Vendors = []string{"claude"}
		r.m.Repos["web-app"] = repo
		_, err := RenderChange(&before, r.m, "web-app", Options{})
		r.must(err)
	}
	for name, c := range map[string]struct {
		before func(r *sharedRepo) // what happened before the answer
		goes   bool
	}{
		"the receipt knows the server": {func(r *sharedRepo) { leave(r); r.render(Options{}) }, true},
		"an old line in the file names it": {func(r *sharedRepo) {
			leave(r)
			forget(r)
			r.write(file, strings.Replace(r.read(file), "mcp-ids-v1: linear", "mcp-ids-v1: notion, linear", 1))
		}, true},
		"the settings know it": {func(r *sharedRepo) {
			notion := r.m.Servers["notion"]
			leave(r)
			forget(r)
			r.m.Servers["notion"] = notion
		}, true},
		"Codex left the repository too": {withoutCodex, true},
		"Codex left only a byte order mark": {func(r *sharedRepo) {
			withoutCodex(r)
			r.write(file, "\ufeff")
		}, true},
		"Codex left, and the owner has something in the file": {func(r *sharedRepo) {
			withoutCodex(r)
			r.write(file, "model = \"o3\"\n")
		}, true},
		"Codex left, and Git shares the file": {func(r *sharedRepo) {
			withoutCodex(r)
			r.write(file, "model = \"o3\"\n")
			runGit(r.t, r.dir, "add", file)
		}, false},
		"nobody knows the server": {func(r *sharedRepo) { leave(r); forget(r) }, false},
		"the owner wrote more than an answer": {func(r *sharedRepo) {
			leave(r)
			r.write(file, r.read(file)+"[mcp_servers.notion]\nstartup_timeout_sec = 30\n")
		}, false},
		"the owner set something for a tool": {func(r *sharedRepo) {
			leave(r)
			r.write(file, r.read(file)+"\n[mcp_servers.notion.tools.fetch]\nlimit = 42\n")
		}, false},
		"Codex knows the server itself": {func(r *sharedRepo) {
			leave(r)
			r.write("../.codex/config.toml", "[mcp_servers.notion]\nurl = \"https://mcp.notion.com/mcp\"\n")
		}, false},
	} {
		t.Run(name, func(t *testing.T) {
			r := newSharedRepo(t)
			r.render(Options{})
			c.before(r)
			text, _ := os.ReadFile(filepath.Join(r.dir, file))
			r.write(file, string(text)+answer)
			check := r.render(Options{CheckOnly: true})
			if check.Drifted != c.goes {
				t.Errorf("the check: %+v", check)
			}
			rep := r.render(Options{})
			if text = []byte(strings.Replace(string(text), "v1: notion, ", "v1: ", 1)); !c.goes {
				text = append(text, answer...)
			}
			if string(text) == "\ufeff" {
				text = nil
			}
			if now, err := os.ReadFile(filepath.Join(r.dir, file)); string(now) != string(text) || len(text) == 0 && !errors.Is(err, os.ErrNotExist) {
				t.Errorf("the file has %q, want %q, %v", now, text, err)
			}
			const note = "it loses what Codex saved about notion after that had left, because Codex does not start with it"
			if got := slices.ContainsFunc(rep.Actions, func(a Action) bool { return a.Detail == note }); got != c.goes {
				t.Errorf("the report: %+v", rep)
			}
			r.write(file, string(text)+strings.Repeat(answer, map[bool]int{true: 1}[c.goes]))
			r.clean()
			if now, _ := os.ReadFile(filepath.Join(r.dir, file)); strings.Contains(string(now), answer) == c.goes {
				t.Errorf("after the disconnect: %q", now)
			}
		})
	}
}

// What somebody else sets for a tool is no answer. It stays with the entry, and it went away with it without a word.
func TestASettingOfAToolIsNoAnswer(t *testing.T) {
	const file, setting = ".codex/config.toml", "\n[mcp_servers.notion.tools.search]\napproval_mode = \"approve\"\nlimit = 42\n"
	r := newSharedRepo(t)
	r.render(Options{})
	r.write(file, r.read(file)+setting)
	r.m.Servers["linear"] = manifest.ServerConfig{Transport: "http", URL: "https://mcp.linear.app/mcp", BrokerID: "linear", AuthTier: "broker"}
	r.m.Repos["web-app"].Servers["linear"] = manifest.ServerToggle{Enabled: true}
	r.render(Options{})
	if text := r.read(file); !strings.Contains(text, "/s/linear") || !strings.Contains(text, setting) {
		t.Fatalf("with one more server: %s", text)
	}

	delete(r.m.Repos["web-app"].Servers, "notion")
	before := r.read(file)
	rep, err := Render(r.m, r.opts)
	r.must(err)
	if a := r.about(rep, file); a.Status != "refused_drift" || a.Detail != changedReason([]string{"notion"}) || r.read(file) != before {
		t.Errorf("the server leaves: %+v\n%s", a, r.read(file))
	}
	if reasons, err := ChangedEntries(r.m, "web-app", Agents, r.opts); err != nil || reasons[filepath.Join(r.dir, file)] != changedReason([]string{"notion"}) {
		t.Errorf("before a disconnect: %q %v", reasons, err)
	}
}
