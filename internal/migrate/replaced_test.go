package migrate

import (
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/brandonwie/mcpscope/internal/manifest"
)

const ownNotion = `"notion": {"type": "http", "url": "https://notion.example/own"}`

// replacing connects a repository in which the owner had his own notion for each agent, and a linear in the older form
// of OpenCode. work are his files from before that.
func replacing(t *testing.T, change ...func(*AdoptOptions)) (s *sandbox, web string, work map[string]string, connect string) {
	t.Helper()
	s = newSandbox(t)
	m := withDirect()
	m.Servers["linear"] = catalog("linear").Servers["linear"]
	s.save(m)
	web = s.newRepo("web-app")
	s.write(filepath.Join(web, ".mcp.json"), `{"mcpServers": {"github": {"command": "gh-mcp"}, `+ownNotion+`, "postgres-local": {"command": "my-postgres"}}}`+"\n")
	s.write(filepath.Join(web, ".codex/config.toml"), "model = \"o3\"\n\n[mcp_servers.notion]\nurl = \"https://notion.example/own\"\n")
	s.write(filepath.Join(web, ".opencode/opencode.json"), `{"mcp": {"linear": {"type": "local", "command": ["my-linear"]}, "servers": {"notion": {"type": "remote", "url": "https://notion.example/own"}}}}`+"\n")
	s.write(filepath.Join(web, ".agents/plugins/mcpscope-repo/mcp_config.json"), `{"mcpServers": {"notion": {"serverUrl": "https://notion.example/own"}}}`+"\n")
	work = s.work()
	connect = s.connect(web, append([]func(*AdoptOptions){with("notion", "linear", "postgres-local"), takeover}, change...)...).BackupID
	return s, web, work, connect
}

// about returns the notes that have a word.
func about(notes []string, word string) []string {
	return slices.DeleteFunc(slices.Clone(notes), func(note string) bool { return !strings.Contains(note, word) })
}

// ownIn says for each config file of a folder whether the owner's notion is in it.
func (s *sandbox) ownIn(dir string) (has []string) {
	for _, rel := range []string{".mcp.json", ".codex/config.toml", ".opencode/opencode.json", ".agents/plugins/mcpscope-repo/mcp_config.json"} {
		if strings.Contains(s.read(filepath.Join(dir, rel)), "notion.example/own") {
			has = append(has, rel)
		}
	}
	return has
}

// A server that a connect replaced was gone after the disconnect, and nothing said that only a backup had it.
func TestReplacedServersComeBack(t *testing.T) {
	s, web, work, connect := replacing(t)
	connected := s.work()
	rep := s.disconnect("web-app", true)
	if len(s.ownIn(web)) != 4 || !strings.Contains(s.read(filepath.Join(web, ".mcp.json")), `"my-postgres"`) {
		t.Errorf("his notion is in %v", s.ownIn(web))
	}
	if len(rep.Left) != 1 || filepath.Base(rep.Left[0].Path) != "plugin.json" { // the servers in its folder need that
		t.Errorf("left %+v", rep.Left)
	}
	const back = "Your own servers are back: "
	if got := about(rep.Notes, back); len(got) != 1 || !strings.Contains(got[0], "notion in ") || !strings.Contains(got[0], "~/web-app/.mcp.json") || !strings.Contains(got[0], "postgres-local in ~/web-app/.mcp.json") {
		t.Errorf("%q", rep.Notes)
	}
	if got := about(rep.Notes, "mcpscope restore"); len(got) != 0 {
		t.Errorf("nothing is away: %q", got)
	}
	s.restore(rep.BackupID)
	s.same("after the undo", s.work(), connected)
	s.disconnect("web-app", true)
	s.restore(connect) // what is back already stays as it is
	s.same("after a restore of the connect", s.work(), work)
}

