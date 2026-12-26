package renderer

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/brandonwie/mcpscope/internal/manifest"
)

// link puts a link into the repository.
func (r *sharedRepo) link(target, rel string) {
	r.t.Helper()
	if err := os.MkdirAll(filepath.Dir(filepath.Join(r.dir, rel)), 0o755); err != nil {
		r.t.Fatal(err)
	}
	if err := os.Symlink(target, filepath.Join(r.dir, rel)); err != nil {
		r.t.Fatal(err)
	}
}

// Connecting replaced links of the owner, and with them all other files that an agent found there. No
// report said so, and a disconnect left the new file as if it had always been there.
func TestAReplacedLinkIsNamed(t *testing.T) {
	r := newSharedRepo(t)
	r.write("../shared/codex/config.toml", "model = \"gpt\"\n")
	r.write("../shared/codex/prompts/review.md", "x")
	r.write("../shared/codex/rules/default.rules", "x")
	r.write("../shared/mcp.json", `{"mcpServers": {"postgres-local": `+r.postgres+`}}`)
	r.link(filepath.Join(r.home, "shared/codex"), ".codex")
	r.link(filepath.Join(r.home, "shared/mcp.json"), ".mcp.json")
	want := map[string]string{
		".codex/config.toml": "it replaces a link to ~/shared/codex, so the agent no longer finds prompts and rules from there",
		".mcp.json":          "it replaces a link to ~/shared/mcp.json",
	}
	for _, how := range []Options{{Takeover: true, DryRun: true}, {Takeover: true}} {
		rep := r.render(how)
		for rel, note := range want {
			if a := r.about(rep, rel); a.Detail != note {
				t.Errorf("%+v: %+v", how, a)
			}
		}
	}
	for _, a := range r.render(Options{}).Actions { // once is enough
		if a.Detail != "" || a.Status != "unchanged" {
			t.Errorf("%+v", a)
		}
	}
	rep := r.clean()
	for _, where := range []string{".codex", ".mcp.json"} {
		found := false
		for _, a := range rep.Actions {
			found = found || a.Path == filepath.Join(r.dir, where) && a.Status == "replaced_link" && strings.HasPrefix(a.Detail, "MCPScope replaced a link to ~/shared/")
		}
		if !found {
			t.Errorf("nobody says that %s was a link: %+v", where, rep.Actions)
		}
	}
	if r.read(".codex/config.toml") != "model = \"gpt\"\n" || !strings.Contains(r.read(".mcp.json"), r.postgres) {
		t.Error("the agents lost what the owner had")
	}
}

// The plugin of B3 makes room for the one of MCPScope. Git can share its folder, and then that was a
// change for everybody. No report named the folder or what else is in it.
func TestThePluginOfB3IsNamedAndNotTakenFromGit(t *testing.T) {
	r := newSharedRepo(t)
	const plugin = ".agents/plugins/b3-repo-mcp"
	r.write(plugin+"/plugin.json", `{"name": "b3-repo-mcp"}`)
	r.write(plugin+"/mcp_config.json", `{"mcpServers": {"postgres-local": `+r.postgres+`}}`)
	r.write(plugin+"/skills/review/SKILL.md", "x")
	runGit(t, r.dir, "add", "-f", plugin)
	rep, err := Render(r.m, Options{EnsureExclude: true, Takeover: true})
	if err != nil || !rep.Refused {
		t.Fatalf("%+v %v", rep, err)
	}
	want := "~/web-app/.agents/plugins/b3-repo-mcp: Git shares the plugin b3-repo-mcp of B3, which already gives Antigravity its servers, so MCPScope does not take its place. Repair it with: mcpscope adopt ~/web-app --takeover-foreign --vendors claude,codex,opencode"
	if err := rep.RefusedError(); !strings.HasSuffix(err.Error(), want) {
		t.Error(err)
	}
	r.read(plugin + "/skills/review/SKILL.md")

	runGit(t, r.dir, "rm", "-q", "-r", "--cached", plugin)
	note := "it takes the place of the plugin b3-repo-mcp of B3, a folder that goes away with its other files: skills"
	for _, how := range []Options{{Takeover: true, DryRun: true}, {Takeover: true}} {
		if a := r.about(r.render(how), agyConfig); a.Detail != note {
			t.Errorf("%+v: %+v", how, a)
		}
	}
	if _, err := os.Lstat(filepath.Join(r.dir, plugin)); !os.IsNotExist(err) || !strings.Contains(r.read(agyConfig), `"postgres-local"`) {
		t.Error("the plugin is still there, or its server is gone", err)
	}
}

// The settings of Claude Code can move into a folder with dotfiles after the repository was connected.
// Cleaning did nothing there, and called the repository clean.
func TestSettingsBehindALink(t *testing.T) {
	r := newSharedRepo(t)
	r.write(".mcp.json", `{"mcpServers": {}}`)
	runGit(t, r.dir, "add", ".mcp.json")
	repo := r.m.Repos["web-app"]
	repo.ClaudeLocalFallback = true
	r.m.Repos["web-app"] = repo
	r.write("../.claude.json", "{\"theme\": \"dark\"}\n")
	r.render(Options{})

	r.write("../dotfiles/claude.json", r.read("../.claude.json"))
	settings := filepath.Join(r.home, ".claude.json")
	if err := os.Remove(settings); err != nil {
		t.Fatal(err)
	}
	r.link("dotfiles/claude.json", "../.claude.json")
	r.m.Servers["linear"] = manifest.ServerConfig{Transport: "http", URL: "https://mcp.linear.app/mcp", BrokerID: "linear", AuthTier: "broker"}
	repo.Servers["linear"] = manifest.ServerToggle{Enabled: true}
	r.render(Options{})
	if text := r.read("../dotfiles/claude.json"); !strings.Contains(text, "/s/linear") {
		t.Errorf("the change did not reach the file behind the link: %s", text)
	}
	r.clean()
	if text := r.read("../dotfiles/claude.json"); strings.Contains(text, "/mcp/r/") || !strings.Contains(text, `"theme": "dark"`) {
		t.Errorf("the settings after a disconnect: %s", text)
	}
	if target, err := os.Readlink(settings); target != "dotfiles/claude.json" {
		t.Errorf("the link of the owner is gone: %v", err)
	}
}

// A stopped connect can leave an entry for a server that MCPScope does not know. The next one removed
// it, and with it the last trace of the server, without a word.
func TestALostEntryIsNamed(t *testing.T) {
	r := newSharedRepo(t)
	known := r.changed(func(m *manifest.Manifest, repo *manifest.RepoConfig) {
		m.Servers["linear"] = manifest.ServerConfig{Transport: "http", URL: "https://mcp.linear.app/mcp", BrokerID: "linear", AuthTier: "broker"}
		repo.Servers["linear"] = manifest.ServerToggle{Enabled: true}
	})
	if rep, err := Render(known, Options{EnsureExclude: true}); err != nil || rep.Refused {
		t.Fatalf("%+v %v", rep, err)
	}
	for _, how := range []Options{{DryRun: true}, {}} {
		rep := r.render(how)
		for _, rel := range r.configs {
			if a := r.about(rep, rel); a.Detail != "it loses the entry linear, because MCPScope has no server with such a name" {
				t.Errorf("%+v: %+v", how, a)
			}
		}
	}
}
