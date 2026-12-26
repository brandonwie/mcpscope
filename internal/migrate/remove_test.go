package migrate

import (
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/brandonwie/mcpscope/internal/manifest"
	"github.com/brandonwie/mcpscope/internal/oauth"
)

func (s *sandbox) remove(server string) *RemoveReport {
	s.Helper()
	rep, err := RemoveServer(RemoveOptions{ManifestPath: s.path, StateDir: s.state, Server: server})
	s.must(err)
	return rep
}

// takeBack restores a backup of any kind, as the command does.
func (s *sandbox) takeBack(id string) *RestoreReport {
	s.Helper()
	rep, err := RestoreBackup(s.state, id)
	s.must(err)
	return rep
}

// change edits the settings and writes the config files again.
func (s *sandbox) change(edit func(m *manifest.Manifest)) {
	s.Helper()
	m := s.settings()
	edit(m)
	s.save(m)
	s.update()
}

func on(names ...string) map[string]manifest.ServerToggle {
	list := map[string]manifest.ServerToggle{}
	for _, name := range names {
		list[name] = manifest.ServerToggle{Enabled: true}
	}
	return list
}

// spread connects four repositories that have one server in every way that there is: for all
// agents and with a worktree, live, read only, and off. Two files have work of the user in them.
func (s *sandbox) spread(name string, srv manifest.ServerConfig) {
	s.Helper()
	m := catalog("notion", "linear")
	m.Servers[name] = srv
	for slug, repo := range map[string]manifest.RepoConfig{
		"web-app":    {Vendors: []string{"agy", "claude", "codex", "opencode"}, Servers: on("notion", name)},
		"api-server": {Vendors: []string{"claude", "codex"}, Servers: map[string]manifest.ServerToggle{"notion": {Enabled: true}, name: {Enabled: true, Exposure: "gateway"}}},
		"docs-site":  {Vendors: []string{}, Servers: on(name)},
		"mobile-app": {Vendors: []string{"claude"}, Servers: map[string]manifest.ServerToggle{"linear": {Enabled: true}, name: {}}},
	} {
		repo.Path = manifest.ContractHome(s.newRepo(slug))
		m.Repos[slug] = repo
	}
	s.worktree(s.at("web-app"), "web-app-login")
	s.write(s.at("web-app/.mcp.json"), `{"mcpServers": {"figma": {"command": "figma-mcp"}}, "note": "mine"}`)
	s.write(s.at("api-server/.codex/config.toml"), "model = \"o3\"\n")
	s.save(m)
	s.update()
}

func (s *sandbox) at(rel string) string { return filepath.Join(s.home, rel) }

// entryOf finds a server in a config file, as an entry or in a command of MCPScope.
func entryOf(name string) *regexp.Regexp {
	name = regexp.QuoteMeta(name)
	return regexp.MustCompile(`"` + name + `"|/s/` + name + `\b|mcp_servers\.` + name + `\b`)
}

var sentry = catalog("sentry").Servers["sentry"]

// A removal changes the settings and the files of many repositories at once, so its backup has to
// bring all of them back, and the backup of that restore takes them away again.
func TestARemovalCanBeTakenBack(t *testing.T) {
	for name, srv := range map[string]manifest.ServerConfig{
		"sentry":         sentry,
		"playwright":     {Transport: "stdio", Command: "npx", Args: []string{"-y", "@playwright/mcp"}, AllowDaemonStdio: true},
		"postgres-local": {Transport: "stdio", Command: "postgres-mcp", StdioMode: "direct", AllowDaemonStdio: true},
	} {
		t.Run(name, func(t *testing.T) {
			s := newSandbox(t)
			s.spread(name, srv)
			before := s.tree(s.home)

			rep := s.remove(name)
			if want := []string{"api-server", "docs-site", "mobile-app", "web-app"}; !slices.Equal(rep.Repos, want) {
				t.Errorf("repositories: %v", rep.Repos)
			}
			if want := []string{"api-server", "docs-site", "web-app"}; !slices.Equal(rep.On, want) {
				t.Errorf("it was on in %v", rep.On)
			}
			if rep.Server != name || rep.DryRun || rep.SignedOut || rep.BackupID == "" || rep.Left == nil || len(rep.Left) > 0 {
				t.Errorf("%+v", rep)
			}
			removed := s.tree(s.home)
			had := regexp.MustCompile(`"had": \[[^]]*\]`) // the name stays there, for what an open Codex saves about the server later
			for path, text := range removed {
				if entryOf(name).MatchString(had.ReplaceAllString(text, "")) {
					t.Errorf("the server is still in %s:\n%s", path, text)
				}
			}
			if text := s.read(s.at("web-app/.mcp.json")); !strings.Contains(text, "figma-mcp") || !strings.Contains(text, `"note": "mine"`) || !strings.Contains(text, "notion") {
				t.Errorf("something else is gone: %s", text)
			}
			if rec := s.backup(rep.BackupID); rec.Kind != "remove" || rec.Server != name || rec.RepoSlug != "" || rec.CompletedAt == "" || !strings.Contains(rec.ID, "-remove-"+name+"-") {
				t.Errorf("wrong record: %+v", rec)
			}

			first := s.takeBack(rep.BackupID)
			s.same("after the restore", s.tree(s.home), before)
			if len(first.Skipped) > 0 || first.UndoBackupID == "" {
				t.Errorf("%+v", first)
			}
			second := s.takeBack(first.UndoBackupID)
			s.same("after the undo", s.tree(s.home), removed)
			if len(second.Skipped) > 0 || s.backup(rep.BackupID).RestoredAt != "" {
				t.Errorf("%+v", second)
			}
			s.takeBack(rep.BackupID)
			s.same("after one more restore", s.tree(s.home), before)
		})
	}
}

// The backup of a removal holds only what the removal changes.
func TestTheBackupOfARemovalNamesOnlyFilesThatChange(t *testing.T) {
	s := newSandbox(t)
	s.save(catalog("notion", "sentry"))
	s.connect(s.newRepo("web-app"), with("notion"), func(o *AdoptOptions) { o.Vendors = []string{"claude"} })
	s.connect(s.newRepo("api-server"), with("sentry"), func(o *AdoptOptions) { o.Vendors = []string{"codex"} })
	var files []string
	for _, item := range s.backup(s.remove("sentry").BackupID).Items {
		if item.Kind == "repo_stub" {
			files = append(files, item.OriginalPath)
		}
	}
	if want := []string{s.at("api-server/.codex/config.toml")}; !slices.Equal(files, want) {
		t.Errorf("got %v, want %v", files, want)
	}
}

