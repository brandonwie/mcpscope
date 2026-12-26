package migrate

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/brandonwie/mcpscope/internal/manifest"
	"github.com/brandonwie/mcpscope/internal/renderer"
)

func (s *sandbox) setAgents(slug string, agents ...string) (rep *renderer.Report, backupID string, err error) {
	s.Helper()
	s.must(manifest.WithLock(s.path, func() error {
		rep, backupID, err = SetAgents(s.settings(), s.path, s.state, slug, agents)
		return nil
	}))
	return rep, backupID, err
}

// An agent that leaves and comes back finds everything as it was, in the worktrees too. The entries
// of the owner stay the whole time.
func TestAnAgentLeavesAndComesBack(t *testing.T) {
	s := newSandbox(t)
	s.spread("sentry", sentry)
	own := s.at("web-app/.codex/config.toml")
	s.write(own, "model = \"o3\"\n\n[mcp_servers.figma]\ncommand = \"figma-mcp\"\n\n"+s.read(own))
	before := s.tree(s.home)

	rep, id, err := s.setAgents("web-app", "claude")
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
	if list, err := ListBackups(s.state); err != nil || len(list) > 0 || id != "" {
		t.Errorf("a backup that nobody needs: %q, %+v, %v", id, list, err)
	}

	_, _, err = s.setAgents("web-app", "claude", "opencode", "agy", "codex", "codex")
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

	rep, id, err := s.setAgents("web-app", "claude", "codex", "opencode")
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
	if id == "" {
		t.Error("the command for the opposite does not close linear again, and there is no backup")
	}
	s.same("a new render", s.tree(s.home), func() map[string]string { before := s.tree(s.home); s.update(); return before }())
}

// Somebody can write into an entry of MCPScope, such as which tools an agent may use. The command for
// the opposite writes a plain entry, so an agent could then use what was closed for it.
func TestAnAgentLeavesWithEntriesThatSomebodyChanged(t *testing.T) {
	s := newSandbox(t)
	s.spread("playwright", manifest.ServerConfig{Transport: "stdio", Command: "npx", Args: []string{"-y", "@playwright/mcp"}, AllowDaemonStdio: true})
	edit := func(rel, old, new, tail string) {
		text := s.read(s.at(rel))
		if !strings.Contains(text, old) {
			t.Fatalf("%s has no %s: %s", rel, old, text)
		}
		s.write(s.at(rel), strings.Replace(text, old, new, 1)+tail)
	}
	edit("web-app/.opencode/opencode.json", `"notion": {`, `"notion": {"enabled": false, "timeout": 30000,`, "")
	changed := s.read(s.at("web-app/.opencode/opencode.json"))
	if rep, id, err := s.setAgents("web-app", "agy", "claude", "opencode"); err != nil || id != "" || s.read(s.at("web-app/.opencode/opencode.json")) != changed {
		t.Errorf("the changed file stays, so nobody needs a backup: %q, %+v, %v", id, rep, err)
	}
	_, _, err := s.setAgents("web-app", "agy", "claude", "codex", "opencode")
	s.must(err)

	edit("web-app/.codex/config.toml", "[mcp_servers.playwright]\n", "[mcp_servers.playwright]\nenabled_tools = [\"browser_navigate\"]\n",
		"\n[mcp_servers.playwright.tools.browser_navigate]\napproval_mode = \"approve\"\n")
	edit("web-app-login/.codex/config.toml", "[mcp_servers.notion]\n", "[mcp_servers.notion]\nenabled = false\n", "")
	edit("web-app/.mcp.json", `"playwright": {`, `"playwright": {"env": {"BROWSER": "firefox"},`, "")
	before := s.tree(s.home)
	rep, id, err := s.setAgents("web-app", "agy")
	s.must(err)
	if id == "" {
		t.Fatal("the changes are gone, and there is no backup")
	}
	if rec := s.backup(id); rec.Kind != "agents" || rec.RepoSlug != "web-app" || rec.CompletedAt == "" {
		t.Errorf("wrong record: %+v", rec)
	}
	said := map[string]string{}
	for _, a := range rep.Actions {
		if a.Detail != "" {
			said[a.Path] = a.Detail
		}
	}
	for rel, entry := range map[string]string{
		"web-app/.codex/config.toml": "playwright", "web-app-login/.codex/config.toml": "notion",
		"web-app/.mcp.json": "playwright", "web-app/.opencode/opencode.json": "notion",
	} {
		if text := said[s.at(rel)]; !strings.Contains(text, "somebody changed the entry "+entry+" ") || !strings.Contains(text, "Only the backup has that now") {
			t.Errorf("the report says about %s: %q", rel, text)
		}
		delete(said, s.at(rel))
	}
	if len(said) > 0 {
		t.Errorf("nobody changed these: %q", said)
	}

	after := s.tree(s.home)
	first := s.takeBack(id)
	s.same("after the restore", s.tree(s.home), before)
	second := s.takeBack(first.UndoBackupID)
	s.same("after the undo", s.tree(s.home), after)
	if len(leftAlone(first.Skipped)) > 0 {
		t.Errorf("%q", first.Skipped)
	}
	const only = " after MCPScope wrote it. Only the backup " // the changes are gone once more
	if n := len(second.Skipped); n != 4 || strings.Count(strings.Join(second.Skipped, "\n"), only+second.UndoBackupID+" has that now.") != n {
		t.Errorf("%d of 4: %q", n, second.Skipped)
	}
}

