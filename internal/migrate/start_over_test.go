package migrate

import (
	"fmt"
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/brandonwie/mcpscope/internal/manifest"
)

func (s *sandbox) startOver(m *manifest.Manifest) (id string) {
	s.Helper()
	s.must(manifest.WithLock(s.path, func() (err error) {
		id, _, err = StartOver(s.state, s.path, m)
		return err
	}))
	return id
}

func (s *sandbox) undo(id string) *RestoreReport {
	s.Helper()
	rep, err := Undo(s.state, id)
	s.must(err)
	return rep
}

func TestStartOverComesBackWordForWord(t *testing.T) {
	s := newSandbox(t)
	s.save(catalog("notion", "linear"))
	s.connect(s.newRepo("web-app"), with("notion"))
	s.connect(s.newRepo("api-server"), with("linear"))
	s.write(s.path, strings.Replace(s.read(s.path), "  ", "\t", 1)) // as a person can have it
	old := s.tree(s.home)
	id := s.startOver(catalog("notion"))
	started := s.tree(s.home)
	if len(s.settings().Repos) != 0 {
		t.Fatalf("not a start over: %+v", s.settings())
	}
	if rec := s.backup(id); rec.Kind != "start_over" || !strings.Contains(id, "-start-over-") {
		t.Errorf("%+v", rec)
	}

	rep := s.undo(id)
	s.same("after the restore", s.tree(s.home), old)
	if len(rep.Skipped)+len(rep.RemovedPaths) != 0 || len(rep.RestoredItems) != 1 || s.backup(id).RestoredAt == "" {
		t.Errorf("%+v", rep)
	}
	s.undo(rep.UndoBackupID)
	s.same("after the undo of the restore", s.tree(s.home), started)
	if s.backup(id).RestoredAt != "" {
		t.Error("the list says that the backup is restored")
	}
}

// When it stops before or after it saved the new settings, the old ones come back all the same: also the address of the
// service, the cache, and a server that has the same name in the new ones.
func TestStartOverThatStops(t *testing.T) {
	for _, saved := range []bool{false, true} {
		s := newSandbox(t)
		old := catalog("notion", "linear")
		old.Broker.BaseURL, old.Cache.MaxEntries = "http://127.0.0.1:18999", 9
		notion := old.Servers["notion"]
		notion.URL = "https://notion.example.com/mcp"
		old.Servers["notion"] = notion
		s.save(old)
		s.connect(s.newRepo("web-app"), with("notion"))
		before, settings := s.tree(s.home), s.read(s.path)
		id := s.startOver(catalog("notion"))
		s.editBackup(id, unfinished)
		if !saved {
			s.write(s.path, settings)
		}
		s.undo(id)
		s.same(fmt.Sprintf("the new settings were saved: %v", saved), s.tree(s.home), before)
	}
}

// Work with the new settings stays, and everything of the old ones comes back beside it.
func TestStartOverKeepsLaterWork(t *testing.T) {
	s := newSandbox(t)
	old := catalog("notion", "linear", "sentry")
	old.Cache.MaxEntries = 9
	s.save(old)
	web := s.newRepo("web-app")
	s.connect(web, with("notion", "linear"))
	s.connect(s.newRepo("api-server"), with("sentry"))
	shop := s.newRepo("one/shop")
	s.connect(shop, with("sentry"))
	started := catalog("notion", "figma")
	started.Servers["github"] = manifest.ServerConfig{Transport: "http", URL: "https://mcp.example.com/mcp", BrokerID: "sentry", AuthTier: "broker"}
	id := s.startOver(started)

	m := s.settings()
	changed := m.Servers["notion"]
	changed.CacheMode = "off"
	m.Servers["notion"] = changed
	m.Broker.BaseURL = "http://127.0.0.1:18787" // the usual port is taken
	m.Cache.Tier1TTLSec = 60
	s.save(m)
	s.connect(web, with("notion"))
	s.must(os.Rename(shop, shop+"-away")) // else its files keep the name
	s.connect(s.newRepo("two/shop"), with("figma"))
	s.must(os.Rename(shop+"-away", shop))
	s.connect(s.newRepo("mobile-app"), with("github"))
	rep := s.undo(id)
	m = s.settings()
	for slug, want := range map[string]string{"web-app": "notion", "api-server": "", "shop": "figma", "mobile-app": "github"} {
		repo, ok := m.Repos[slug]
		if _, has := repo.Servers[want]; !ok || want != "" && !has {
			t.Errorf("%s is %+v, want it with %q", slug, repo, want)
		}
	}
	if m.Repos["shop"].Path != "$HOME/two/shop" || m.Cache.MaxEntries != 9 || m.Cache.Tier1TTLSec != 60 || m.Servers["notion"].CacheMode != "off" || m.Broker.BaseURL != "http://127.0.0.1:18787" {
		t.Errorf("%+v", m)
	}
	if _, ok := m.Servers["figma"]; !ok {
		t.Error("shop lost its server")
	}
	s.says(rep, "The server notion stays as it is")
	s.says(rep, "~/web-app", "keeps the servers of today")
	s.says(rep, "~/one/shop did not come back", "the name shop belongs to ~/two/shop", "mcpscope adopt ~/one/shop")
	s.says(rep, "sentry did not come back", "github")

	before := s.tree(s.home)
	s.undo(rep.UndoBackupID)
	if got := s.settings(); len(got.Repos) != 3 || got.Cache.MaxEntries == 9 {
		t.Errorf("after the undo of the restore: %+v", got)
	}
	s.undo(rep.UndoBackupID) // twice is no harm
	s.undo(id)
	s.same("after a second restore", s.tree(s.home), before)
}

