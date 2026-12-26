package migrate

import (
	"maps"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/brandonwie/mcpscope/internal/manifest"
	"github.com/brandonwie/mcpscope/internal/renderer"
)

// laterSettings are what somebody can do with the settings of web-app after a change.
var laterSettings = map[string]func(m *manifest.Manifest){
	"nothing":         func(m *manifest.Manifest) {},
	"a server is off": func(m *manifest.Manifest) { setSwitch(m, "web-app", "notion", manifest.ServerToggle{}, true) },
	"a server is live": func(m *manifest.Manifest) {
		setSwitch(m, "web-app", "notion", manifest.ServerToggle{Enabled: true, Exposure: "gateway"}, true)
	},
	"a server left it": func(m *manifest.Manifest) { setSwitch(m, "web-app", "notion", manifest.ServerToggle{}, false) },
	"a server came": func(m *manifest.Manifest) {
		setSwitch(m, "web-app", "figma", manifest.ServerToggle{Enabled: true}, true)
	},
	"a server is gone": func(m *manifest.Manifest) {
		setSwitch(m, "web-app", "notion", manifest.ServerToggle{}, false)
		delete(m.Servers, "notion")
	},
	"an agent came": inWebApp(func(repo *manifest.RepoConfig) {
		repo.Vendors = slices.Sorted(slices.Values(append([]string{"opencode"}, repo.Vendors...)))
	}),
	"an agent left": inWebApp(func(repo *manifest.RepoConfig) {
		repo.Vendors = slices.DeleteFunc(slices.Clone(repo.Vendors), func(agent string) bool { return agent == "codex" })
	}),
	"without its worktrees": inWebApp(func(repo *manifest.RepoConfig) { repo.Worktrees = "none" }),
	"without the gateway":   inWebApp(func(repo *manifest.RepoConfig) { repo.Gateway = new(bool) }),
	"it has another name":   func(m *manifest.Manifest) { m.Repos["shop"] = m.Repos["web-app"]; delete(m.Repos, "web-app") },
	"it is disconnected":    func(m *manifest.Manifest) { delete(m.Repos, "web-app") },
}

func inWebApp(edit func(repo *manifest.RepoConfig)) func(m *manifest.Manifest) {
	return func(m *manifest.Manifest) {
		repo := m.Repos["web-app"]
		edit(&repo)
		m.Repos["web-app"] = repo
	}
}

// A restore put the whole old entry of a repository back. So it turned servers on again that somebody had turned off since
// then, and one that was removed came back, also when the change had not touched the settings at all. The settings have to
// be as if the change had never been there.
func TestARestoreLeavesLaterSettingsAlone(t *testing.T) {
	agents := func(agents ...string) func(*AdoptOptions) { return func(o *AdoptOptions) { o.Vendors = agents } }
	for what, change := range map[string][]func(*AdoptOptions){
		"other servers and agents": {with("linear"), agents("agy", "codex")},
		"no change":                nil,
		"read only":                {func(o *AdoptOptions) { o.ShadowOnly, o.Confirm = true, []string{"untrack"} }},
	} {
		s := newSandbox(t)
		s.save(catalog("notion", "linear", "sentry", "figma"))
		web := s.newRepo("web-app")
		s.connect(web, with("notion", "sentry"), agents("claude", "codex"))
		before := s.read(s.path)
		id := s.connect(web, change...).BackupID
		after := s.read(s.path)
		for name, later := range laterSettings {
			with := func(text string) *manifest.Manifest {
				s.write(s.path, text)
				m := s.settings()
				later(m)
				s.save(m)
				return m
			}
			want := with(before)
			if with(after); name != "nothing" && s.read(s.path) == after {
				continue // the change did that already
			}
			r, err := newRestoration(s.state, id)
			s.must(err)
			s.must(r.planSettings())
			if !sameManifest(r.next, want) {
				t.Errorf("%s and then %s\n got  %+v\n want %+v", what, name, r.next.Repos, want.Repos)
			}
			gone := []string{"Somebody disconnected ~/web-app after this change, so it stays disconnected."}
			if name != "it is disconnected" {
				gone = []string{}
			}
			if !slices.Equal(r.rep.Skipped, gone) {
				t.Errorf("%s and then %s: %q", what, name, r.rep.Skipped)
			}
		}
	}
}