func TestADryRunOfARemovalChangesNothing(t *testing.T) {
	s := newSandbox(t)
	s.spread("sentry", sentry)
	store := s.keys()
	s.must(store.Put(oauth.TokenRecord{ServerID: "sentry", UpstreamURL: sentry.URL, AccessToken: "signed-in"}))
	before := s.tree(s.home)
	rep, err := RemoveServer(RemoveOptions{ManifestPath: s.path, StateDir: s.state, Server: "sentry", DryRun: true})
	s.must(err)
	if !rep.DryRun || !rep.SignedOut || rep.BackupID != "" || len(rep.Repos) != 4 {
		t.Errorf("%+v", rep)
	}
	s.same("after the dry run", s.tree(s.home), before)
	if list, _ := ListBackups(s.state); len(list) != 0 {
		t.Errorf("backups: %+v", list)
	}
	if _, err := RemoveServer(RemoveOptions{ManifestPath: s.path, StateDir: s.state, Server: "figma"}); err == nil {
		t.Error("a server that MCPScope does not have")
	}
}

func (s *sandbox) keys() *oauth.Store {
	s.Helper()
	store, err := oauth.NewStore(s.state)
	s.must(err)
	return store
}

// The sign-in goes away for good, and no copy of it stays in a backup. The sign-ins of other
// servers stay, also those that came later.
func TestARemovalForgetsTheSignIn(t *testing.T) {
	s := newSandbox(t)
	s.spread("sentry", sentry)
	store := s.keys()
	s.must(store.Put(oauth.TokenRecord{ServerID: "sentry", UpstreamURL: "https://old.sentry.dev/mcp", AccessToken: "older"}))
	s.must(store.Put(oauth.TokenRecord{ServerID: "sentry", UpstreamURL: sentry.URL, AccessToken: "signed-in"}))
	notion := s.settings().Servers["notion"].URL
	s.must(store.Put(oauth.TokenRecord{ServerID: "notion", UpstreamURL: notion, AccessToken: "first"}))

	rep := s.remove("sentry")
	if !rep.SignedOut || rep.Key {
		t.Errorf("%+v", rep)
	}
	for _, url := range []string{sentry.URL, "https://old.sentry.dev/mcp"} {
		if _, ok := store.Get("sentry", url); ok {
			t.Errorf("the sign-in for %s is still there", url)
		}
	}
	rec := s.backup(rep.BackupID)
	if rec.item("vault") != nil || !rec.SignedOut {
		t.Errorf("the backup has the key store, or does not say that a sign-in is gone: %+v", rec)
	}
	s.must(store.Put(oauth.TokenRecord{ServerID: "notion", UpstreamURL: notion, AccessToken: "later"}))

	s.says(s.takeBack(rep.BackupID), "sign-in of sentry did not come back", "mcpscope login sentry")
	if _, ok := store.Get("sentry", sentry.URL); ok {
		t.Error("the sign-in came back")
	}
	if token, _ := store.Get("notion", notion); token.AccessToken != "later" {
		t.Errorf("the sign-in of another server changed: %q", token.AccessToken)
	}
	// Nothing to say when the owner has signed in again by then.
	s.remove("sentry")
	list, err := ListBackups(s.state)
	s.must(err)
	s.must(store.Put(oauth.TokenRecord{ServerID: "sentry", UpstreamURL: sentry.URL, AccessToken: "again"}))
	if rep := s.takeBack(list[0].ID); len(rep.Skipped) > 0 {
		t.Errorf("%q", rep.Skipped)
	}
}

// removeMeanwhile takes sentry out while another process has the lock of the key store and saves this account.
func (s *sandbox) removeMeanwhile(account oauth.TokenRecord) *RemoveReport {
	s.Helper()
	store := s.keys()
	locked, removed, saved := make(chan struct{}), make(chan struct{}), make(chan error, 1)
	go func() {
		saved <- store.WithWriteLock(func(w *oauth.Writer) error {
			close(locked)
			select {
			case <-removed:
			case <-time.After(200 * time.Millisecond): // the removal waits for this
			}
			none := func(oauth.TokenRecord) bool { return false }
			return w.Swap(none, []oauth.TokenRecord{account})
		})
	}()
	<-locked
	rep := s.remove("sentry")
	close(removed)
	s.must(<-saved)
	return rep
}

// The service can save a sign-in while the command takes the server out of the settings. Nobody would know of that account
// afterwards, so it goes too. The report and the restore say so.
func TestARemovalDuringTheEndOfASignIn(t *testing.T) {
	s := newSandbox(t)
	s.spread("sentry", sentry)
	rep := s.removeMeanwhile(oauth.TokenRecord{ServerID: "sentry", UpstreamURL: sentry.URL, AccessToken: "signed-in"})
	if _, there := s.keys().Get("sentry", sentry.URL); there {
		t.Error("the server is gone, and its sign-in is still there")
	}
	if !rep.SignedOut || !rep.SignIn || rep.Key {
		t.Errorf("the report does not name the sign-in: %+v", rep)
	}
	s.says(s.takeBack(rep.BackupID), "sign-in of sentry did not come back", "mcpscope login sentry")
}

// The same for a key that somebody saves at this moment. The backup has it, unless another server needs it too.
func TestARemovalWhileAKeyIsSaved(t *testing.T) {
	for name, shared := range map[string]bool{"a key of its own": false, "a key of two servers": true} {
		t.Run(name, func(t *testing.T) {
			s := newSandbox(t)
			s.save(catalog("notion"))
			global := s.at(".claude.json")
			s.write(global, `{}`)
			s.importSentry(global)
			if shared {
				s.change(func(m *manifest.Manifest) {
					second := m.Servers["sentry"]
					second.BrokerID = "sentry-eu"
					m.Servers["sentry-eu"] = second
				})
			}
			s.must(s.keys().DeleteHeader(sentryRef, sentry.URL))
			rep := s.removeMeanwhile(oauth.TokenRecord{ServerID: oauth.HeaderServerID(sentryRef), UpstreamURL: sentry.URL, AccessToken: "key-2"})
			if rep.Key == shared || rep.SignedOut == shared || (len(rep.SharedWith) > 0) != shared {
				t.Errorf("%+v", rep)
			}
			if _, there := s.keys().GetHeader(sentryRef, sentry.URL); there != shared {
				t.Errorf("the key is still there: %v, want %v", there, shared)
			}
			back := s.takeBack(rep.BackupID)
			if key, _ := s.keys().GetHeader(sentryRef, sentry.URL); key != "key-2" || len(back.Skipped) > 0 {
				t.Errorf("after the restore the key is %q, and it says %q", key, back.Skipped)
			}
		})
	}
}