// What the user allows for a tool stands below the entry in the file of Codex, and leaves with it.
func TestAnAgentLeavesWithTheAnswersOfTheUser(t *testing.T) {
	s := newSandbox(t)
	s.spread("playwright", manifest.ServerConfig{Transport: "stdio", Command: "npx", Args: []string{"-y", "@playwright/mcp"}, AllowDaemonStdio: true})
	file := s.at("web-app-login/.codex/config.toml")
	before := s.read(file) + "\n[mcp_servers.notion.tools.search]\napproval_mode = \"approve\"\n"
	s.write(file, before)
	rep, id, err := s.setAgents("web-app", "agy", "claude", "opencode")
	s.must(err)
	if id == "" || !slices.ContainsFunc(rep.Actions, func(a renderer.Action) bool {
		return a.Path == file && strings.Contains(a.Detail, "the entry notion ") && strings.Contains(a.Detail, "Only the backup has that now")
	}) {
		t.Errorf("the answers are gone, and nobody says where they are: %q, %+v", id, rep.Actions)
	}
	if s.takeBack(id); s.read(file) != before {
		t.Errorf("after the restore: %s", s.read(file))
	}
}

// A note says nothing to Codex, and a file behind a link has another path in the report than in the records. In both cases a
// change of the owner went away with its agent without a word, and the backup that had it was deleted.
func TestAnAgentLeavesWithAChangeThatIsHardToSee(t *testing.T) {
	const codex, settings = "web-app/.codex/config.toml", ".claude.json"
	for name, c := range map[string]struct {
		agent, file, old, new string
		link                  string // the owner has the file, or its folder, in sync and a link here
	}{
		"a note behind a line": {"codex", codex, "/s/notion\"\n", "/s/notion\" # ask the docs team first\n", ""},
		"a note behind a name": {"codex", codex, "[mcp_servers.notion]\n", "[mcp_servers.notion] # ask the docs team first\n", ""},
		"a folder with a link": {"codex", codex, "[mcp_servers.notion]\n", "[mcp_servers.notion]\nstartup_timeout_sec = 60\n", "web-app/.codex"},
	} {
		t.Run(name, func(t *testing.T) {
			s := newSandbox(t)
			s.save(catalog("notion"))
			web := s.newRepo("web-app")
			s.write(filepath.Join(web, ".gitignore"), "!.mcp.json\n")
			s.write(s.at(settings), `{"theme":"dark"}`)
			s.connect(web, with("notion"), func(o *AdoptOptions) { o.ClaudeLocalFallback = true })
			if c.link != "" {
				s.must(os.Mkdir(s.at("sync"), 0o700))
				s.must(os.Rename(s.at(c.link), s.at("sync/theirs")))
				s.must(os.Symlink(s.at("sync/theirs"), s.at(c.link)))
			}
			file, err := filepath.EvalSymlinks(s.at(c.file))
			s.must(err)
			s.edit(c.file, c.old, c.new)
			before := s.read(file)
			rep, id, err := s.setAgents("web-app", slices.DeleteFunc(slices.Clone(renderer.Agents), func(agent string) bool { return agent == c.agent })...)
			s.must(err)
			if id == "" || !slices.ContainsFunc(rep.Actions, func(a renderer.Action) bool {
				return a.Path == file && strings.Contains(a.Detail, "somebody changed the entry notion after MCPScope wrote it. Only the backup has that now")
			}) {
				t.Fatalf("the change is gone, and nobody says where it is: %q, %+v", id, rep.Actions)
			}
			if s.takeBack(id); s.read(file) != before {
				t.Errorf("after the restore: %s\nwant %s", s.read(file), before)
			}
		})
	}
}

