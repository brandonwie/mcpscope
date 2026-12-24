package migrate

import (
	"errors"
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/brandonwie/mcpscope/internal/manifest"
	"github.com/brandonwie/mcpscope/internal/renderer"
)

func (s *sandbox) setAgents(slug string, agents ...string) (rep *renderer.Report, err error) {
	s.Helper()
	s.must(manifest.WithLock(s.path, func() error {
		rep, err = SetAgents(s.settings(), s.path, s.state, slug, agents)
		return nil
	}))
	return rep, err
}

// An agent that leaves and comes back finds everything as it was, in the worktrees too. The entries
// of the owner stay the whole time.
func TestAnAgentLeavesAndComesBack(t *testing.T) {
	s := newSandbox(t)
	s.spread("sentry", sentry)
	own := s.at("web-app/.codex/config.toml")
	s.write(own, "model = \"o3\"\n\n[mcp_servers.figma]\ncommand = \"figma-mcp\"\n\n"+s.read(own))
	before := s.tree(s.home)

	rep, err := s.setAgents("web-app", "claude")
	s.must(err)
	if got := s.settings().Repos["web-app"].Vendors; !slices.Equal(got, []string{"claude"}) || rep.Refused {
		t.Errorf("agents %v, %+v", got, rep)
	}
	if text := s.read(own); strings.Contains(text, "/mcp/r/") || !strings.Contains(text, "figma-mcp") || !strings.Contains(text, `model = "o3"`) {
		t.Errorf("wrong file: %s", text)
	}
	for _, rel := range []string{"web-app/.opencode/opencode.json", "web-app-login/.codex/config.toml", "web-app-login/.agents/plugins/mcpscope-repo/mcp_config.json"} {
		if text := s.read(s.at(rel)); text != "" {
			t.Errorf("%s is still there: %s", rel, text)
		}
	}
	for _, rel := range []string{"web-app/.mcp.json", "api-server/.codex/config.toml"} {
		if want := before[s.at(rel)]; !strings.HasSuffix(want, s.read(s.at(rel))) {
			t.Errorf("%s changed", rel)
		}
	}
	if list, err := ListBackups(s.state); err != nil || len(list) > 0 {
		t.Errorf("a backup that nobody needs: %+v, %v", list, err)
	}

	_, err = s.setAgents("web-app", "claude", "opencode", "agy", "codex", "codex")
	s.must(err)
	after, exclude := s.tree(s.home), s.at("web-app/.git/info/exclude")
	if got, want := lineSet([]byte(after[exclude])), lineSet([]byte(before[exclude])); !slices.Equal(got, want) {
		t.Errorf("Git ignores %q, want %q", got, want)
	}
	for _, own := range []string{exclude, s.at(".mcpscope/state/receipts/web-app.json")} { // in another order
		delete(after, own)
		delete(before, own)
	}
	s.same("after the opposite", after, before)
}

// The agent that comes gets the servers that were open for all agents so far. A server that its
// owner keeps to one agent stays with that one.
func TestAnAgentThatComesGetsTheServers(t *testing.T) {
	s := newSandbox(t)
	m := catalog("notion", "linear", "sentry")
	for name, agents := range map[string][]string{"notion": nil, "linear": {"claude", "codex"}, "sentry": {"claude"}} {
		srv := m.Servers[name]
		srv.Vendors = agents
		m.Servers[name] = srv
	}
	m.Repos["web-app"] = manifest.RepoConfig{Path: s.newRepo("web-app"), Vendors: []string{"claude", "codex"}, Servers: on("notion", "linear", "sentry")}
	m.Repos["api-server"] = manifest.RepoConfig{Path: s.newRepo("api-server"), Vendors: []string{"claude", "opencode"}, Servers: on("linear")}
	m.Repos["docs-site"] = manifest.RepoConfig{Path: "$HOME/docs-site", Vendors: []string{"opencode"}, Servers: on("linear")} // its folder is gone
	s.save(m)
	s.update()

	rep, err := s.setAgents("web-app", "claude", "codex", "opencode")
	s.must(err)
	text := s.read(s.at("web-app/.opencode/opencode.json"))
	for name, want := range map[string]bool{"notion": true, "linear": true, "sentry": false} {
		if got := strings.Contains(text, "/s/"+name); got != want {
			t.Errorf("%s: %v, want %v in %s", name, got, want, text)
		}
	}
	// linear is open for OpenCode now, and that counts in every repository.
	if text := s.read(s.at("api-server/.opencode/opencode.json")); !strings.Contains(text, "/mcp/r/api-server/s/linear") {
		t.Errorf("the other repository is out of date: %s", text)
	}
	if !slices.ContainsFunc(rep.Actions, func(a renderer.Action) bool { return a.Repo == "api-server" && a.Vendor == "opencode" }) {
		t.Errorf("the report does not say so: %+v", rep.Actions)
	}
	s.same("a new render", s.tree(s.home), func() map[string]string { before := s.tree(s.home); s.update(); return before }())
}

func TestSetAgentsIsAllOrNothing(t *testing.T) {
	s := newSandbox(t)
	s.spread("sentry", sentry)
	_, err := s.setAgents("web-app", "claude", "codex")
	s.must(err)
	git := s.at("web-app")
	s.write(s.at("web-app/.opencode/opencode.json"), `{"mcp": {"servers": {"figma": {"type": "local"}}}}`)
	s.git(git, "add", "-f", ".opencode/opencode.json")
	before := s.tree(s.home)

	rep, err := s.setAgents("web-app", "agy", "opencode") // Claude Code and Codex would leave
	if !errors.Is(err, renderer.ErrRefused) || rep == nil || !rep.Refused {
		t.Fatalf("Git shares the file of OpenCode: %+v, %v", rep, err)
	}
	s.same("after the refusal", s.tree(s.home), before)

	if os.Geteuid() == 0 {
		t.Skip("root can write everywhere")
	}
	s.must(os.Chmod(s.state, 0o500)) // the settings are the last thing to be written
	s.must(os.MkdirAll(s.at(".mcpscope/backups"), 0o700))
	_, err = s.setAgents("web-app", "agy")
	s.must(os.Chmod(s.state, 0o700))
	if err == nil || !strings.Contains(err.Error(), "rolled back") {
		t.Errorf("it could not write, and said %v", err)
	}
	s.same("after the failure", s.tree(s.home), before)
}

// The user can have changed an entry so far that it is not MCPScope's any more.
func TestAnAgentThatLeavesKeepsAnEntryOfTheUser(t *testing.T) {
	s := newSandbox(t)
	s.spread("postgres-local", manifest.ServerConfig{Transport: "stdio", Command: "postgres-mcp", StdioMode: "direct", AllowDaemonStdio: true})
	path := s.at("web-app/.opencode/opencode.json")
	s.write(path, strings.Replace(s.read(path), "postgres-mcp", "my-postgres", 1))
	rep, err := s.setAgents("web-app", "claude")
	s.must(err)
	if text := s.read(path); !strings.Contains(text, "my-postgres") || strings.Contains(text, "/s/notion") {
		t.Errorf("wrong file: %s", text)
	}
	if !slices.ContainsFunc(rep.Actions, func(a renderer.Action) bool {
		return a.Path == path && strings.Contains(a.Detail, "kept the entry postgres-local")
	}) {
		t.Errorf("the report does not say so: %+v", rep.Actions)
	}
}