// Somebody typed the key, and many services show a key only once. So the backup has it.
func TestARemovalKeepsTheKeyInTheBackup(t *testing.T) {
	s := newSandbox(t)
	s.save(catalog("notion"))
	global := s.at(".claude.json")
	s.write(global, `{"mcpServers": {}}`)
	s.importSentry(global)
	s.connect(s.newRepo("web-app"), with("notion", "sentry"))
	store := s.keys()
	url := s.settings().Servers["sentry"].URL
	notion := s.settings().Servers["notion"].URL
	s.must(store.Put(oauth.TokenRecord{ServerID: "notion", UpstreamURL: notion, AccessToken: "first"}))
	before := s.read(s.path)

	rep := s.remove("sentry")
	if !rep.SignedOut || !rep.Key {
		t.Errorf("%+v", rep)
	}
	if _, ok := store.GetHeader(sentryRef, url); ok {
		t.Error("the key is still there")
	}
	s.must(store.Put(oauth.TokenRecord{ServerID: "notion", UpstreamURL: notion, AccessToken: "later"}))
	back := s.takeBack(rep.BackupID)
	if key, _ := store.GetHeader(sentryRef, url); key != "key-1" || len(back.Skipped) > 0 {
		t.Errorf("the key did not come back: %q, %q", key, back.Skipped)
	}
	if token, _ := store.Get("notion", notion); token.AccessToken != "later" {
		t.Errorf("the sign-in of another server changed: %q", token.AccessToken)
	}
	if got := s.read(s.path); got != before {
		t.Errorf("the settings differ:\n%s", got)
	}
	s.takeBack(back.UndoBackupID)
	if _, ok := store.GetHeader(sentryRef, url); ok {
		t.Error("the undo left the key")
	}
	if _, there := s.settings().Servers["sentry"]; there {
		t.Error("the undo left the server")
	}
}

// opened returns every part of a backup that the key of the key store opens.
func (s *sandbox) opened(id string) (parts []*oauth.Store) {
	s.Helper()
	var file string
	s.must(s.keys().WithWriteLock(func(w *oauth.Writer) error { file = w.Path(); return nil }))
	s.must(filepath.WalkDir(filepath.Join(s.state, "backups", id), func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		dir := s.TempDir()
		vault := manifest.VaultDir(dir)
		s.write(filepath.Join(vault, filepath.Base(file)), s.read(path))
		s.must(os.Symlink(filepath.Join(filepath.Dir(file), "vault.key"), filepath.Join(vault, "vault.key")))
		if store, err := oauth.NewStore(dir); err == nil {
			parts = append(parts, store)
		}
		return nil
	}))
	return parts
}

// A key can take the place of a sign-in, which stays in the key store. Both go away with the server, and
// the backup has only the key: a sign-in that somebody ends later must not live on in a copy.
func TestTheBackupOfARemovalHasNoSignIns(t *testing.T) {
	s := newSandbox(t)
	s.save(catalog("notion"))
	s.write(s.at(".claude.json"), `{}`)
	s.importSentry(s.at(".claude.json"))
	store, notion := s.keys(), s.settings().Servers["notion"].URL
	s.must(store.Put(oauth.TokenRecord{ServerID: "notion", UpstreamURL: notion, AccessToken: "signed-in"}))
	s.must(store.Put(oauth.TokenRecord{ServerID: "sentry", UpstreamURL: sentry.URL, AccessToken: "from-before-the-key"}))

	rep := s.remove("sentry")
	if !rep.SignedOut || !rep.Key || !rep.SignIn || !s.backup(rep.BackupID).SignedOut {
		t.Errorf("the report does not say that both are gone: %+v", rep)
	}
	first := s.takeBack(rep.BackupID)
	s.says(first, "The sign-in that sentry had before its key did not come back", "mcpscope vault clear-headers sentry --sign-in", "mcpscope login sentry")
	second := s.takeBack(first.UndoBackupID) // this deletes the key again
	for name, id := range map[string]string{"the removal": rep.BackupID, "the undo of the restore": second.UndoBackupID} {
		keys := 0
		for _, part := range s.opened(id) {
			if key, _ := part.GetHeader(sentryRef, sentry.URL); key == "key-1" {
				keys++
			}
			for server, url := range map[string]string{"notion": notion, "sentry": sentry.URL} {
				if _, there := part.Get(server, url); there {
					t.Errorf("the backup of %s has the sign-in of %s", name, server)
				}
			}
		}
		if keys != 1 {
			t.Errorf("the backup of %s has the key %d times", name, keys)
		}
	}
	if parts := s.opened(first.UndoBackupID); len(parts) > 0 {
		t.Errorf("the restore deleted nothing, but its backup has %d parts of the key store", len(parts))
	}
	s.takeBack(second.UndoBackupID)
	if key, _ := store.GetHeader(sentryRef, sentry.URL); key != "key-1" {
		t.Errorf("the key did not come back again: %q", key)
	}
	if _, there := store.Get("notion", notion); !there {
		t.Error("the sign-in of another server is gone")
	}
}

// Without the key store MCPScope cannot forget a sign-in. The server can go all the same.
func TestARemovalWhenTheKeyStoreCannotBeRead(t *testing.T) {
	s := newSandbox(t)
	s.spread("sentry", sentry)
	s.must(s.keys().Put(oauth.TokenRecord{ServerID: "sentry", UpstreamURL: sentry.URL, AccessToken: "signed-in"}))
	vault := manifest.VaultDir(s.state)
	key, away := filepath.Join(vault, "vault.key"), s.at("vault.key")
	remove := func(dry bool, why string) {
		t.Helper()
		rep, err := RemoveServer(RemoveOptions{ManifestPath: s.path, StateDir: s.state, Server: "sentry", DryRun: dry})
		s.must(err)
		if rep.SignedOut || len(rep.Skipped) != 1 || !strings.HasPrefix(rep.Skipped[0], "MCPScope cannot read its key store, so a sign-in or a key of sentry stays in it: "+why) {
			t.Errorf("dry run %v: %+v", dry, rep)
		}
	}
	if os.Geteuid() != 0 { // root can read everything
		s.must(os.Chmod(vault, 0))
		remove(true, "MCPScope may not read its key store in ~/.mcpscope/vault. ")
		s.must(os.Chmod(vault, 0o700))
	}
	disk := s.at("disk")
	s.must(os.Rename(vault, disk+"-away"))
	s.must(os.Symlink(disk, vault))
	remove(true, "MCPScope cannot find its key store: ~/.mcpscope/vault is a link to ~/disk, and nothing is there now. ")
	s.must(os.Rename(disk+"-away", disk))
	s.must(os.Rename(key, away))
	for _, dry := range []bool{true, false} {
		remove(dry, "The key store in ~/.mcpscope/vault is damaged, ")
	}
	if _, known := s.settings().Servers["sentry"]; known {
		t.Error("the server is still there")
	}
	s.must(os.Rename(away, key))
	if _, there := s.keys().Get("sentry", sentry.URL); !there {
		t.Error("the sign-in is gone, and nobody said so")
	}
}