// What the owner did with such a server after the connect counts more than the backup.
func TestReplacedServersThatTheOwnerChanged(t *testing.T) {
	s, web, _, _ := replacing(t)
	file := filepath.Join(web, ".mcp.json")
	s.disconnect("web-app", true)
	s.edit("web-app/.mcp.json", ownNotion, `"sentry": {"command": "my-sentry"}`)
	s.connect(web, with("postgres-local"), takeover, func(o *AdoptOptions) { o.Vendors = []string{"claude"} })
	rep := s.disconnect("web-app", true)
	if text := s.read(file); strings.Contains(text, "notion") || !strings.Contains(text, "my-postgres") || !strings.Contains(text, "my-sentry") {
		t.Errorf("%s\n%q", text, rep.Notes)
	}
}

// Without a removal the entries of MCPScope stay in the files, so the disconnect has to name the way back.
func TestADisconnectNamesReplacedServers(t *testing.T) {
	s, web, work, connect := replacing(t)
	rep := s.disconnect("web-app", false)
	got := about(rep.Notes, "it is not back")
	got = append(got, about(rep.Notes, "they are not back")...)
	if len(got) != 1 || !strings.HasSuffix(got[0], "with: mcpscope restore "+connect) || !strings.Contains(got[0], "~/web-app/.codex/config.toml") {
		t.Fatalf("%q", rep.Notes)
	}
	if len(s.ownIn(web)) != 0 {
		t.Errorf("%v", s.ownIn(web))
	}
	s.restore(connect)
	s.same("after the restore", s.work(), work)
}

// A connect can also take servers out of the settings for all repositories. Other repositories can need that they
// stay away, so a disconnect only names them.
func TestADisconnectNamesPrunedServers(t *testing.T) {
	s := newSandbox(t)
	s.save(catalog("notion"))
	web := s.newRepo("web-app")
	s.write(s.at(".claude.json"), `{"mcpServers": {`+notionEntry+`}, "projects": {"`+web+`": {"mcpServers": {`+ownNotion+`}}}}`)
	id := s.connect(web, with("notion"), takeover, func(o *AdoptOptions) { o.PruneGlobal, o.Confirm = true, []string{"prune"} }).BackupID
	if text := s.read(s.at(".claude.json")); strings.Contains(text, "notion.") {
		t.Fatal(text)
	}
	rep := s.disconnect("web-app", true)
	text := s.read(s.at(".claude.json"))
	if !strings.Contains(text, "notion.example/own") || strings.Contains(text, "mcp.notion.com") {
		t.Errorf("only the one for this folder comes back by itself: %s", text)
	}
	want := "MCPScope took your own server out, and it is not back: notion in ~/.claude.json. Bring it back with: mcpscope restore " + id
	if !slices.Contains(rep.Notes, want) {
		t.Errorf("%q, want %q", rep.Notes, want)
	}
	s.restore(id)
	if text := s.read(s.at(".claude.json")); !strings.Contains(text, "mcp.notion.com") {
		t.Errorf("after the restore: %s", text)
	}
}

// An agent that leaves loses what MCPScope wrote for it. So it needs its own servers again.
func TestReplacedServersComeBackForAnAgentThatLeaves(t *testing.T) {
	leave := map[string]func(s *sandbox, web string) (notes []string, backupID string){
		"agents": func(s *sandbox, _ string) (notes []string, backupID string) {
			rep, id, err := s.setAgents("web-app", "codex", "agy")
			s.must(err)
			for _, a := range rep.Actions {
				notes = append(notes, a.Detail)
			}
			return notes, id
		},
		"adopt": func(s *sandbox, web string) (notes []string, backupID string) {
			rep := s.connect(web, func(o *AdoptOptions) { o.Vendors = []string{"codex", "agy"} })
			return rep.Notes, rep.BackupID
		},
	}
	for name, change := range leave {
		t.Run(name, func(t *testing.T) {
			s, web, _, _ := replacing(t)
			connected := s.work()
			notes, id := change(s, web)
			if got := s.ownIn(web); !slices.Equal(got, []string{".mcp.json", ".opencode/opencode.json"}) {
				t.Errorf("his notion is in %v", got)
			}
			if got := about(notes, "Your own servers are back: "); len(got) != 1 || strings.Contains(got[0], ".codex") {
				t.Errorf("%q", notes)
			}
			s.restore(id)
			s.same("after the undo", s.work(), connected)
		})
	}
}