// What an agent loses is more than the entries that lead to MCPScope: Codex saves the same answers for a plain command,
// and somebody can write into the other places that MCPScope made. The only backup of that was deleted.
func TestAnAgentLeavesWithWorkOfTheOwner(t *testing.T) {
	const answer = "\n[mcp_servers.NAME.tools.search]\napproval_mode = \"approve\"\n"
	for _, c := range []struct{ name, agent, file, old, new, says string }{
		{"an answer for a plain command", "codex", ".codex/config.toml", "", strings.ReplaceAll(answer, "NAME", "playwright"), "somebody changed the entry playwright "},
		{"an answer for a server that is gone", "codex", ".codex/config.toml", "", strings.ReplaceAll(answer, "NAME", "linear"), "somebody changed the entry linear "},
		{"an entry for a server that is gone", "claude", ".mcp.json", "", "", "it loses the entry playwright, "},
		{"another name for an entry", "claude", ".mcp.json", `"notion": {`, `"my-notion": {`, "somebody changed the entry my-notion "},
		{"the comment", "claude", ".mcp.json", "leaves the others alone", "leaves the others alone. Ask me before you change it", "somebody changed the comment "},
		{"the file of the plugin", "agy", ".agents/plugins/mcpscope-repo/plugin.json", "{", `{"author": "me",`, "somebody changed the file "},
	} {
		t.Run(c.name, func(t *testing.T) {
			s := newSandbox(t)
			s.spread("playwright", manifest.ServerConfig{Transport: "stdio", Command: "npx", Args: []string{"-y", "@playwright/mcp"}, StdioMode: "direct", AllowDaemonStdio: true})
			file, gone := s.at("web-app/"+c.file), strings.HasSuffix(c.name, "for a server that is gone")
			if c.old == "" { // Codex writes at the end
				s.write(file, s.read(file)+c.new)
			} else {
				s.edit("web-app/"+c.file, c.old, c.new)
			}
			if m := s.settings(); !gone {
				s.update() // that notes the file as it is now
			} else if c.new == "" {
				delete(m.Servers, "playwright")
				for _, repo := range m.Repos {
					delete(repo.Servers, "playwright")
				}
				s.save(m) // by hand
			}
			before, text := s.tree(s.home), s.read(file)
			agents := slices.DeleteFunc(slices.Clone(renderer.Agents), func(agent string) bool { return agent == c.agent })
			rep, id, err := s.setAgents("web-app", agents...)
			s.must(err)
			said := ""
			for _, a := range rep.Actions {
				if a.Path == file {
					said += a.Detail
				}
			}
			if id == "" || !strings.Contains(said, c.says) || !strings.Contains(said, "Only the backup has that now") {
				t.Fatalf("the work of the owner is gone, and nobody says where it is: %q, %q", id, said)
			}
			if gone { // the next update takes it out of the file again
				rec := s.backup(id)
				if saved := s.read(filepath.Join(s.state, "backups", id, rec.at(file).SnapshotRel)); saved != text {
					t.Errorf("the backup has: %s", saved)
				}
				return
			}
			s.takeBack(id)
			s.same("after the restore", s.tree(s.home), before)
		})
	}
}