// What came with the new settings goes away with them, unless somebody uses it now.
func TestStartOverTakesTheNewSettingsBack(t *testing.T) {
	s := newSandbox(t)
	old := catalog("notion")
	old.Broker.BaseURL = "http://127.0.0.1:18787"
	s.save(old)
	started := catalog("linear", "sentry")
	started.Repos["docs-site"] = manifest.RepoConfig{Path: "$HOME/docs-site", Vendors: []string{"claude"}, Servers: map[string]manifest.ServerToggle{"sentry": {Enabled: true}}}
	id := s.startOver(started)
	s.connect(s.newRepo("web-app"), with("linear"))
	rep := s.undo(id)
	m := s.settings()
	if len(m.Repos) != 1 || len(m.Servers) != 2 || m.Servers["linear"].URL == "" || m.Servers["notion"].URL == "" || m.Broker.BaseURL != old.Broker.BaseURL {
		t.Errorf("%+v", m)
	}
	s.says(rep, "MCPScope still has the server linear, because web-app uses it")
}

// The entry of a repository comes back also when its files are gone, and then the servers look as if they
// were on.
func TestStartOverSaysWhenFilesAreMissing(t *testing.T) {
	s := newSandbox(t)
	s.save(catalog("notion"))
	web := s.newRepo("web-app")
	s.connect(web, with("notion"))
	s.connect(s.newRepo("api-server"), with("notion"))
	id := s.startOver(catalog("notion"))
	s.connect(web, with("notion"))
	_, err := Disconnect(DisconnectOptions{ManifestPath: s.path, StateDir: s.state, Slug: "web-app", Clean: true})
	s.must(err)
	rep := s.undo(id)
	if want := []string{"web-app has no up-to-date config files. Write them with: mcpscope render --repo web-app"}; !slices.Equal(rep.Skipped, want) || len(s.settings().Repos) != 2 {
		t.Errorf("%q, want %q", rep.Skipped, want)
	}
}

func TestStartOverWithDamagedSettings(t *testing.T) {
	s := newSandbox(t)
	s.save(catalog("notion"))
	id := s.startOver(catalog())
	s.write(s.path, "{")
	if _, err := Undo(s.state, id); err == nil || !strings.Contains(err.Error(), "mcpscope doctor") || s.read(s.path) != "{" {
		t.Errorf("the settings of today are lost: %v", err)
	}
	s.must(os.Remove(s.path))
	s.undo(id)
	if len(s.settings().Servers) != 1 {
		t.Errorf("%+v", s.settings())
	}
}

// Undo is the one function for all kinds of backups.
func TestUndoOfAConnect(t *testing.T) {
	s := newSandbox(t)
	s.save(catalog("notion"))
	web := s.newRepo("web-app")
	before := s.tree(web)
	rep := s.undo(s.connect(web, with("notion")).BackupID)
	s.same("after the undo", s.tree(web), before)
	if rep.UndoBackupID == "" || len(s.settings().Repos) > 0 {
		t.Errorf("%+v", rep)
	}
	if _, err := Undo(s.state, "../nonsense"); err == nil {
		t.Error("an ID is no path")
	}
}