// Nobody signed in to this server, so its removal needs nothing of the key store, also when MCPScope may not write there. An
// account that would stay is another matter.
func TestARemovalWithoutTheRightToWriteKeys(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root can write everywhere")
	}
	for name, tc := range map[string]struct {
		accounts []string // the servers that somebody signed in to
		locked   string   // what nobody may write, in the folder of the key store
	}{
		"no account at all":          {nil, "."},
		"the account of another one": {[]string{"notion"}, "vault.lock"},
		"the account of this server": {[]string{"notion", "sentry"}, "vault.lock"},
		"one of an older address":    {[]string{"notion", "sentry-old"}, "vault.lock"},
	} {
		t.Run(name, func(t *testing.T) {
			s := newSandbox(t)
			s.spread("sentry", sentry)
			accounts := map[string]oauth.TokenRecord{
				"notion":     {ServerID: "notion", UpstreamURL: s.settings().Servers["notion"].URL, AccessToken: "signed-in"},
				"sentry":     {ServerID: "sentry", UpstreamURL: sentry.URL, AccessToken: "signed-in"},
				"sentry-old": {ServerID: "sentry", UpstreamURL: "https://old.sentry.dev/mcp", AccessToken: "older"},
			}
			store := s.keys()
			for _, account := range tc.accounts {
				s.must(store.Put(accounts[account]))
			}
			path := filepath.Join(manifest.VaultDir(s.state), tc.locked)
			info, err := os.Stat(path)
			s.must(err)
			s.must(os.Chmod(path, info.Mode().Perm()&0o500))
			t.Cleanup(func() { _ = os.Chmod(path, info.Mode()) })
			before := s.read(s.path)

			rep, err := RemoveServer(RemoveOptions{ManifestPath: s.path, StateDir: s.state, Server: "sentry"})
			if len(tc.accounts) > 1 {
				if err == nil || !strings.Contains(err.Error(), "chmod -R u+rwX") || s.read(s.path) != before {
					t.Errorf("an account of sentry stays, and the removal says %v", err)
				}
				return
			}
			s.must(err)
			if _, known := s.settings().Servers["sentry"]; known || rep.SignedOut {
				t.Errorf("sentry is still there: %v, %+v", known, rep)
			}
			if len(tc.accounts) == 0 { // the restore of a removal needs no key store then either
				s.takeBack(rep.BackupID)
				if s.read(s.path) != before {
					t.Error("sentry did not come back")
				}
			}
		})
	}
}

// Two servers can use one key, and a server without a sign-in of MCPScope can have the ID of one.
func TestARemovalLeavesTheAccountOfAnotherServer(t *testing.T) {
	s := newSandbox(t)
	s.save(catalog("notion"))
	global := s.at(".claude.json")
	s.write(global, `{}`)
	s.importSentry(global)
	s.change(func(m *manifest.Manifest) {
		second := m.Servers["sentry"]
		second.BrokerID = "sentry-eu"
		m.Servers["sentry-eu"] = second
		m.Servers["github"] = manifest.ServerConfig{Transport: "http", URL: "https://api.github.com/mcp", AuthTier: "vendor_managed"}
		m.Servers["github-work"] = manifest.ServerConfig{Transport: "http", URL: "https://api.github.com/mcp", BrokerID: "github"}
	})
	store := s.keys()
	s.must(store.Put(oauth.TokenRecord{ServerID: "github", UpstreamURL: "https://api.github.com/mcp", AccessToken: "signed-in"}))

	if rep := s.remove("sentry"); rep.SignedOut || !slices.Equal(rep.SharedWith, []string{"sentry-eu"}) {
		t.Errorf("%+v", rep)
	}
	if _, ok := store.GetHeader(sentryRef, sentry.URL); !ok {
		t.Error("the other server lost its key")
	}
	if rep := s.remove("github"); rep.SignedOut {
		t.Errorf("%+v", rep)
	}
	if _, ok := store.Get("github", "https://api.github.com/mcp"); !ok {
		t.Error("the other server lost its sign-in")
	}
	if rep := s.remove("sentry-eu"); !rep.SignedOut || len(rep.SharedWith) > 0 {
		t.Errorf("%+v", rep)
	}
}

// A removal that fails in the middle leaves everything as it was, also in the repositories that it
// was done with.
func TestARemovalIsAllOrNothing(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root can write everywhere")
	}
	for name, closed := range map[string]string{
		"a config file": "web-app/.codex", // the last of four repositories
		"the settings":  ".mcpscope",
		"the key store": ".mcpscope/vault",
	} {
		t.Run(name, func(t *testing.T) {
			s := newSandbox(t)
			s.keyed()
			s.must(s.keys().Put(oauth.TokenRecord{ServerID: "sentry", UpstreamURL: sentry.URL, AccessToken: "signed-in"}))
			s.must(os.MkdirAll(filepath.Join(s.state, "backups"), 0o700))
			s.must(manifest.WithLock(s.path, func() error { return nil })) // makes the file of the lock
			before := s.tree(s.home)
			mode := before[s.at(closed)]
			s.must(os.Chmod(s.at(closed), 0o500))
			_, err := RemoveServer(RemoveOptions{ManifestPath: s.path, StateDir: s.state, Server: "sentry"})
			s.must(os.Chmod(s.at(closed), 0o755))
			if strings.HasPrefix(mode, "drwx------") {
				s.must(os.Chmod(s.at(closed), 0o700))
			}
			if err == nil {
				t.Fatal("it could not write, and said nothing")
			}
			if !strings.Contains(err.Error(), "rolled back") {
				t.Errorf("the error does not say what happened: %v", err)
			}
			s.same("after the failure", s.tree(s.home), before)
			if token, ok := s.keys().Get("sentry", sentry.URL); !ok || token.AccessToken != "signed-in" {
				t.Error("the sign-in is lost")
			}
			if key, _ := s.keys().GetHeader(sentryRef, sentry.URL); key != "key-1" {
				t.Error("the key is lost")
			}
		})
	}
}