// The end of a server for all repositories is the end of the entry that stood in the place of the owner's.
func TestARemovalGivesReplacedServersBack(t *testing.T) {
	s, web, _, _ := replacing(t)
	connected := s.work()
	rep := s.remove("notion")
	if len(s.ownIn(web)) != 4 || strings.Contains(s.read(filepath.Join(web, ".mcp.json")), "my-postgres") {
		t.Errorf("his notion is in %v", s.ownIn(web))
	}
	if got := about(rep.Skipped, "Your own server is back: notion in "); len(got) != 1 {
		t.Errorf("%q", rep.Skipped)
	}
	s.takeBack(rep.BackupID)
	s.same("after the undo", s.work(), connected)
}

// A worktree that leaves on its own gets the servers of its main folder. His own ones would be in the way there.
func TestReplacedServersOfAWorktree(t *testing.T) {
	s := newSandbox(t)
	s.save(catalog("notion"))
	web := s.newRepo("web-app")
	fix := s.worktree(web, "web-app-fix")
	s.connect(web, with("notion"))
	s.disconnect("web-app", true)
	s.write(filepath.Join(fix, ".mcp.json"), `{"mcpServers": {`+ownNotion+`}}`)
	s.connect(fix, with("notion"), takeover, func(o *AdoptOptions) { o.Confirm = []string{"worktree"} })
	s.connect(web, with("notion"))
	slug := connectedAt(s.settings(), fix)
	if rep := s.disconnect(slug, true); rep.WorktreeOf != "web-app" || len(rep.BlockedFiles) != 0 || len(s.ownIn(fix)) != 0 {
		t.Errorf("%+v\n%s", rep, s.read(filepath.Join(fix, ".mcp.json")))
	}
	s.disconnect("web-app", true)
	if len(s.ownIn(fix)) != 1 {
		t.Errorf("after the last disconnect: %s", s.read(filepath.Join(fix, ".mcp.json")))
	}
}

// Who starts over loses all repositories at once.
func TestAStartOverNamesReplacedServers(t *testing.T) {
	s, web, work, connect := replacing(t)
	var notes []string
	s.must(manifest.WithLock(s.path, func() (err error) {
		_, notes, err = StartOver(s.state, s.path, catalog("notion"))
		return err
	}))
	if got := about(notes, "mcpscope restore "+connect); len(got) != 1 || !strings.Contains(got[0], "notion in ") {
		t.Fatalf("%q", notes)
	}
	if got := about(notes, "Git ignores these files"); len(got) != 1 || !strings.Contains(got[0], "github in ~/web-app/.mcp.json") {
		t.Errorf("%q", notes)
	}
	s.restore(connect)
	s.same("after the restore", treeBelow(s.work(), web), treeBelow(work, web)) // the settings are the new ones
}

// The preview recorded a whole-file hash without saying which entries it replaced.
func TestReplacedServerFromPreview(t *testing.T) {
	s, web, _, id := replacing(t)
	s.editBackup(id, func(_ map[string]any, items []map[string]any) {
		for _, item := range items {
			if item["kind"] == "repo_stub" {
				delete(item, "by_entry")
				delete(item, "removed_entries")
				delete(item, "added_entries")
			}
		}
	})
	only, err := OnlyCopies(s.state)
	s.must(err)
	if !slices.Contains(only[id], "the server notion in ~/web-app/.mcp.json") {
		t.Fatalf("unprotected original: %v", only)
	}
	s.disconnect("web-app", true)
	if len(s.ownIn(web)) != 4 {
		t.Errorf("notion returned to %v", s.ownIn(web))
	}
}

func TestUndoRemovalAfterAnUnrelatedEdit(t *testing.T) {
	s, web, _, _ := replacing(t)
	id := s.remove("notion").BackupID
	s.edit("web-app/.mcp.json", "gh-mcp", "edited-command")
	s.takeBack(id)
	text := s.read(filepath.Join(web, ".mcp.json"))
	if !strings.Contains(text, "edited-command") || !strings.Contains(text, "/r/web-app/s/notion") || strings.Contains(text, "notion.example/own") {
		t.Error("the undo must restore the managed entry and preserve the unrelated edit")
	}
}