// The look at the files comes before the first of them changes, and the last one can have its turn much later. What
// somebody saved in between was gone together with its only backup. Here that is the first question to Git after the look.
func TestAnAgentLeavesWithWorkOfTheLastMoment(t *testing.T) {
	for _, c := range []struct{ name, agent, file, says string }{
		{"an answer of Codex", "codex", ".codex/config.toml", "somebody changed the entry notion "},
		{"the file of the plugin", "agy", ".agents/plugins/mcpscope-repo/plugin.json", "somebody changed the file "},
	} {
		t.Run(c.name, func(t *testing.T) {
			s := newSandbox(t)
			s.save(catalog("notion"))
			web := s.newRepo("web-app")
			s.connect(web, with("notion"))
			old, file, saved := s.backup(s.last().ID).ID, filepath.Join(web, c.file), s.at("saved")
			text := s.read(file) + "\n[mcp_servers.notion.tools.search]\napproval_mode = \"approve\"\n"
			if c.agent != "codex" {
				text = strings.Replace(s.read(file), "{", "{\"author\": \"me\",", 1)
			}
			s.write(saved, text)
			git, err := exec.LookPath("git")
			s.must(err)
			s.write(s.at("bin/git"), fmt.Sprintf("#!/bin/sh\nfor r in '%s'/*/receipt.json; do\n  case $r in *'%s'*) ;; *) [ -f \"$r\" ] && [ -f '%s' ] && mv '%s' '%s' ;; esac\ndone\nexec '%s' \"$@\"\n", backupsRoot(s.state), old, saved, saved, file, git))
			s.must(os.Chmod(s.at("bin/git"), 0o755))
			t.Setenv("PATH", s.at("bin")+string(os.PathListSeparator)+os.Getenv("PATH"))

			rep, id, err := s.setAgents("web-app", slices.DeleteFunc(slices.Clone(renderer.Agents), func(agent string) bool { return agent == c.agent })...)
			s.must(err)
			said := ""
			for _, a := range rep.Actions {
				if a.Path == file {
					said += a.Detail
				}
			}
			if _, err := os.Stat(saved); err == nil {
				t.Fatal("nobody saved the file")
			}
			if id == "" || !strings.Contains(said, c.says) || !strings.Contains(said, "Only the backup has that now") {
				t.Fatalf("the work of the owner is gone, and nobody says where it is: %q, %q", id, said)
			}
			s.takeBack(id)
			if got := s.read(file); got != text {
				t.Errorf("after the restore: %s", got)
			}
		})
	}
}

// Codex can have saved an answer for a server that had left, and then the repository has no Codex for a while.
func TestAnAgentComesBackToAnAnswer(t *testing.T) {
	s := newSandbox(t)
	s.save(catalog("notion", "linear"))
	web := s.newRepo("web-app")
	s.connect(web, with("notion"), func(o *AdoptOptions) { o.Vendors = []string{"claude"} })
	file, answer := filepath.Join(web, ".codex/config.toml"), "[mcp_servers.linear.tools.search]\napproval_mode = \"approve\"\n"
	s.write(file, answer)
	rep, id, err := s.setAgents("web-app", "claude", "codex")
	s.must(err)
	if id == "" || strings.Contains(s.read(file), answer) || !slices.ContainsFunc(rep.Actions, func(a renderer.Action) bool {
		return a.Path == file && strings.Contains(a.Detail, "it loses what Codex saved about linear ") && strings.Contains(a.Detail, "Only the backup has that now")
	}) {
		t.Errorf("the answer is gone, and nobody says where it is: %q, %+v\n%s", id, rep.Actions, s.read(file))
	}
}