// Everything that happens between a removal and its restore stays.
func TestRestoreOfARemovalKeepsLaterWork(t *testing.T) {
	s := newSandbox(t)
	s.spread("sentry", sentry)
	id := s.remove("sentry").BackupID

	s.connect(s.newRepo("later"), with("notion"))
	s.change(func(m *manifest.Manifest) {
		m.Repos["web-app"].Servers["linear"] = manifest.ServerToggle{Enabled: true}
		m.Repos["web-app"].Servers["notion"] = manifest.ServerToggle{Enabled: false}
		m.Servers["figma"] = catalog("figma").Servers["figma"]
	})
	mine := s.at("web-app/.mcp.json")
	s.write(mine, strings.Replace(s.read(mine), `"note": "mine"`, `"note": "changed"`, 1))
	s.write(s.at("api-server/.codex/config.toml"), "model = \"o4\"\n"+s.read(s.at("api-server/.codex/config.toml")))
	later := s.settings()

	s.takeBack(id)
	m := s.settings()
	if !m.Repos["web-app"].Servers["linear"].Enabled || m.Repos["web-app"].Servers["notion"].Enabled || m.Servers["figma"].URL == "" || !reflect.DeepEqual(m.Repos["later"], later.Repos["later"]) {
		t.Errorf("a later change is gone: %+v", m)
	}
	if !m.Repos["web-app"].Servers["sentry"].Enabled || m.Repos["api-server"].Servers["sentry"].Exposure != "gateway" || !m.Repos["docs-site"].Servers["sentry"].Enabled || m.Repos["mobile-app"].Servers["sentry"].Enabled {
		t.Errorf("the switches did not come back: %+v", m.Repos)
	}
	text := s.read(mine)
	for _, want := range []string{`"note": "changed"`, "figma-mcp", "/s/linear", "/s/sentry"} {
		if !strings.Contains(text, want) {
			t.Errorf("no %s in %s", want, text)
		}
	}
	if text := s.read(s.at("api-server/.codex/config.toml")); !strings.Contains(text, `model = "o4"`) {
		t.Errorf("a later edit is gone: %s", text)
	}
	if text := s.read(s.at("web-app-login/.mcp.json")); !strings.Contains(text, "/s/sentry") {
		t.Errorf("the worktree did not get the server: %s", text)
	}
	// MCPScope still knows its entry, so it can take it out again.
	s.remove("sentry")
	if text := s.read(mine); entryOf("sentry").MatchString(text) || !strings.Contains(text, "figma-mcp") {
		t.Errorf("wrong file after one more removal: %s", text)
	}
}

func TestRestoreOfARemovalSaysWhatItLeavesAlone(t *testing.T) {
	t.Run("a repository that is not connected any more", func(t *testing.T) {
		s := newSandbox(t)
		s.spread("sentry", sentry)
		id := s.remove("sentry").BackupID
		s.disconnect("web-app", true)
		files := s.tree(s.at("web-app"))
		s.says(s.takeBack(id), "web-app is not connected any more", "sentry")
		s.same("the repository that left", s.tree(s.at("web-app")), files)
		if m := s.settings(); len(m.Repos) != 3 || !m.Repos["api-server"].Servers["sentry"].Enabled {
			t.Errorf("%+v", m.Repos)
		}
	})
	t.Run("a repository with another name", func(t *testing.T) {
		s := newSandbox(t)
		s.spread("sentry", sentry)
		id := s.remove("sentry").BackupID
		s.disconnect("web-app", true)
		s.connect(s.at("web-app"), with("notion"), func(o *AdoptOptions) { o.Slug = "shop" })
		if rep := s.takeBack(id); len(rep.Skipped) > 0 {
			t.Errorf("%q", rep.Skipped)
		}
		if text := s.read(s.at("web-app/.mcp.json")); !strings.Contains(text, "/mcp/r/shop/s/sentry") {
			t.Errorf("wrong file: %s", text)
		}
	})
	t.Run("agents that the server is closed for", func(t *testing.T) {
		s := newSandbox(t)
		only := sentry
		only.Vendors = []string{"claude", "codex"}
		s.save(catalog("notion"))
		s.change(func(m *manifest.Manifest) {
			m.Servers["sentry"] = only
			m.Repos["web-app"] = manifest.RepoConfig{Path: manifest.ContractHome(s.newRepo("web-app")), Vendors: []string{"claude"}, Servers: map[string]manifest.ServerToggle{"sentry": {Enabled: true, Exposure: "gateway"}}}
		})
		id := s.remove("sentry").BackupID
		s.change(func(m *manifest.Manifest) {
			web := m.Repos["web-app"]
			web.Vendors = []string{"claude", "opencode"}
			m.Repos["web-app"] = web
		})
		s.says(s.takeBack(id), "sentry", "web-app", "new sessions")
		if toggle := s.settings().Repos["web-app"].Servers["sentry"]; !toggle.Enabled || toggle.EffectiveExposure() != "native" {
			t.Errorf("%+v", toggle)
		}
	})
	t.Run("a file that Git shares now", func(t *testing.T) {
		s := newSandbox(t)
		s.spread("sentry", sentry)
		id := s.remove("sentry").BackupID
		s.git(s.at("mobile-app"), "add", "-f", ".mcp.json")
		shared := s.read(s.at("mobile-app/.mcp.json"))
		s.says(s.takeBack(id), "~/mobile-app/.mcp.json", "Git", "Repair it with: git -C ~/mobile-app rm --cached -f .mcp.json && mcpscope adopt ~/mobile-app")
		if got := s.read(s.at("mobile-app/.mcp.json")); got != shared {
			t.Errorf("a file that Git shares changed: %s", got)
		}
	})
	t.Run("the undo of a restore when the server is used elsewhere", func(t *testing.T) {
		s := newSandbox(t)
		s.spread("sentry", sentry)
		undo := s.takeBack(s.remove("sentry").BackupID).UndoBackupID
		s.connect(s.newRepo("later"), with("sentry"))
		s.says(s.takeBack(undo), "sentry", "later uses it")
		if m := s.settings(); !slices.Equal(usersOf(m, "sentry"), []string{"later"}) {
			t.Errorf("it is in %v", usersOf(m, "sentry"))
		}
		if text := s.read(s.at("web-app/.mcp.json")); entryOf("sentry").MatchString(text) {
			t.Errorf("the entry is still there: %s", text)
		}
	})
	t.Run("the undo of a restore when the server changed", func(t *testing.T) {
		s := newSandbox(t)
		s.spread("sentry", sentry)
		undo := s.takeBack(s.remove("sentry").BackupID).UndoBackupID
		s.change(func(m *manifest.Manifest) {
			srv := m.Servers["sentry"]
			srv.CacheMode = "off"
			m.Servers["sentry"] = srv
		})
		s.says(s.takeBack(undo), "sentry", "its settings changed since then")
		if m := s.settings(); m.Servers["sentry"].CacheMode != "off" || len(usersOf(m, "sentry")) > 0 {
			t.Errorf("%+v", m)
		}
	})
	t.Run("the undo of a restore when the key changed", func(t *testing.T) {
		s := newSandbox(t)
		s.save(catalog("notion"))
		s.write(s.at(".claude.json"), `{}`)
		s.importSentry(s.at(".claude.json"))
		undo := s.takeBack(s.remove("sentry").BackupID).UndoBackupID
		s.editBackup(undo, func(rec map[string]any, _ []map[string]any) { rec["completed_at"] = "2020-01-01T00:00:00Z" }) // long ago
		s.must(s.keys().PutHeader(sentryRef, sentry.URL, "key-2"))
		s.says(s.takeBack(undo), "sentry", "its key changed since then")
		if key, _ := s.keys().GetHeader(sentryRef, sentry.URL); key != "key-2" || s.settings().Servers["sentry"].URL == "" {
			t.Errorf("the key is %q, and the server is %+v", key, s.settings().Servers["sentry"])
		}
	})
	t.Run("the undo of a restore when the server is gone", func(t *testing.T) {
		s := newSandbox(t)
		s.spread("sentry", sentry)
		undo := s.takeBack(s.remove("sentry").BackupID).UndoBackupID
		s.remove("sentry")
		before := s.read(s.path)
		s.takeBack(undo)
		if got := s.read(s.path); got != before {
			t.Errorf("the settings changed: %s", got)
		}
	})
}