// The backup of version 0.3 does not say what the connect did. MCPScope took the whole entry of today for its work, so a
// restore turned a server on again that somebody had turned off since then.
func TestARestoreOfVersion03LeavesLaterSettingsAlone(t *testing.T) {
	agents := func(agents ...string) func(*AdoptOptions) { return func(o *AdoptOptions) { o.Vendors = agents } }
	on, off, live := manifest.ServerToggle{Enabled: true}, manifest.ServerToggle{}, manifest.ServerToggle{Enabled: true, Exposure: "gateway"}
	s := newSandbox(t)
	s.save(catalog("notion", "linear", "sentry", "figma"))
	web := s.newRepo("web-app")
	s.connect(web, with("notion", "sentry", "linear"), agents("claude", "codex"))
	m := s.settings()
	setSwitch(m, "web-app", "linear", off, true) // the connect turns it on
	setSwitch(m, "web-app", "sentry", live, true)
	s.save(m)
	before := s.read(s.path)
	id := s.connect(web, with("notion", "linear", "sentry", "figma"), agents("agy", "codex")).BackupID
	s.asVersion03(id)
	s.editBackup(id, func(rec map[string]any, items []map[string]any) { // it saved only the files of the agents that it connected
		rec["items"] = slices.DeleteFunc(items, func(item map[string]any) bool { return item["vendor"] == "claude" })
	})
	m = s.settings()
	setSwitch(m, "web-app", "sentry", on, true) // it knew no live server here
	s.save(m)
	after := s.read(s.path)

	later := maps.Clone(laterSettings)
	delete(later, "a server came") // figma: below
	for name, toggle := range map[string]manifest.ServerToggle{"off": off, "live": live} {
		later["the new server is "+name] = func(m *manifest.Manifest) { setSwitch(m, "web-app", "figma", toggle, true) }
		later["the server that came back is "+name] = func(m *manifest.Manifest) { setSwitch(m, "web-app", "linear", toggle, true) }
	}
	for name, change := range later {
		s.write(s.path, before)
		want := s.settings()
		change(want)
		var says []string
		switch name {
		case "the new server is off": // it was not in the list before
			setSwitch(want, "web-app", "figma", off, false)
		case "the new server is live":
			says = []string{"figma stays live in ~/web-app, because nothing says whether this change turned it on."}
		case "the server that came back is live":
			says = []string{"linear stays live in ~/web-app, because nothing says whether this change turned it on."}
		case "it is disconnected":
			says = []string{"Somebody disconnected ~/web-app after this change, so it stays disconnected."}
		}
		s.write(s.path, after)
		m := s.settings()
		change(m)
		s.save(m)
		r, err := newRestoration(s.state, id)
		s.must(err)
		s.must(r.planSettings())
		if !sameManifest(r.next, want) {
			t.Errorf("%s\n got  %+v\n want %+v", name, r.next.Repos, want.Repos)
		}
		if !slices.Equal(r.rep.Skipped, append([]string{}, says...)) {
			t.Errorf("%s: %q", name, r.rep.Skipped)
		}
	}
}

// The files have to fit these settings, and MCPScope has to know them again after the undo.
func TestTheFilesFitLaterSettings(t *testing.T) {
	for _, name := range []string{"a server left it", "it is disconnected"} {
		t.Run(name, func(t *testing.T) {
			s := newSandbox(t)
			s.save(catalog("notion", "linear"))
			web := s.newRepo("web-app")
			file := filepath.Join(web, ".mcp.json")
			s.write(file, `{"mcpServers": {`+postgresEntry+`}}`)
			s.connect(web, with("notion"))
			id := s.connect(web, with("linear")).BackupID
			s.change(laterSettings[name])
			before := s.work()
			rep := s.restore(id)
			if text := s.read(file); strings.Contains(text, "/s/") || !strings.Contains(text, "postgres-mcp") {
				t.Errorf("%s", text)
			}
			check, err := renderer.Render(s.settings(), renderer.Options{StateDir: s.state, CheckOnly: true})
			if err != nil || check.Drifted || check.Refused {
				t.Errorf("the files do not fit the settings: %+v %v", check, err)
			}
			s.restore(rep.UndoBackupID)
			s.same("after the undo", s.work(), before)
		})
	}
}