// The settings of Claude Code can be a link to a file in another place. The report names the file there, so nobody saw that
// the change in it was lost.
func TestAnAgentLeavesWithAChangeBehindALink(t *testing.T) {
	s := newSandbox(t)
	s.save(catalog("notion"))
	web := s.newRepo("web-app")
	s.write(filepath.Join(web, ".mcp.json"), `{"mcpServers": {}}`)
	s.git(web, "add", ".mcp.json")
	settings := s.at("dotfiles/claude.json")
	s.write(settings, `{"theme": "dark"}`)
	s.must(os.Symlink("dotfiles/claude.json", s.at(".claude.json")))
	s.connect(web, with("notion"), func(o *AdoptOptions) { o.ClaudeLocalFallback = true })
	s.edit("dotfiles/claude.json", `"mcpscope":{`, `"mcpscope":{"disabledTools":["search"],`)
	before := s.read(settings)
	rep, id, err := s.setAgents("web-app", "codex")
	s.must(err)
	if id == "" || !slices.ContainsFunc(rep.Actions, func(a renderer.Action) bool {
		return a.Path == settings && strings.Contains(a.Detail, "somebody changed the entry mcpscope ") && strings.Contains(a.Detail, "Only the backup has that now")
	}) {
		t.Fatalf("the change is gone, and nobody says where it is: %q, %+v", id, rep.Actions)
	}
	if s.takeBack(id); s.read(settings) != before {
		t.Errorf("after the restore: %s", s.read(settings))
	}
}

// A name for the owner's own way to MCPScope stays in the file of an agent that stays.
func TestAnAgentThatStaysLosesNothing(t *testing.T) {
	s := newSandbox(t)
	s.restricted()
	file := s.at("api-server/.agents/plugins/mcpscope-repo/mcp_config.json")
	s.write(file, strings.Replace(s.read(file), `"mcpServers": {`, `"mcpServers": {"my-notion": {"url": "http://127.0.0.1:8787/mcp/r/api-server/s/notion"},`, 1))
	rep, id, err := s.setAgents("web-app", "claude", "codex", "agy") // figma opens for Antigravity in both
	s.must(err)
	if text := s.read(file); id == "" || !strings.Contains(text, "my-notion") || !strings.Contains(text, "/s/figma") {
		t.Fatalf("%q, %s", id, text)
	}
	for _, a := range rep.Actions {
		if strings.Contains(a.Detail, "Only the backup") {
			t.Errorf("nothing is lost: %+v", a)
		}
	}
}

// restricted connects repositories that have figma, which only Claude Code and Codex may use so far. One
// of them has an agent that figma is closed for, and a worktree.
func (s *sandbox) restricted() {
	s.Helper()
	m := catalog("notion", "figma")
	figma := m.Servers["figma"]
	figma.Vendors = []string{"claude", "codex"}
	m.Servers["figma"] = figma
	for slug, agents := range map[string][]string{"web-app": {"claude", "codex"}, "api-server": {"agy", "claude"}, "docs-site": {"agy"}} {
		m.Repos[slug] = manifest.RepoConfig{Path: manifest.ContractHome(s.newRepo(slug)), Vendors: agents, Servers: on("figma")}
	}
	m.Repos["api-server"].Servers["notion"] = manifest.ServerToggle{Enabled: true}
	s.worktree(s.at("api-server"), "api-server-login")
	s.save(m)
	s.update()
}

// A server that opens for an agent does so in every repository. Only the backup closes it again.
func TestAServerThatOpenedForAnAgentClosesAgain(t *testing.T) {
	s := newSandbox(t)
	s.restricted()
	before := s.tree(s.home)

	_, id, err := s.setAgents("web-app", "claude", "codex", "agy")
	s.must(err)
	other := s.at("api-server/.agents/plugins/mcpscope-repo/mcp_config.json")
	if got := s.settings().Servers["figma"].Vendors; !slices.Equal(got, []string{"agy", "claude", "codex"}) || !strings.Contains(s.read(other), "/s/figma") {
		t.Fatalf("figma is for %v, and the other repository has %s", got, s.read(other))
	}
	after := s.tree(s.home)
	first := s.takeBack(id)
	s.same("after the restore", s.tree(s.home), before)
	second := s.takeBack(first.UndoBackupID)
	s.same("after the undo", s.tree(s.home), after)
	if len(first.Skipped)+len(second.Skipped) > 0 {
		t.Errorf("%q, %q", first.Skipped, second.Skipped)
	}

	// A repository that came later and uses it for that agent keeps it open.
	s.connect(s.newRepo("later"), with("figma"), func(o *AdoptOptions) { o.Vendors = []string{"agy"} })
	s.takeBack(id)
	if got := slices.Sorted(slices.Values(s.settings().Servers["figma"].Vendors)); !slices.Equal(got, []string{"agy", "claude", "codex"}) {
		t.Errorf("figma is only for %v, and later lost it", got)
	}
}