// Two servers cannot have one name or one address in MCPScope. Then nothing comes back, and the
// error says what to do.
func TestRestoreOfARemovalWhenTheNameIsTaken(t *testing.T) {
	for name, tc := range map[string]struct {
		add  manifest.ServerConfig
		as   string
		says string
	}{
		"name":    {manifest.ServerConfig{Transport: "http", URL: "https://sentry.example.com/mcp"}, "sentry", "another server called sentry now"},
		"address": {manifest.ServerConfig{Transport: "http", URL: "https://sentry.example.com/mcp", BrokerID: "sentry"}, "sentry-eu", "sentry-eu has the address of sentry"},
	} {
		t.Run(name, func(t *testing.T) {
			s := newSandbox(t)
			s.spread("sentry", sentry)
			id := s.remove("sentry").BackupID
			s.change(func(m *manifest.Manifest) { m.Servers[tc.as] = tc.add })
			before := s.tree(s.home)
			_, err := RestoreBackup(s.state, id)
			if err == nil || !strings.Contains(err.Error(), tc.says) || !strings.Contains(err.Error(), "nothing was restored") || !strings.Contains(err.Error(), "mcpscope remove "+tc.as) {
				t.Errorf("%v", err)
			}
			s.same("after the refusal", s.tree(s.home), before)
		})
	}
}

// A file that MCPScope may not edit does not keep the server in MCPScope. The report names it with
// the way to repair it.
func TestARemovalSaysWhichFilesStay(t *testing.T) {
	s := newSandbox(t)
	s.spread("sentry", sentry)
	edited, tracked := s.at("web-app/.mcp.json"), s.at("mobile-app/.mcp.json")
	s.write(edited, strings.Replace(s.read(edited), "{", "{ // my note", 1)) // MCPScope would lose the comment
	s.git(s.at("mobile-app"), "add", "-f", ".mcp.json")
	files := map[string]string{edited: s.read(edited), tracked: s.read(tracked)}

	dry, err := RemoveServer(RemoveOptions{ManifestPath: s.path, StateDir: s.state, Server: "sentry", DryRun: true})
	s.must(err)
	rep := s.remove("sentry")
	if !reflect.DeepEqual(dry.Left, rep.Left) {
		t.Errorf("the dry run says %+v, the removal %+v", dry.Left, rep.Left)
	}
	if len(rep.Left) != 2 || rep.Left[0].Path != tracked || rep.Left[1].Path != edited || !strings.Contains(rep.Left[0].Reason, "Git") {
		t.Errorf("%+v", rep.Left)
	}
	for path, text := range files {
		if got := s.read(path); got != text {
			t.Errorf("%s changed: %s", path, got)
		}
	}
	if m := s.settings(); m.Servers["sentry"].URL != "" || len(usersOf(m, "sentry")) > 0 {
		t.Error("one file in the way kept the server")
	}
	for _, rel := range []string{"web-app/.codex/config.toml", "web-app-login/.mcp.json"} {
		if text := s.read(s.at(rel)); entryOf("sentry").MatchString(text) {
			t.Errorf("one file in the way kept others from being changed: %s", text)
		}
	}
	s.takeBack(rep.BackupID) // the files still have the entry, and MCPScope still knows them
	for path, text := range files {
		if got := s.read(path); got != text {
			t.Errorf("%s changed: %s", path, got)
		}
	}
}

// An entry that the user changed so far that it is not MCPScope's any more stays.
func TestARemovalLeavesAnEntryThatTheUserMadeTheirOwn(t *testing.T) {
	s := newSandbox(t)
	s.spread("postgres-local", manifest.ServerConfig{Transport: "stdio", Command: "postgres-mcp", StdioMode: "direct", AllowDaemonStdio: true})
	path := s.at("web-app/.mcp.json")
	text := s.read(path)
	i := strings.Index(text, "postgres-mcp")
	s.write(path, text[:i]+"my-postgres"+text[i+len("postgres-mcp"):])
	dry, err := RemoveServer(RemoveOptions{ManifestPath: s.path, StateDir: s.state, Server: "postgres-local", DryRun: true})
	s.must(err)
	rep := s.remove("postgres-local")
	if len(rep.Left) != 1 || rep.Left[0].Path != path || !strings.Contains(rep.Left[0].Reason, "kept the entry postgres-local") || !reflect.DeepEqual(dry.Left, rep.Left) {
		t.Errorf("the dry run says %+v, the removal %+v", dry.Left, rep.Left)
	}
	if got := s.read(path); !strings.Contains(got, "my-postgres") {
		t.Errorf("the entry of the user is gone: %s", got)
	}
}

// The entries of a repository that shares its .mcp.json are in Claude Code's own settings, which
// Claude Code writes all day. Some people keep them with their dotfiles and have a link there.
func TestARemovalInClaudeCodesOwnSettings(t *testing.T) {
	for name, linked := range map[string]bool{"a file": false, "a link": true} {
		t.Run(name, func(t *testing.T) {
			s := newSandbox(t)
			web := s.newRepo("web-app")
			s.write(filepath.Join(web, ".mcp.json"), `{"mcpServers": {"figma": {"command": "figma-mcp"}}}`)
			s.git(web, "add", ".mcp.json")
			claude := s.at(".claude.json")
			if linked {
				s.must(os.Mkdir(s.at("dotfiles"), 0o755))
				s.must(os.Symlink(s.at("dotfiles/claude.json"), claude))
			}
			s.must(os.WriteFile(claude, []byte(`{"numStartups": 1}`), 0o600)) // through the link
			s.save(catalog("notion", "sentry"))
			s.connect(web, with("notion", "sentry"), func(o *AdoptOptions) { o.ClaudeLocalFallback, o.Vendors = true, []string{"claude"} })
			if text := s.read(claude); !strings.Contains(text, "/s/sentry") {
				t.Fatalf("no entry: %s", text)
			}
			rep := s.remove("sentry")
			if text := s.read(claude); strings.Contains(text, "/s/sentry") || !strings.Contains(text, "/s/notion") || len(rep.Left) > 0 {
				t.Errorf("wrong entries: %s, and the report says %+v", text, rep.Left)
			}
			s.must(os.WriteFile(claude, []byte(strings.Replace(s.read(claude), `"numStartups": 1`, `"numStartups": 2`, 1)), 0o600))
			s.takeBack(rep.BackupID)
			if text := s.read(claude); !strings.Contains(text, "/s/sentry") || !strings.Contains(text, `"numStartups": 2`) {
				t.Errorf("wrong entries: %s", text)
			}
		})
	}
}