// The restore of a connect does not touch the settings when somebody disconnected the folder since then. Its undo ended a
// connection that came after both.
func TestAnUndoLeavesAConnectionThatCameLater(t *testing.T) {
	s := newSandbox(t)
	s.save(catalog("notion", "linear"))
	web := s.newRepo("web-app")
	s.write(filepath.Join(web, ".mcp.json"), `{"mcpServers": {`+postgresEntry+`}}`)
	id := s.connect(web, with("notion")).BackupID
	s.disconnect("web-app", false)
	undo := s.restore(id).UndoBackupID
	s.connect(web, with("linear"))
	settings := s.settings()
	rep := s.restore(undo)
	if got := s.settings(); !sameManifest(got, settings) {
		t.Errorf("%q\n got  %+v\n want %+v", rep.Skipped, got.Repos, settings.Repos)
	}
	if text := s.read(filepath.Join(web, ".mcp.json")); !strings.Contains(text, "/s/linear") || strings.Contains(text, "/s/notion") {
		t.Errorf("wrong file: %s", text)
	}
}

// A server that somebody removed after a disconnect does not come back with its repository.
func TestARestoreOfADisconnectBringsNoRemovedServer(t *testing.T) {
	s := newSandbox(t)
	s.save(catalog("notion", "linear"))
	web := s.newRepo("web-app")
	s.connect(web, with("notion", "linear"))
	id := s.disconnect("web-app", true).BackupID
	s.remove("linear")
	rep := s.restore(id)
	if want := []string{"linear did not come back, because somebody removed it from MCPScope after this change."}; !slices.Equal(rep.Skipped, want) {
		t.Errorf("%q, want %q", rep.Skipped, want)
	}
	m := s.settings()
	if got := sortedKeys(m.Repos["web-app"].Servers); !slices.Equal(got, []string{"notion"}) || len(m.Servers) != 1 {
		t.Errorf("web-app has %q: %+v", got, m.Servers)
	}
	if text := s.read(filepath.Join(web, ".mcp.json")); !strings.Contains(text, "/s/notion") || strings.Contains(text, "/s/linear") {
		t.Errorf("wrong file: %s", text)
	}
}

// Each field of the settings goes back on its own.
func TestSettingsWithoutAChange(t *testing.T) {
	type fields = map[string]any
	for name, c := range map[string]struct{ before, after, now, want fields }{
		"nobody was there since":     {fields{"a": 1.0, "b": "x"}, fields{"a": 2.0, "c": true}, fields{"a": 2.0, "c": true}, fields{"a": 1.0, "b": "x"}},
		"somebody set one field":     {fields{"a": 1.0, "b": "x"}, fields{"a": 2.0, "b": "y"}, fields{"a": 3.0, "b": "y"}, fields{"a": 3.0, "b": "x"}},
		"somebody took one away":     {fields{"a": 1.0}, fields{"a": 2.0}, fields{}, fields{}},
		"somebody added one":         {fields{}, fields{"a": 2.0}, fields{"a": 2.0, "b": "x"}, fields{"b": "x"}},
		"it is as before already":    {fields{"a": 1.0}, fields{"a": 2.0}, fields{"a": 1.0}, fields{"a": 1.0}},
		"the change did not do that": {fields{"a": 1.0}, fields{"a": 1.0}, fields{"a": 2.0}, fields{"a": 2.0}},
	} {
		if got := undone(c.before, c.after, c.now); !sameJSON(got, c.want) {
			t.Errorf("%s: %v, want %v", name, got, c.want)
		}
	}
	for name, c := range map[string]struct {
		before, after, now, want string
		none                     bool
	}{
		"nobody was there since":         {"claude codex", "agy codex", "agy codex", "claude codex", false},
		"in another order":               {"codex claude", "agy codex", "codex agy", "codex claude", false},
		"one came":                       {"claude codex", "agy codex", "agy codex opencode", "claude codex opencode", false},
		"one left":                       {"claude codex", "agy codex", "agy", "claude", false},
		"it was read only":               {"", "claude", "claude codex", "codex", false},
		"it became read only":            {"claude", "", "codex", "claude codex", false},
		"it is read only now":            {"claude codex", "agy codex", "", "", false},
		"nothing would be left of these": {"codex", "agy codex", "agy", "", true},
	} {
		got, ok := agentsWithout(strings.Fields(c.before), strings.Fields(c.after), strings.Fields(c.now))
		if strings.Join(got, " ") != c.want || ok == c.none {
			t.Errorf("%s: %q %v, want %q", name, got, ok, c.want)
		}
	}
	list := manifest.RepoConfig{Servers: map[string]manifest.ServerToggle{"notion": {Enabled: true}}}
	if got := (&restoration{}).entryWithout(list, manifest.RepoConfig{}, manifest.RepoConfig{}); !sameJSON(got, list) {
		t.Errorf("an entry without a list of servers: %+v", got)
	}
}