// Another repository keeps what happened in it since then, and one that is not connected any more gets
// nothing back.
func TestARestoreOfAgentsLeavesOtherRepositoriesAlone(t *testing.T) {
	s := newSandbox(t)
	s.restricted()
	_, id, err := s.setAgents("web-app", "claude", "codex", "agy")
	s.must(err)
	s.change(func(m *manifest.Manifest) {
		m.Repos["api-server"].Servers["notion"] = manifest.ServerToggle{Enabled: false}
	})
	mine := s.at("api-server/.agents/plugins/mcpscope-repo/mcp_config.json")
	s.write(mine, strings.Replace(s.read(mine), `"mcpServers": {`, `"mcpServers": { `+postgresEntry+`,`, 1))
	s.disconnect("docs-site", true)
	left := s.tree(s.at("docs-site"))

	if rep := s.takeBack(id); len(rep.Skipped) > 0 {
		t.Errorf("%q", rep.Skipped)
	}
	if text := s.read(mine); !strings.Contains(text, "postgres-mcp") || strings.Contains(text, "/s/figma") {
		t.Errorf("wrong file in the other repository: %s", text)
	}
	if s.settings().Repos["api-server"].Servers["notion"].Enabled {
		t.Error("a later switch is gone")
	}
	s.same("the repository that left", s.tree(s.at("docs-site")), left)
}

func TestSetAgentsIsAllOrNothing(t *testing.T) {
	s := newSandbox(t)
	s.spread("sentry", sentry)
	_, _, err := s.setAgents("web-app", "claude", "codex")
	s.must(err)
	git := s.at("web-app")
	s.write(s.at("web-app/.opencode/opencode.json"), `{"mcp": {"servers": {"figma": {"type": "local"}}}}`)
	s.git(git, "add", "-f", ".opencode/opencode.json")
	before := s.tree(s.home)

	rep, _, err := s.setAgents("web-app", "agy", "opencode") // Claude Code and Codex would leave
	if !errors.Is(err, renderer.ErrRefused) || rep == nil || !rep.Refused {
		t.Fatalf("Git shares the file of OpenCode: %+v, %v", rep, err)
	}
	s.same("after the refusal", s.tree(s.home), before)

	if os.Geteuid() == 0 {
		t.Skip("root can write everywhere")
	}
	s.must(os.Chmod(s.state, 0o500)) // the settings are the last thing to be written
	s.must(os.MkdirAll(s.at(".mcpscope/backups"), 0o700))
	_, _, err = s.setAgents("web-app", "agy")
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
	rep, _, err := s.setAgents("web-app", "claude")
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

// Somebody can have emptied or deleted a config file before taking its agent out. The exclude line still goes away, so
// the backup has to know the places of every leaving agent.
func TestAnAgentCanLeaveWhenItsConfigIsAlreadyEmpty(t *testing.T) {
	for name, edit := range map[string]func(s *sandbox, path string){
		"empty":   func(s *sandbox, path string) { s.write(path, "") },
		"deleted": func(s *sandbox, path string) { s.must(os.Remove(path)) },
	} {
		t.Run(name, func(t *testing.T) {
			s := newSandbox(t)
			s.save(catalog("notion"))
			web := s.newRepo("web-app")
			s.connect(web, with("notion"))
			edit(s, filepath.Join(web, ".codex", "config.toml"))
			if _, _, err := s.setAgents("web-app", "agy", "claude", "opencode"); err != nil {
				t.Fatalf("setAgents: %v", err)
			}
			if text := s.read(filepath.Join(web, ".git", "info", "exclude")); strings.Contains(text, "/.codex/config.toml") {
				t.Errorf("the exclude line stayed: %s", text)
			}
		})
	}
}