// A folder can be gone, or lie on a disk that is not there.
func TestARemovalWithoutTheFolder(t *testing.T) {
	s := newSandbox(t)
	s.spread("sentry", sentry)
	s.must(os.Rename(s.at("api-server"), s.at("moved")))
	rep := s.remove("sentry")
	if len(rep.Repos) != 4 || len(rep.Left) > 0 || len(usersOf(s.settings(), "sentry")) > 0 {
		t.Errorf("%+v", rep)
	}
	s.takeBack(rep.BackupID)
	if !s.settings().Repos["api-server"].Servers["sentry"].Enabled {
		t.Error("the switch did not come back")
	}
}

// serverChanges are the changes that are about one server or its agents, each in repositories that it needs.
var serverChanges = map[string]func(s *sandbox) (change func() error){
	"a removal": func(s *sandbox) func() error {
		s.keyed()
		return func() error {
			_, err := RemoveServer(RemoveOptions{ManifestPath: s.path, StateDir: s.state, Server: "sentry"})
			return err
		}
	},
	"the restore of a removal": func(s *sandbox) func() error {
		s.keyed()
		id := s.remove("sentry").BackupID
		return func() error { _, err := RestoreBackup(s.state, id); return err }
	},
	"other agents": func(s *sandbox) func() error {
		s.restricted()
		return func() error { _, _, err := s.setAgents("web-app", "agy"); return err }
	},
}

// Such a change can stop between any two steps, such as by a power cut, and then its backup takes back what
// was done. When a step fails, everything goes back at once.
func TestAChangeOfAServerThatStopsOrFails(t *testing.T) {
	for name, prepare := range serverChanges {
		t.Run(name, func(t *testing.T) {
			s := newSandbox(t)
			change := prepare(s)
			look := func() map[string]string {
				files := s.work()
				delete(files, filepath.Join(manifest.VaultDir(s.state), "tokens.enc")) // it differs after each write
				return files
			}
			key := func() string { value, _ := s.keys().GetHeader(sentryRef, sentry.URL); return value }
			had := key() // to open the key store creates it
			before := look()
			step, stopped := 0, true
			for ; stopped; step++ { // each one begins where the last one ended
				stopped = s.stopAt(step, func() { s.must(change()) })
				s.hidden("after the stop", s.at("web-app"), s.at("api-server"))
				last := s.last()
				if (last.CompletedAt == "") != stopped {
					t.Errorf("%+v", last)
				}
				rep := s.takeBack(last.ID)
				if len(rep.Skipped) > 0 {
					t.Errorf("%q", rep.Skipped)
				}
				s.same("after the stop and a restore", look(), before)
				s.forget(last.ID, rep.UndoBackupID)

				backups, err := ListBackups(s.state)
				s.must(err)
				if err := s.failAt(step, change); stopped {
					s.mentions(err, "nothing was changed", "the disk is full")
					s.same("after the error", look(), before)
					if now, err := ListBackups(s.state); err != nil || len(now) != len(backups) {
						t.Errorf("the change failed, but its backup stays: %+v, %v", now, err)
					}
				}
				if stopped && key() != had {
					t.Errorf("the key is %q and was %q", key(), had)
				}
				if t.Failed() {
					t.Fatalf("stopped before step %d", step)
				}
			}
			if step < 3 {
				t.Errorf("the change has %d steps, so this test saw no stop in the middle", step-1)
			}
		})
	}
}

// keyed connects repositories that have a server with a stored key.
func (s *sandbox) keyed() {
	s.Helper()
	srv := sentry
	srv.AuthTier, srv.Headers = "vaulted_header", map[string]string{"X-Api-Key": sentryRef}
	s.spread("sentry", srv)
	s.must(s.keys().PutHeader(sentryRef, sentry.URL, "key-1"))
}

// Some people keep manifest.json with their dotfiles and link it into the folder of MCPScope. A backup
// then has the settings behind the link. A restore took them for empty ones, and servers were gone.
func TestRestoreWithLinkedSettings(t *testing.T) {
	for name, change := range map[string]func(s *sandbox) (id string){
		"a removal":    func(s *sandbox) string { return s.remove("sentry").BackupID },
		"a disconnect": func(s *sandbox) string { return s.disconnect("web-app", true).BackupID },
	} {
		t.Run(name, func(t *testing.T) {
			s := newSandbox(t)
			s.spread("sentry", sentry)
			dotfiles := s.at("dotfiles/manifest.json")
			s.must(os.MkdirAll(filepath.Dir(dotfiles), 0o755))
			s.must(os.Rename(s.path, dotfiles))
			s.must(os.Symlink(dotfiles, s.path))
			before, files := s.settings(), s.tree(s.at("web-app"))

			id := change(s)
			after := s.settings()
			first := s.takeBack(id)
			if now := s.settings(); !sameManifest(now, before) || len(leftAlone(first.Skipped)) > 0 {
				t.Errorf("servers %v, repositories %v, %q", sortedKeys(now.Servers), sortedKeys(now.Repos), first.Skipped)
			}
			s.same("after the restore", s.tree(s.at("web-app")), files)
			if s.takeBack(first.UndoBackupID); !sameManifest(s.settings(), after) {
				t.Errorf("after the undo: %+v", s.settings())
			}
			if target, err := os.Readlink(s.path); target != dotfiles {
				t.Errorf("the settings are no link any more: %v", err)
			}
		})
	}
}

// A restore that cannot bring its server back says so and changes nothing.
func TestRestoreOfARemovalWithoutItsServer(t *testing.T) {
	s := newSandbox(t)
	s.spread("sentry", sentry)
	id := s.remove("sentry").BackupID
	rec := s.backup(id)
	saved := filepath.Join(s.state, "backups", id, rec.item("manifest").SnapshotRel)
	s.write(saved, strings.ReplaceAll(s.read(saved), "sentry", "figma"))
	s.editBackup(id, func(_ map[string]any, items []map[string]any) {
		for _, item := range items {
			if item["kind"] == "manifest" {
				item["sha256"] = digest([]byte(s.read(saved)))
			}
		}
	})
	before := s.tree(s.home)
	if _, err := RestoreBackup(s.state, id); err == nil || !strings.Contains(err.Error(), "nothing was restored") || !strings.Contains(err.Error(), "does not have sentry") {
		t.Errorf("%v", err)
	}
	s.same("after the refusal", s.tree(s.home), before)
}

// Another server can have the ID of one that agents start, and both can be there.
func TestRestoreOfARemovalBesideAServerWithItsID(t *testing.T) {
	s := newSandbox(t)
	s.save(catalog("notion"))
	github := manifest.ServerConfig{Transport: "http", URL: "https://api.github.com/mcp", AuthTier: "vendor_managed"}
	s.change(func(m *manifest.Manifest) { m.Servers["github"] = github })
	id := s.remove("github").BackupID
	s.change(func(m *manifest.Manifest) {
		m.Servers["github-work"] = manifest.ServerConfig{Transport: "http", URL: "https://github.example.com/mcp", BrokerID: "github"}
	})
	s.takeBack(id)
	if srv := s.settings().Servers["github"]; !sameJSON(srv, github) {
		t.Errorf("the restore said nothing, but the server is not back: %+v", srv)
	}
}

// The repository can have fewer agents than when the server left, while a file of the others still has its entries. The
// backup of the restore did not have that file, and the restore ended with a crash in the middle.
func TestRestoreOfARemovalAfterItsAgentLeft(t *testing.T) {
	s := newSandbox(t)
	s.save(catalog("notion", "linear"))
	web := s.newRepo("web-app")
	login := s.worktree(web, "web-app-login")
	s.connect(web, with("notion", "linear"))
	id := s.remove("linear").BackupID
	own := s.connect(login, with("notion"), func(o *AdoptOptions) { o.Confirm, o.Vendors = []string{"worktree"}, []string{"claude"} }).BackupID
	if _, _, err := s.setAgents("web-app", "claude"); err != nil {
		t.Fatal(err)
	}
	s.takeBack(own)
	before := s.files()
	undo := s.takeBack(id).UndoBackupID
	if text := s.read(filepath.Join(login, ".codex/config.toml")); !strings.Contains(text, "/mcp/r/web-app/s/linear") {
		t.Errorf("linear is not back: %s", text)
	}
	s.takeBack(undo)
	s.same("after the undo", s.files(), before)
}

// The other kinds of backups take the way that they had before.
func TestRestoreBackupTakesEveryKind(t *testing.T) {
	s := newSandbox(t)
	s.save(catalog("notion"))
	before := s.read(s.path)
	id := s.connect(s.newRepo("web-app"), with("notion")).BackupID
	if rep := s.takeBack(id); rep.BackupID != id || s.read(s.path) != before {
		t.Errorf("%+v", rep)
	}
	if _, err := RestoreBackup(s.state, "../x"); err == nil {
		t.Error("a path is no backup")
	}
}

func TestRemovalTakesTheSettingsFromBeforeTheKey(t *testing.T) {
	s := newSandbox(t)
	s.keyed()
	ref := manifest.BeforeKeyRef("sentry")
	s.must(s.keys().PutHeader(ref, sentry.URL, "previous settings"))
	id := s.remove("sentry").BackupID
	if _, there := s.keys().GetHeader(ref, sentry.URL); there {
		t.Error("a new server could inherit the previous settings")
	}
	s.takeBack(id)
	if text, _ := s.keys().GetHeader(ref, sentry.URL); text != "previous settings" {
		t.Error("the restore lost the previous settings")
	}
}

// A server removal stopped after saving the manifest and before deleting its vault key must not
// mark the backup finished, must show up as an unfinished change, and retrying remove must delete
// the leftover key and complete the backup.
func TestStoppedRemovalBeforeVaultSwapIsUnfinishedAndFinishesOnRetry(t *testing.T) {
	s := newSandbox(t)
	s.keyed()

	// Stop right after manifest.Save has removed sentry and before the vault key is deleted.
	old := atStep
	stopped := false
	func() {
		defer func() {
			atStep = old
			if r := recover(); r != nil && r != any(stop{}) {
				panic(r)
			}
		}()
		atStep = func(int) error {
			if m, err := manifest.Load(s.path); err == nil {
				if _, ok := m.Servers["sentry"]; !ok {
					stopped = true
					panic(stop{})
				}
			}
			return nil
		}
		_, _ = RemoveServer(RemoveOptions{ManifestPath: s.path, StateDir: s.state, Server: "sentry"})
	}()
	if !stopped {
		t.Fatal("removal did not pause between manifest.Save and vault key deletion")
	}
	last := s.last()
	if last.Finished() {
		t.Fatalf("backup %s was marked finished before vault key deletion: %+v", last.ID, last)
	}
	if _, ok := s.keys().GetHeader(sentryRef, sentry.URL); !ok {
		t.Fatal("expected key to still be in vault after stop before vault swap")
	}
	unfinished := UnfinishedChanges(s.state, s.path)
	if len(unfinished) == 0 || !strings.Contains(unfinished[0].Note, "removal of sentry") {
		t.Fatalf("expected unfinished removal warning for sentry, got %+v", unfinished)
	}

	only, err := OnlyCopies(s.state)
	s.must(err)
	if !strings.Contains(strings.Join(only[last.ID], " "), "unfinished removal of sentry") {
		t.Errorf("the record needed to finish the removal can be discarded: %v", only[last.ID])
	}

	// Retrying remove deletes the leftover key and marks the backup complete.
	rep, err := RemoveServer(RemoveOptions{ManifestPath: s.path, StateDir: s.state, Server: "sentry"})
	if err != nil {
		t.Fatalf("retry RemoveServer failed: %v", err)
	}
	if !rep.Key || !rep.SignedOut || rep.BackupID != last.ID {
		t.Errorf("unexpected retry report: %+v", rep)
	}
	if _, ok := s.keys().GetHeader(sentryRef, sentry.URL); ok {
		t.Error("key still remained in vault after retry RemoveServer")
	}
	if s.backup(last.ID).CompletedAt == "" {
		t.Error("backup was not marked finished after retry RemoveServer")
	}
	if got := UnfinishedChanges(s.state, s.path); len(got) != 0 {
		t.Errorf("unexpected unfinished changes after retry: %+v", got)
	}
	only, err = OnlyCopies(s.state)
	s.must(err)
	if len(only[last.ID]) > 0 {
		t.Errorf("the finished removal still needs work: %v", only[last.ID])
	}
	// Restoring the finished backup still brings back both the server and its key.
	s.takeBack(last.ID)
	if _, ok := s.settings().Servers["sentry"]; !ok {
		t.Error("sentry was not restored")
	}
	if key, ok := s.keys().GetHeader(sentryRef, sentry.URL); !ok || key != "key-1" {
		t.Errorf("sentry key was not restored: %q %v", key, ok)
	}
}
