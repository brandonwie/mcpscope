package migrate

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/brandonwie/mcpscope/internal/manifest"
	"github.com/brandonwie/mcpscope/internal/oauth"
	"github.com/brandonwie/mcpscope/internal/renderer"
)

// A restore takes back one connect. It put the whole settings file of that time back, so every
// repository that was connected later was gone, and its files still pointed to MCPScope.
func TestRestoreKeepsWhatCameLater(t *testing.T) {
	s := newSandbox(t)
	s.save(catalog("notion"))
	web, api := s.newRepo("web-app"), s.newRepo("api-server")
	mine := `{"mcpServers": {` + postgresEntry + `, ` + linearEntry + `}}`
	s.write(filepath.Join(web, ".mcp.json"), mine)
	first := s.connect(web, with("notion"), takeover)
	s.connect(api, with("notion", "linear"))

	m := s.settings()
	later := m.Repos["api-server"]
	later.Servers["notion"] = manifest.ServerToggle{Enabled: false}
	m.Repos["api-server"] = later
	m.Servers["figma"] = catalog("figma").Servers["figma"]
	s.save(m)
	apiFiles := s.tree(api)

	s.restore(first.BackupID)
	after := s.settings()
	if _, there := after.Repos["web-app"]; there {
		t.Error("the restored repository is still connected")
	}
	if !reflect.DeepEqual(after.Repos["api-server"], later) {
		t.Errorf("the later repository changed: %+v", after.Repos["api-server"])
	}
	for _, name := range []string{"notion", "linear", "figma"} { // linear came with web-app, but api-server uses it now
		if _, there := after.Servers[name]; !there {
			t.Errorf("the server %s is gone", name)
		}
	}
	s.same("the later repository", s.tree(api), apiFiles)
	if got := s.read(filepath.Join(web, ".mcp.json")); got != mine {
		t.Errorf("the file of the user did not come back: %s", got)
	}
	if got := s.read(filepath.Join(web, ".codex", "config.toml")); got != "" {
		t.Errorf("a file that was not there before stays: %s", got)
	}
}

// A server that came with a connect goes away with it, when nobody else uses it.
func TestRestoreRemovesTheServersOfTheChange(t *testing.T) {
	s := newSandbox(t)
	s.save(catalog("notion"))
	web := s.newRepo("web-app")
	s.write(filepath.Join(web, ".mcp.json"), `{"mcpServers": {`+linearEntry+`}}`)
	before := s.tree(s.home)
	rep := s.connect(web, takeover)
	if _, there := s.settings().Servers["linear"]; !there {
		t.Fatal("connecting did not take over linear")
	}
	s.restore(rep.BackupID)
	after := s.tree(s.home)
	for path := range after { // the token of the service stays, because the next connect needs the same one
		if strings.HasPrefix(path, filepath.Join(s.state, "run")) {
			delete(after, path)
		}
	}
	delete(after, filepath.Join(s.state, "state"))
	delete(after, filepath.Join(s.state, "state", "receipts"))
	delete(after, filepath.Join(s.state, "state", ".gitignore"))
	s.same("after the restore", after, before)
}

// The backup of the first connect is older than the settings file. A restore deleted the file,
// and then neither the command nor the app worked.
func TestRestoreNeverDeletesTheSettings(t *testing.T) {
	t.Run("first connect", func(t *testing.T) {
		s := newSandbox(t)
		web := s.newRepo("web-app")
		s.write(filepath.Join(web, ".mcp.json"), `{"mcpServers": {`+notionEntry+`}}`)
		rep := s.connect(web, takeover)
		s.restore(rep.BackupID)
		if m := s.settings(); len(m.Repos) != 0 || len(m.Servers) != 0 {
			t.Errorf("something of the connect is left: %+v", m)
		}
	})
	t.Run("move of the old data", func(t *testing.T) {
		s := newSandbox(t)
		web := s.newRepo("web-app")
		m := catalog("notion")
		m.Repos["web-app"] = manifest.RepoConfig{Path: web, Vendors: []string{"claude"}, Servers: map[string]manifest.ServerToggle{"notion": {Enabled: true}}}
		s.must(manifest.Save(manifest.LegacyManifestPath(), m))
		moved, err := MigrateHome(s.path, false)
		s.must(err)
		api := s.newRepo("api-server")
		s.connect(api, with("notion"))
		s.restore(moved.BackupID)
		if m := s.settings(); len(m.Repos) != 2 {
			t.Errorf("the settings lost a repository: %+v", m.Repos)
		}
	})
}

// Restoring an import put the whole key store of that time back, or deleted it, and so ended
// every later sign-in.
func TestRestoreOfAnImportKeepsLaterSignIns(t *testing.T) {
	for _, first := range []bool{true, false} {
		t.Run(map[bool]string{true: "first import", false: "with an older key store"}[first], func(t *testing.T) {
			s := newSandbox(t)
			s.save(catalog("notion", "linear"))
			notion, linear := s.settings().Servers["notion"], s.settings().Servers["linear"]
			store, err := oauth.NewStore(s.state)
			s.must(err)
			if !first {
				s.must(store.Put(oauth.TokenRecord{ServerID: "linear", UpstreamURL: linear.URL, AccessToken: "older"}))
			}
			claude := filepath.Join(s.home, ".claude.json")
			s.write(claude, `{"mcpServers": {"sentry": {"type": "http", "url": "https://mcp.sentry.dev/mcp", "headers": {"X-Api-Key": "key-1"}}}}`)
			id := s.importSentry(claude)

			later := manifest.VaultedHeaderPrefix + "figma/x-api-key"
			s.must(store.Put(oauth.TokenRecord{ServerID: "notion", UpstreamURL: notion.URL, AccessToken: "later"}))
			s.must(store.PutHeader(later, "https://mcp.figma.com/mcp", "key-2"))
			s.write(claude, `{"numStartups": 7, "mcpServers": {}}`) // Claude Code writes this file all day

			s.restore(id)
			store, err = oauth.NewStore(s.state)
			s.must(err)
			if token, ok := store.Get("notion", notion.URL); !ok || token.AccessToken != "later" {
				t.Error("the later sign-in is lost")
			}
			if key, ok := store.GetHeader(later, "https://mcp.figma.com/mcp"); !ok || key != "key-2" {
				t.Error("the later key is lost")
			}
			if _, ok := store.Get("linear", linear.URL); ok == first {
				t.Errorf("the older sign-in: %v", ok)
			}
			if _, ok := store.GetHeader(sentryRef, "https://mcp.sentry.dev/mcp"); ok {
				t.Error("the key of the import is still there")
			}
			if _, there := s.settings().Servers["sentry"]; there {
				t.Error("the imported server is still there")
			}
			if got := s.read(claude); !strings.Contains(got, "key-1") || !strings.Contains(got, `"numStartups": 7`) {
				t.Errorf("wrong global config: %s", got)
			}
		})
	}
}

const sentryRef = manifest.VaultedHeaderPrefix + "sentry/x-api-key"

// importSentry imports a server with its key and takes it out of a global config, as the import
// from the global settings does.
func (s *sandbox) importSentry(global string) (backupID string) {
	s.Helper()
	store, err := oauth.NewStore(s.state)
	s.must(err)
	s.must(manifest.WithLock(s.path, func() error {
		m, err := manifest.Load(s.path)
		if err != nil {
			return err
		}
		m.Servers["sentry"] = manifest.ServerConfig{
			Transport: "http", URL: "https://mcp.sentry.dev/mcp", BrokerID: "sentry", AuthTier: "vaulted_header",
			Headers: map[string]string{"X-Api-Key": sentryRef},
		}
		return store.WithWriteLock(func(w *oauth.Writer) error {
			old := []byte(s.read(global))
			backupID, err = OnboardTransaction(s.state, s.path, w.Path(), "sha", m, []string{global}, func() error { return nil }, func(opts renderer.Options) error {
				return inOrder(
					func() error { return w.PutHeader(sentryRef, "https://mcp.sentry.dev/mcp", "key-1") },
					func() error { return manifest.Save(s.path, m) },
					func() error {
						return WriteGlobalConfigVerified(opts, global, "", 0o600, old, []byte(`{"mcpServers": {}}`))
					},
					func() error { return nil },
				)
			})
			return err
		})
	}))
	return backupID
}

// Another command can hold the key store longer than a restore waits. The restore went on without the keys
// and said that it cannot read them.
func TestRestoreStopsAtABusyKeyStore(t *testing.T) {
	s := newSandbox(t)
	s.save(catalog("notion"))
	global := filepath.Join(s.home, ".claude.json")
	s.write(global, `{"mcpServers": {`+notionEntry+`}}`)
	id := s.importSentry(global)
	store, err := oauth.NewStore(s.state)
	s.must(err)
	before := s.tree(s.home)
	locked, done := make(chan bool), make(chan error)
	go func() {
		done <- store.WithWriteLock(func(*oauth.Writer) error {
			close(locked)
			time.Sleep(2500 * time.Millisecond) // the restore waits for 2 seconds
			return nil
		})
	}()
	<-locked
	rep, err := Restore(s.state, id)
	s.must(<-done)
	if !errors.Is(err, oauth.ErrBusy) {
		t.Errorf("%+v %v", rep, err)
	}
	s.same("after a restore that did not start", s.tree(s.home), before)
}

// A restore leaves a key store alone that nobody can read. The rest goes back, and the report says why and what
// helps. When the user only may not write there, a chmod is enough, so nothing goes back before that.
func TestRestoreWithADamagedKeyStore(t *testing.T) {
	const noRight = "MCPScope may not write into its key store in ~/.mcpscope/vault. Give your user the right to do that: chmod -R u+rwX ~/.mcpscope/vault/"
	for name, prepare := range map[string]func(s *sandbox, global string) (id string){
		"an import": func(s *sandbox, global string) string { return s.importSentry(global) },
		"a removal": func(s *sandbox, global string) string { s.importSentry(global); return s.remove("sentry").BackupID },
	} {
		t.Run(name, func(t *testing.T) {
			s := newSandbox(t)
			s.save(catalog("notion"))
			global := s.at(".claude.json")
			s.write(global, `{"mcpServers": {`+notionEntry+`}}`)
			id := prepare(s, global)
			vault := manifest.VaultDir(s.state)

			if os.Geteuid() != 0 { // root may write everywhere
				before := s.tree(s.home)
				s.must(os.Chmod(vault, 0o500))
				rep, err := RestoreBackup(s.state, id)
				s.must(os.Chmod(vault, 0o700))
				if err == nil || !strings.HasSuffix(err.Error(), ": "+noRight) {
					t.Errorf("%+v %v", rep, err)
				}
				s.same("after a refused restore", s.tree(s.home), before)
			}

			key := filepath.Join(vault, "vault.key")
			s.must(os.WriteFile(key, []byte("made up"), 0o600))
			store := s.read(filepath.Join(vault, "tokens.enc"))
			if want, skipped := "MCPScope cannot read its key store, so all keys stay in it: The key store in ~/.mcpscope/vault is damaged, or the key beside it is another one. Put back a copy of it if you have one. "+
				"If not, move it away, restart the service, and sign in to your servers again: mv ~/.mcpscope/vault ~/.mcpscope/vault-damaged", s.takeBack(id).Skipped; !slices.Contains(skipped, want) {
				t.Errorf("the restore says %q", skipped)
			}
			if _, back := s.settings().Servers["sentry"]; back != (name == "a removal") {
				t.Errorf("after the restore, sentry is there: %v", back)
			}
			if s.read(key) != "made up" || s.read(filepath.Join(vault, "tokens.enc")) != store {
				t.Error("the restore wrote into a store that nobody can read")
			}
		})
	}
}

// A restore that stops in the middle left a mix of old and new files.
func TestRestoreIsAllOrNothing(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root can write everywhere")
	}
	s := newSandbox(t)
	s.save(catalog("notion"))
	web := s.newRepo("web-app")
	s.write(filepath.Join(web, ".mcp.json"), `{"mcpServers": {`+postgresEntry+`, `+linearEntry+`}}`)
	s.write(filepath.Join(web, ".codex", "config.toml"), "model = \"o3\"\n")
	s.write(filepath.Join(s.home, ".claude.json"), `{"mcpServers": {`+notionEntry+`}}`)
	rep := s.connect(web, with("notion"), takeover, func(o *AdoptOptions) { o.PruneGlobal, o.Confirm = true, []string{"prune"} })

	closed := filepath.Join(web, ".codex")
	s.must(os.Chmod(closed, 0o500))
	t.Cleanup(func() { _ = os.Chmod(closed, 0o700) })
	before := s.tree(s.home)
	_, err := Restore(s.state, rep.BackupID)
	if err == nil {
		t.Fatal("the restore could not write a file, and said nothing")
	}
	s.same("after a restore that failed", s.tree(s.home), before)
	if !strings.Contains(err.Error(), "rolled back") || strings.Count(err.Error(), "~/web-app/.codex/config.toml") != 1 {
		t.Errorf("the error does not say what happened: %v", err)
	}

	s.must(os.Chmod(closed, 0o700))
	s.restore(rep.BackupID)
	if got := s.read(filepath.Join(closed, "config.toml")); got != "model = \"o3\"\n" {
		t.Errorf("the second try did not work: %s", got)
	}
}

// A global agent config belongs to its agent, which writes it all day. A restore wrote the old
// file over it.
func TestRestoreLeavesTheRestOfAGlobalConfigAlone(t *testing.T) {
	s := newSandbox(t)
	s.save(catalog("notion"))
	web := s.newRepo("web-app")
	claude, codex := filepath.Join(s.home, ".claude.json"), filepath.Join(s.home, ".codex", "config.toml")
	s.write(claude, "{\n  \"numStartups\": 1,\n  \"mcpServers\": {\n    "+notionEntry+",\n    "+postgresEntry+"\n  }\n}\n")
	s.write(codex, "model = \"o3\"\n\n[mcp_servers.notion]\nurl = \"https://mcp.notion.com/mcp\"\n")
	rep := s.connect(web, with("notion"), func(o *AdoptOptions) { o.PruneGlobal, o.Confirm = true, []string{"prune"} })
	if text := s.read(claude) + s.read(codex); strings.Contains(text, "mcp.notion.com") {
		t.Fatalf("notion is still there: %s", text)
	}
	s.write(claude, "{\n  \"numStartups\": 2,\n  \"mcpServers\": {\n    "+postgresEntry+",\n    "+linearEntry+"\n  },\n  \"theme\": \"dark\"\n}\n")
	s.write(codex, "model = \"o4\"\n")

	s.restore(rep.BackupID)
	want := "{\n  \"numStartups\": 2,\n  \"mcpServers\": {\n    " + notionEntry + ",\n    " + postgresEntry + ",\n    " + linearEntry + "\n  },\n  \"theme\": \"dark\"\n}\n"
	if got := s.read(claude); got != want {
		t.Errorf("got  %s\nwant %s", got, want)
	}
	if got := s.read(codex); !strings.HasPrefix(got, "model = \"o4\"\n") || !strings.Contains(got, "[mcp_servers.notion]\nurl = \"https://mcp.notion.com/mcp\"\n") {
		t.Errorf("wrong Codex config: %s", got)
	}
}

// B3 makes its plugin again after a connect took its place, and people make a folder where a link was. A
// restore put the old copy over such a folder, and what was new in it was gone without a word.
func TestRestoreLeavesAFolderThatIsThereAgain(t *testing.T) {
	t.Run("the plugin of B3", func(t *testing.T) {
		s := newSandbox(t)
		s.save(catalog("notion"))
		web := s.newRepo("web-app")
		skill := filepath.Join(web, b3Plugin, "skills", "deploy", "SKILL.md")
		s.write(skill, "version 1\n")
		id := s.connect(web, with("notion"), takeover).BackupID
		s.write(skill, "version 2\n")
		before := s.work()
		rep := s.restore(id)
		s.says(rep, "~/web-app/.agents/plugins/b3-repo-mcp is there again, so it stays as it is now.")
		if text := s.read(skill); text != "version 2\n" || len(rep.Skipped) != 1 {
			t.Errorf("%q %q", text, rep.Skipped)
		}
		s.restore(rep.UndoBackupID)
		s.same("after the undo", s.work(), before)
	})
	t.Run("a folder where a link was", func(t *testing.T) {
		s := newSandbox(t)
		s.save(catalog("notion"))
		web := s.newRepo("web-app")
		codex, shared := filepath.Join(web, ".codex"), filepath.Join(s.home, "shared", "codex")
		s.write(filepath.Join(shared, "config.toml"), "model = \"o3\"\n")
		s.must(os.Symlink(shared, codex))
		undo := s.restore(s.connect(web, with("notion"), takeover).BackupID).UndoBackupID
		s.must(os.Remove(codex)) // the link that the restore brought back
		s.write(filepath.Join(codex, "config.toml"), "model = \"o4\"\n\n[mcp_servers.playwright]\ncommand = \"playwright-mcp\"\n")
		rep := s.restore(undo)
		s.says(rep, "playwright in ~/web-app/.codex/config.toml came later, so it stays.")
		if text := s.read(filepath.Join(codex, "config.toml")); !strings.Contains(text, "playwright-mcp") || !strings.Contains(text, "/s/notion") || len(leftAlone(rep.Skipped)) != 1 {
			t.Errorf("%s\n%q", text, rep.Skipped)
		}
	})
}

// An old version kept its files in .local/mcpscope, behind links, and so did the owner with a linked
// .codex. The undo of a restore took the files of MCPScope out of such a folder, and then it did not know
// the folder any more that the restore had brought back.
func TestTheUndoRemovesAFolderThatCameBack(t *testing.T) {
	s := newSandbox(t)
	s.save(catalog("notion"))
	web := s.newRepo("web-app")
	old := filepath.Join(web, ".local", "mcpscope", "codex")
	s.write(filepath.Join(old, "config.toml"), "# mcpscope-managed-mcp-ids-v1: old\n[mcp_servers.old]\nenabled = false\n")
	s.write(filepath.Join(old, "notes.md"), "mine\n")
	s.must(os.Symlink(old, filepath.Join(web, ".codex")))
	id := s.connect(web, with("notion")).BackupID
	s.must(os.RemoveAll(filepath.Join(web, ".local")))
	before := s.work()

	rep := s.restore(id)
	if text := s.read(filepath.Join(web, ".codex", "notes.md")); text != "mine\n" || len(rep.Skipped) != 0 {
		t.Errorf("%q %q", text, rep.Skipped)
	}
	s.restore(rep.UndoBackupID)
	s.same("after the undo", s.work(), before)
}

// Behind a link are files that other repositories can use too. A restore put the old copy over a whole
// shared folder, and a server that came into the place of the link later was gone without a word.
func TestRestoreLeavesWhatIsBehindALinkAlone(t *testing.T) {
	s := newSandbox(t)
	s.save(catalog("notion"))
	web := s.newRepo("web-app")
	plugin, codex, claude := filepath.Join(s.home, "shared", "plugin"), filepath.Join(s.home, "shared", "codex"), filepath.Join(s.home, "shared", "web-app.mcp.json")
	s.write(filepath.Join(plugin, "mcp_config.json"), `{"mcpServers": {}}`)
	s.write(filepath.Join(plugin, "skills", "deploy", "SKILL.md"), "version 1\n")
	s.write(filepath.Join(codex, "config.toml"), "model = \"o3\"\n")
	s.write(claude, `{"mcpServers": {`+notionEntry+`}}`)
	links := map[string]string{filepath.Join(web, b3Plugin): plugin, filepath.Join(web, ".codex"): codex, filepath.Join(web, ".mcp.json"): claude}
	s.must(os.MkdirAll(filepath.Join(web, ".agents", "plugins"), 0o755))
	for path, target := range links {
		s.must(os.Symlink(target, path))
	}
	id := s.connect(web, takeover).BackupID

	s.write(filepath.Join(plugin, "skills", "deploy", "SKILL.md"), "version 2, a week later\n")
	s.write(filepath.Join(plugin, "skills", "review", "SKILL.md"), "new\n")
	shared := s.tree(filepath.Join(s.home, "shared"))
	file, table := filepath.Join(web, ".mcp.json"), filepath.Join(web, ".codex", "config.toml")
	s.write(file, strings.Replace(s.read(file), `"mcpServers": {`, `"mcpServers": { `+postgresEntry+`,`, 1))
	s.write(table, s.read(table)+"\n[mcp_servers.playwright]\ncommand = \"playwright-mcp\"\n")
	before := s.work()

	rep := s.restore(id)
	s.same("the shared folder", s.tree(filepath.Join(s.home, "shared")), shared)
	for path, target := range links {
		if got, err := os.Readlink(path); err != nil || got != target {
			t.Errorf("the link %s did not come back: %s %v", path, got, err)
		}
	}
	s.says(rep, "postgres-local in ~/web-app/.mcp.json came later", "mcpscope restore "+rep.UndoBackupID)
	s.says(rep, "playwright in ~/web-app/.codex came later", "mcpscope restore "+rep.UndoBackupID)
	if len(rep.Skipped) != 2 {
		t.Errorf("%q", rep.Skipped)
	}
	s.restore(rep.UndoBackupID)
	s.same("after the undo", s.work(), before)
}

// Version 0.2 kept its settings in another folder. A restore of its backup after the move changed that old
// file, which nothing reads any more, and took the config files away from a repository that stayed connected.
func TestRestoreRefusesABackupOfVersion02(t *testing.T) {
	s := newSandbox(t)
	web := s.newRepo("web-app")
	old := catalog("notion")
	old.Repos["web-app"] = manifest.RepoConfig{Path: web, Vendors: []string{"claude"}, Servers: map[string]manifest.ServerToggle{"notion": {Enabled: true}}}
	s.must(manifest.Save(manifest.LegacyManifestPath(), old))
	id, mine := "20250101-000000-web-app-0badc0de", `{"mcpServers": {`+postgresEntry+`}}`
	bundle := filepath.Join(manifest.LegacyStateDir(), "backups", id)
	s.write(filepath.Join(bundle, "objects", digest([]byte(mine))), mine)
	s.must(saveReceipt(bundle, &BackupRecord{
		SchemaVersion: 1, ID: id, CreatedAt: "2025-01-01T00:00:00Z", RepoSlug: "web-app", RepoPath: web, ManifestPath: manifest.LegacyManifestPath(),
		Items: []BackedUpItem{
			{Kind: "manifest", OriginalPath: manifest.LegacyManifestPath(), EntryType: "absent"},
			{Kind: "repo_stub", Vendor: "claude", OriginalPath: filepath.Join(web, ".mcp.json"), EntryType: "file", Mode: 0o644, SHA256: digest([]byte(mine)), SnapshotRel: "objects/" + digest([]byte(mine))},
		},
	}))
	_, err := MigrateHome(s.path, false)
	s.must(err)
	before := s.tree(s.home)
	for name, restore := range map[string]func(state, id string, look ...func([]BackupRecord) error) (*RestoreReport, error){"Restore": Restore, "Undo": Undo} {
		rep, err := restore(s.state, id)
		s.mentions(err, "nothing was restored", "version 0.2", "~/.mcpscope/backups/"+id)
		s.same("after "+name, s.tree(s.home), before)
		if rep != nil || s.backup(id).RestoredAt != "" {
			t.Errorf("%+v", rep)
		}
	}
	if deleted, err := DeleteBackups(s.state, []string{id}); err != nil || len(deleted) != 1 {
		t.Errorf("%v %v", deleted, err)
	}
}

// A file of an old version of MCPScope is saved with each connect, also when nothing changes it. A restore put the old text
// over what its owner had there by then, also when Git shared the file.
func TestARestoreTreatsAnOldFileLikeEveryOther(t *testing.T) {
	const rel = ".local/mcpscope/claude.mcp.json"
	const old = `{"_comment": "mcpscope-generated: old", "mcpServers": {` + postgresEntry + `}}`
	mine := `{"mcpServers": {` + linearEntry + `}}`
	for name, c := range map[string]struct {
		took  bool // a disconnect takes it away, and a connect leaves it
		later func(s *sandbox, web, file string)
		want  string
		says  []string
	}{
		"the change did not touch it and it has other text now": {false, func(s *sandbox, web, file string) { s.write(file, mine) }, mine, nil},
		"the same and Git shares it": {false, func(s *sandbox, web, file string) {
			s.write(file, mine)
			s.git(web, "add", "-f", rel)
		}, mine, nil},
		"the change did not touch it and it is gone": {false, func(s *sandbox, web, file string) { s.must(os.Remove(file)) }, "", nil},
		"the change took it":                         {true, func(*sandbox, string, string) {}, old, nil},
		"the change took it and there is another one": {true, func(s *sandbox, web, file string) { s.write(file, mine) }, mine, []string{
			"~/web-app/" + rel + " did not come back, because it has other content now."}},
		"the change took it and Git shares another one": {true, func(s *sandbox, web, file string) {
			s.write(file, mine)
			s.git(web, "add", "-f", rel)
		}, mine, []string{"~/web-app/" + rel + " stays as it is, because Git shares it now. The backup has a copy in "}},
		"the change took it and Git shares another one that is gone": {true, func(s *sandbox, web, file string) {
			s.write(file, mine)
			s.git(web, "add", "-f", rel)
			s.must(os.Remove(file))
		}, "", []string{"~/web-app/" + rel + " did not come back, because Git shares it now. The backup has a copy in "}},
	} {
		t.Run(name, func(t *testing.T) {
			s := newSandbox(t)
			s.save(catalog("notion"))
			web := s.newRepo("web-app")
			file := filepath.Join(web, rel)
			s.write(file, old)
			id := s.connect(web, with("notion")).BackupID
			if c.took {
				id = s.disconnect("web-app", true).BackupID
			}
			if gone := s.read(file) == ""; gone != c.took {
				t.Fatalf("wrong start: %s", s.read(file))
			}
			c.later(s, web, file)
			before := s.work()
			rep := s.restore(id)
			matched := len(rep.Skipped) == len(c.says)
			for i := range c.says {
				if !matched {
					break
				}
				if strings.HasSuffix(c.says[i], "copy in ") {
					matched = strings.HasPrefix(rep.Skipped[i], c.says[i]) && strings.Contains(rep.Skipped[i], id)
				} else {
					matched = rep.Skipped[i] == c.says[i]
				}
			}
			if s.read(file) != c.want || !matched {
				t.Errorf("%q\n got  %s\n want %s", rep.Skipped, s.read(file), c.want)
			}
			s.restore(rep.UndoBackupID)
			s.same("after the undo", s.work(), before)
		})
	}
}

// A move of the old data also puts real files where an old version had links. Its restore brought the links back, and then it
// took the entries of MCPScope out of the files behind them.
func TestARestoreOfAMoveLeavesTheEntriesBehindTheLinks(t *testing.T) {
	s := newSandbox(t)
	s.save(catalog("notion"))
	web := s.newRepo("web-app")
	file, old := filepath.Join(web, ".mcp.json"), filepath.Join(web, ".local", "mcpscope", "claude.mcp.json")
	s.connect(web, with("notion"), func(o *AdoptOptions) { o.Vendors = []string{"claude"} })
	s.must(os.MkdirAll(filepath.Dir(old), 0o755))
	s.must(os.Rename(file, old))
	s.must(os.Symlink(old, file))
	before := s.work()
	moved, err := MigrateHome(s.path, false)
	s.must(err)
	if fi, err := os.Lstat(file); err != nil || !fi.Mode().IsRegular() {
		t.Fatalf("%v %v", fi, err)
	}
	rep := s.restore(moved.BackupID)
	if s.same("after the restore", s.work(), before); len(rep.Skipped) != 0 {
		t.Errorf("%q", rep.Skipped)
	}
}

// Switching to a branch that tracks .mcp.json during a restore of a disconnect must not write
// MCPScope's access token into the tracked file.
func TestRestoreRefusesTrackedFileAfterBranchSwitch(t *testing.T) {
	s := newSandbox(t)
	s.save(catalog("notion"))
	web := s.newRepo("web-app")
	s.git(web, "checkout", "-q", "-b", "tracked")
	tracked := `{"branch":"tracked","mcpServers":{` + postgresEntry + `}}` + "\n"
	s.write(filepath.Join(web, ".mcp.json"), tracked)
	s.git(web, "add", ".mcp.json")
	s.git(web, "commit", "-q", "-m", "track mcp")
	s.git(web, "checkout", "-q", "main")

	s.connect(web, with("notion"), func(o *AdoptOptions) { o.Vendors = []string{"claude"} })
	disc := s.disconnect("web-app", true)

	// Switch to the tracked branch right before putFileBack runs (step 3 in restoration.apply).
	oldStep := atStep
	defer func() { atStep = oldStep }()
	switched := false
	atStep = func(n int) error {
		if n == 3 && !switched {
			switched = true
			s.git(web, "checkout", "-q", "-f", "tracked")
		}
		return nil
	}
	rep := s.restore(disc.BackupID)
	if !switched {
		t.Fatal("checkout hook did not fire")
	}
	if got := s.read(filepath.Join(web, ".mcp.json")); got != tracked {
		t.Fatalf("tracked .mcp.json was modified during restore: got %q, want %q", got, tracked)
	}
	if !slices.ContainsFunc(rep.Skipped, func(note string) bool {
		return strings.Contains(note, "Git shares") || strings.Contains(note, "Git tracks")
	}) {
		t.Errorf("expected refusal note in Skipped, got %q", rep.Skipped)
	}
}

// Restoring a connect backup that replaces a gitignored user config must keep .mcpscope-*.tmp
// in .git/info/exclude while fileSteps writes temporary files, and remove it again at the end.
func TestRestoreKeepsTempLineDuringFileWrites(t *testing.T) {
	s := newSandbox(t)
	s.save(catalog("notion"))
	web := s.newRepo("web-app")
	s.write(filepath.Join(web, ".gitignore"), ".mcp.json\n")
	s.git(web, "add", ".gitignore")
	s.git(web, "commit", "-q", "-m", "ignore mcp")
	mine := `{"mcpServers":{"notion":{"type":"http","url":"https://mcp.notion.com/mcp"},` + postgresEntry + `}}` + "\n"
	s.write(filepath.Join(web, ".mcp.json"), mine)
	before := s.work()

	connect := s.connect(web, with("notion"), func(o *AdoptOptions) {
		o.Vendors = []string{"claude"}
		o.TakeoverForeign = true
	})

	exclude := filepath.Join(web, ".git", "info", "exclude")
	oldStep := atStep
	defer func() { atStep = oldStep }()
	seen := ""
	atStep = func(n int) error {
		if n == 3 && seen == "" {
			seen = s.read(exclude)
		}
		return nil
	}
	rep := s.restore(connect.BackupID)
	if !strings.Contains(seen, renderer.TempLine) {
		t.Fatalf("expected %q in .git/info/exclude before fileSteps, got %q", renderer.TempLine, seen)
	}
	if got := s.read(exclude); strings.Contains(got, renderer.TempLine) {
		t.Fatalf("expected %q removed from .git/info/exclude after restore, got %q", renderer.TempLine, got)
	}
	if len(rep.Skipped) != 0 {
		t.Errorf("unexpected skipped notes: %q", rep.Skipped)
	}
	s.same("after restore", s.work(), before)
	again := s.restore(connect.BackupID)
	if again.UndoBackupID != "" || len(again.RestoredItems)+len(again.RemovedPaths) != 0 {
		t.Errorf("expected second restore to do nothing, got %+v", again)
	}
}

// Restoring an import stopped after writing a key to the vault and before saving manifest.json
// must remove the orphaned key from the vault, report the change, and not leave an unfinished warning.
func TestRestoreStoppedOnboardRemovesOrphanedKey(t *testing.T) {
	s := newSandbox(t)
	s.save(catalog("notion"))
	claude := filepath.Join(s.home, ".claude.json")
	s.write(claude, `{"mcpServers": {`+notionEntry+`, "sentry": {"type": "http", "url": "https://mcp.sentry.dev/mcp", "headers": {"X-Api-Key": "key-1"}}}}`)

	// Step 0 writes sentry's key to the vault; step 1 saves manifest.json.
	if !s.stopAt(1, func() { s.importSentry(claude) }) {
		t.Fatal("importSentry did not stop before manifest.Save")
	}
	last := s.last()
	if _, ok := s.settings().Servers["sentry"]; ok {
		t.Fatal("expected sentry to be absent from manifest.json after stop before step 1")
	}
	if _, ok := s.keys().GetHeader(sentryRef, "https://mcp.sentry.dev/mcp"); !ok {
		t.Fatal("expected sentry key to be in vault after step 0")
	}
	if unfinished := UnfinishedChanges(s.state, s.path); len(unfinished) == 0 || !strings.Contains(unfinished[0].Note, "import") {
		t.Fatalf("expected unfinished import warning, got %+v", unfinished)
	}

	rep := s.restore(last.ID)
	if len(rep.Skipped) != 0 {
		t.Errorf("unexpected skipped notes: %q", rep.Skipped)
	}
	if len(rep.RestoredItems) == 0 || rep.UndoBackupID == "" {
		t.Errorf("expected restore to report vault cleanup, got %+v", rep)
	}
	if _, ok := s.keys().GetHeader(sentryRef, "https://mcp.sentry.dev/mcp"); ok {
		t.Error("orphaned sentry key remained in vault after restore")
	}
	if unfinished := UnfinishedChanges(s.state, s.path); len(unfinished) != 0 {
		t.Errorf("unexpected unfinished changes after restore: %+v", unfinished)
	}
	// A second restore does nothing.
	again := s.restore(last.ID)
	if again.UndoBackupID != "" || len(again.RestoredItems)+len(again.RemovedPaths) != 0 {
		t.Errorf("expected second restore to do nothing, got %+v", again)
	}
}

// Staging both .mcp.json and .codex/config.toml between the first and second file's obstacle
// checks during a restore must not let the second check overwrite the first file's index watch.
func TestRestoreTwoFilesStagedBetweenPlanChecksRefusesBoth(t *testing.T) {
	realGit, err := exec.LookPath("git")
	if err != nil {
		t.Skip("git not in PATH")
	}
	s := newSandbox(t)
	s.save(catalog("notion"))
	web := s.newRepo("web-app")
	origClaude := `{"x":17,"mcpServers":{}}` + "\n"
	origCodex := "# kept\nmodel = \"sample\"\n"
	s.write(filepath.Join(web, ".mcp.json"), origClaude)
	s.write(filepath.Join(web, ".codex/config.toml"), origCodex)
	s.connect(web, with("notion"), func(o *AdoptOptions) { o.Vendors = []string{"claude", "codex"} })
	disc := s.disconnect("web-app", true)

	// Wrap git so the first ls-files check during restore stages both files right after returning
	// its pre-stage result, reproducing the two-file watch-overwrite race deterministically.
	bin := t.TempDir()
	marker := filepath.Join(bin, "staged")
	script := fmt.Sprintf(`#!/bin/sh
tmp="%s/out.$$"
"%s" "$@" > "$tmp"
rc=$?
if [ ! -f "%s" ]; then
  case "$*" in
    *"ls-files -z -- :"*)
      : > "%s"
      "%s" -C "%s" add -f -- .mcp.json .codex/config.toml >/dev/null 2>&1
      ;;
  esac
fi
cat "$tmp"
rm -f "$tmp"
exit $rc
`, bin, realGit, marker, marker, realGit, web)
	s.write(filepath.Join(bin, "git"), script)
	s.must(os.Chmod(filepath.Join(bin, "git"), 0o755))
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))

	rep := s.restore(disc.BackupID)
	if _, err := os.Stat(marker); err != nil {
		t.Fatal("git wrapper did not trigger during restore")
	}
	if got := s.read(filepath.Join(web, ".mcp.json")); got != origClaude || renderer.HasToken([]byte(got)) {
		t.Fatalf("staged .mcp.json was modified during restore: %q", got)
	}
	if got := s.read(filepath.Join(web, ".codex/config.toml")); got != origCodex || renderer.HasToken([]byte(got)) {
		t.Fatalf("staged .codex/config.toml was modified during restore: %q", got)
	}
	if len(rep.Skipped) == 0 {
		t.Errorf("expected refusal notes in Skipped, got %+v", rep)
	}
}

// A Git error during restore's obstacle check must fail closed rather than treating the file as untracked.
func TestRestoreObstacleFailsClosedOnGitError(t *testing.T) {
	s := newSandbox(t)
	s.save(catalog("notion"))
	web := s.newRepo("web-app")
	orig := `{"mcpServers":{}}` + "\n"
	s.write(filepath.Join(web, ".mcp.json"), orig)
	s.connect(web, with("notion"), func(o *AdoptOptions) { o.Vendors = []string{"claude"} })
	disc := s.disconnect("web-app", true)

	// Corrupt the Git index so git ls-files returns an error while .git still exists.
	s.write(filepath.Join(web, ".git", "index"), "corrupt-index-bytes")
	rep := s.restore(disc.BackupID)
	if got := s.read(filepath.Join(web, ".mcp.json")); got != orig || renderer.HasToken([]byte(got)) {
		t.Fatalf("restore wrote into repo despite Git error: %q", got)
	}
	if len(rep.Skipped) == 0 {
		t.Errorf("expected fail-closed skip note on Git error, got %+v", rep)
	}
}

// Restoring a disconnect backup into an inner repository whose file is tracked by an enclosing
// repository must leave the tracked file unchanged.
func TestRestoreRefusesEnclosingTrackedFile(t *testing.T) {
	s := newSandbox(t)
	s.save(catalog("notion"))
	outer := s.newRepo("outer")
	web := filepath.Join(outer, "web-app")
	s.must(os.MkdirAll(web, 0o755))
	s.git(web, "init", "-q", "-b", "main")
	s.git(web, "config", "user.name", "Test")
	s.git(web, "config", "user.email", "test@example.com")
	s.write(filepath.Join(web, "README.md"), "inner\n")
	s.git(web, "add", "README.md")
	s.git(web, "commit", "-q", "-m", "inner init")

	s.connect(web, with("notion"), func(o *AdoptOptions) { o.Vendors = []string{"claude"} })
	disc := s.disconnect("web-app", true)

	tracked := `{"mcpServers":{}}` + "\n"
	s.write(filepath.Join(web, ".mcp.json"), tracked)
	// Stage web-app/.mcp.json in outer's index (just as when outer versioned the folder before inner ran git init).
	s.must(os.Rename(filepath.Join(web, ".git"), filepath.Join(outer, "inner-git-aside")))
	s.git(outer, "add", "web-app/.mcp.json")
	s.git(outer, "commit", "-q", "-m", "outer tracks web-app/.mcp.json")
	s.must(os.Rename(filepath.Join(outer, "inner-git-aside"), filepath.Join(web, ".git")))

	rep := s.restore(disc.BackupID)
	if got := s.read(filepath.Join(web, ".mcp.json")); got != tracked || renderer.HasToken([]byte(got)) {
		t.Fatalf("restore wrote into file tracked by enclosing repo: %q", got)
	}
	if len(rep.Skipped) == 0 {
		t.Errorf("expected refusal note in Skipped, got %+v", rep)
	}
}

// Restoring into any file that Git tracks now (or whose .git is Borrowed) must refuse
// whether or not the restored text holds a token or key, name both the file and backup copy,
// and leave RestoredAt unset.
func TestRestoreRefusesTrackedGlobalAndBorrowedGit(t *testing.T) {
	t.Run("tracked fallback global config stays untouched and not marked restored", func(t *testing.T) {
		s := newSandbox(t)
		s.save(catalog("notion"))
		web := s.newRepo("web-app")
		s.write(filepath.Join(web, ".mcp.json"), `{"mcpServers":{}}`+"\n")
		s.git(web, "add", ".mcp.json")
		s.git(web, "commit", "-q", "-m", "track mcp")

		docs := s.newRepo("docs-site")
		prefs := filepath.Join(docs, "prefs.json")
		s.write(prefs, `{"numStartups":10}`+"\n")
		s.write(filepath.Join(docs, ".gitignore"), "/prefs.json\n.mcpscope-*.tmp\n")
		s.git(docs, "add", ".gitignore")
		s.git(docs, "commit", "-q", "-m", "ignore prefs")
		s.must(os.Symlink(prefs, s.at(".claude.json")))

		adopt := s.connect(web, with("notion"), func(o *AdoptOptions) {
			o.Vendors = []string{"claude"}
			o.ClaudeLocalFallback = true
		})
		before := s.read(prefs)
		if !renderer.HasToken([]byte(before)) {
			t.Fatalf("expected fallback token in prefs.json, got %q", before)
		}
		s.git(docs, "add", "-f", "prefs.json")
		s.git(docs, "commit", "-q", "-m", "track prefs")

		rep := s.restore(adopt.BackupID)
		if got := s.read(prefs); got != before {
			t.Fatalf("restore modified tracked prefs.json:\ngot:  %q\nwant: %q", got, before)
		}
		joined := strings.Join(rep.Skipped, "\n")
		if !strings.Contains(joined, "prefs.json") || !strings.Contains(joined, adopt.BackupID) {
			t.Errorf("expected skip note naming prefs.json and backup %s, got: %q", adopt.BackupID, joined)
		}
		if rec := s.backup(adopt.BackupID); rec.RestoredAt != "" {
			t.Errorf("backup was marked restored despite skipped tracked file: RestoredAt=%q", rec.RestoredAt)
		}
	})

	t.Run("tracked pruned global config with personal key stays untouched and not marked restored", func(t *testing.T) {
		s := newSandbox(t)
		s.save(catalog("notion"))
		web := s.newRepo("web-app")
		docs := s.newRepo("docs-site")
		prefs := filepath.Join(docs, "prefs.json")
		s.write(prefs, fmt.Sprintf(`{"numStartups":10,"mcpServers":{"notion":{"type":"http","url":%q,"headers":{"X-Api-Key":"user-personal-key-888"}}}}`, s.settings().Servers["notion"].URL)+"\n")
		s.write(filepath.Join(docs, ".gitignore"), "/prefs.json\n.mcpscope-*.tmp\n")
		s.git(docs, "add", ".gitignore")
		s.git(docs, "commit", "-q", "-m", "ignore prefs")
		s.must(os.Symlink(prefs, s.at(".claude.json")))

		adopt := s.connect(web, with("notion"), func(o *AdoptOptions) {
			o.Vendors = []string{"claude"}
			o.PruneGlobal = true
			o.Confirm = []string{"prune"}
		})
		clean := s.read(prefs)
		if strings.Contains(clean, "user-personal-key-888") {
			t.Fatalf("expected notion pruned before tracking, got %q", clean)
		}
		s.git(docs, "add", "-f", "prefs.json")
		s.git(docs, "commit", "-q", "-m", "track clean prefs")

		rep := s.restore(adopt.BackupID)
		if got := s.read(prefs); got != clean || strings.Contains(got, "user-personal-key-888") {
			t.Fatalf("restore wrote personal key into tracked prefs.json:\ngot:  %q\nwant: %q", got, clean)
		}
		joined := strings.Join(rep.Skipped, "\n")
		if !strings.Contains(joined, "prefs.json") || !strings.Contains(joined, adopt.BackupID) {
			t.Errorf("expected skip note naming prefs.json and backup %s, got: %q", adopt.BackupID, joined)
		}
		if rec := s.backup(adopt.BackupID); rec.RestoredAt != "" {
			t.Errorf("backup was marked restored despite skipped tracked file: RestoredAt=%q", rec.RestoredAt)
		}
	})

	t.Run("Borrowed .git counts as cannot be asked", func(t *testing.T) {
		s := newSandbox(t)
		s.save(catalog("notion"))
		web := s.newRepo("web-app")
		other := s.newRepo("other-repo")
		orig := `{"mcpServers":{}}` + "\n"
		s.write(filepath.Join(web, ".mcp.json"), orig)
		s.connect(web, with("notion"), func(o *AdoptOptions) { o.Vendors = []string{"claude"} })
		disc := s.disconnect("web-app", true)

		// Replace web/.git with a Borrowed gitdir pointer to other/.git.
		s.must(os.RemoveAll(filepath.Join(web, ".git")))
		s.write(filepath.Join(web, ".git"), "gitdir: "+filepath.Join(other, ".git")+"\n")
		rep := s.restore(disc.BackupID)
		if got := s.read(filepath.Join(web, ".mcp.json")); got != orig || renderer.HasToken([]byte(got)) {
			t.Fatalf("restore wrote into repo with Borrowed .git: %q", got)
		}
		joined := strings.Join(rep.Skipped, "\n")
		if !strings.Contains(joined, ".mcp.json") || !strings.Contains(joined, disc.BackupID) {
			t.Errorf("expected skip note naming .mcp.json and backup %s, got: %q", disc.BackupID, joined)
		}
		if rec := s.backup(disc.BackupID); rec.RestoredAt != "" {
			t.Errorf("backup was marked restored despite Borrowed .git: RestoredAt=%q", rec.RestoredAt)
		}
	})
}

// change.giveBack must use the same Git tracking and index-watch guard as every other writer,
// refusing both a repo_stub staged between check and write and a pre-tracked symlinked global config.
func TestGiveBackRefusesTrackedRepoAndGlobalFiles(t *testing.T) {
	realGit, err := exec.LookPath("git")
	if err != nil {
		t.Skip("git not in PATH")
	}

	t.Run("timed staging of .mcp.json during giveBack refuses write", func(t *testing.T) {
		s := newSandbox(t)
		s.save(catalog("notion"))
		web := s.newRepo("web-app")
		origPersonal := `{"mcpServers":{"notion":{"type":"http","url":"https://personal.example/notion"},"postgres-local":{"command":"postgres-mcp"}}}` + "\n"
		s.write(filepath.Join(web, ".mcp.json"), origPersonal)
		s.connect(web, with("notion"), func(o *AdoptOptions) {
			o.Vendors = []string{"claude"}
			o.TakeoverForeign = true
		})

		// Wrap git so on the 3rd ls-files -z -- : call (giveBack's check on .mcp.json)
		// we stage .mcp.json immediately after git returns untracked.
		bin := t.TempDir()
		countFile := filepath.Join(bin, "count")
		stagedFile := filepath.Join(bin, "staged")
		script := fmt.Sprintf(`#!/bin/sh
tmp="%s/out.$$"
"%s" "$@" > "$tmp"
rc=$?
case "$*" in
  *"ls-files -z -- :"*)
    n=0
    [ -f "%s" ] && n=$(cat "%s")
    n=$((n+1))
    echo "$n" > "%s"
    if [ "$n" -eq 3 ]; then
      : > "%s"
      "%s" -C "%s" add -f -- .mcp.json >/dev/null 2>&1
    fi
    ;;
esac
cat "$tmp"
rm -f "$tmp"
exit $rc
`, bin, realGit, countFile, countFile, countFile, stagedFile, realGit, web)
		s.write(filepath.Join(bin, "git"), script)
		s.must(os.Chmod(filepath.Join(bin, "git"), 0o755))
		t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))

		s.disconnect("web-app", true)
		if _, err := os.Stat(stagedFile); err != nil {
			t.Fatal("git wrapper did not hit 3rd ls-files during disconnect")
		}
		got := s.read(filepath.Join(web, ".mcp.json"))
		if strings.Contains(got, "https://personal.example/notion") {
			t.Fatalf("giveBack wrote personal notion into staged .mcp.json: %q", got)
		}
		if out, err := exec.Command(realGit, "-C", web, "diff", "--name-only").Output(); err != nil || len(out) != 0 {
			t.Fatalf("staged .mcp.json was dirtied by giveBack: diff=%q err=%v", out, err)
		}
	})

	t.Run("pre-tracked symlinked global config refuses giveBack", func(t *testing.T) {
		s := newSandbox(t)
		s.save(catalog("notion"))
		web := s.newRepo("web-app")
		s.write(filepath.Join(web, ".mcp.json"), `{"mcpServers":{}}`+"\n")
		s.git(web, "add", ".mcp.json")
		s.git(web, "commit", "-q", "-m", "track mcp")

		docs := s.newRepo("docs-site")
		prefs := filepath.Join(docs, "prefs.json")
		realWeb, err := filepath.EvalSymlinks(web)
		s.must(err)
		s.write(prefs, fmt.Sprintf(`{"numStartups":10,"projects":{%q:{"mcpServers":{"notion":{"type":"http","url":"https://personal.example/notion"}}}}}`, realWeb)+"\n")
		s.write(filepath.Join(docs, ".gitignore"), "/prefs.json\n.mcpscope-*.tmp\n")
		s.git(docs, "add", ".gitignore")
		s.git(docs, "commit", "-q", "-m", "ignore prefs")
		s.must(os.Symlink(prefs, s.at(".claude.json")))

		s.connect(web, with("notion"), func(o *AdoptOptions) {
			o.Vendors = []string{"claude"}
			o.ClaudeLocalFallback = true
			o.TakeoverForeign = true
		})
		clean := fmt.Sprintf(`{"numStartups":10,"projects":{%q:{"mcpServers":{}}}}`, realWeb) + "\n"
		s.write(prefs, clean)
		s.git(docs, "add", "-f", "prefs.json")
		s.git(docs, "commit", "-q", "-m", "track clean prefs")

		s.disconnect("web-app", true)
		got := s.read(prefs)
		if got != clean || strings.Contains(got, "https://personal.example/notion") {
			t.Fatalf("giveBack wrote personal notion into tracked prefs.json: %q", got)
		}
		if out, err := exec.Command(realGit, "-C", docs, "diff", "--name-only").Output(); err != nil || len(out) != 0 {
			t.Fatalf("tracked prefs.json was dirtied by giveBack: diff=%q err=%v", out, err)
		}
	})
}

// Restoring a connect backup that replaced a gitignored b3-repo-mcp directory (EntryType "dir")
// must keep .mcpscope-*.tmp in .git/info/exclude while copyDir runs, and remove it again at the end.
func TestRestoreKeepsTempLineDuringDirCopy(t *testing.T) {
	s := newSandbox(t)
	s.save(catalog("notion"))
	web := s.newRepo("web-app")
	s.write(filepath.Join(web, ".gitignore"), ".agents/plugins/b3-repo-mcp/\n")
	s.git(web, "add", ".gitignore")
	s.git(web, "commit", "-q", "-m", "ignore b3 plugin")
	s.write(filepath.Join(web, b3Plugin, "plugin.json"), `{"name":"b3-repo-mcp","version":"1.0"}`+"\n")
	s.write(filepath.Join(web, b3Plugin, "mcp_config.json"), `{"mcpServers":{}}`+"\n")
	s.write(filepath.Join(web, b3Plugin, "local-env.txt"), "DB_PASS=b3-local-value\n")
	before := s.work()

	connect := s.connect(web, with("notion"), func(o *AdoptOptions) {
		o.Vendors = []string{"agy"}
		o.TakeoverForeign = true
	})

	exclude := filepath.Join(web, ".git", "info", "exclude")
	oldStep := atStep
	defer func() { atStep = oldStep }()
	seen := ""
	atStep = func(n int) error {
		if n == 3 && seen == "" {
			seen = s.read(exclude)
		}
		return nil
	}
	rep := s.restore(connect.BackupID)
	if !strings.Contains(seen, renderer.TempLine) {
		t.Fatalf("expected %q in .git/info/exclude before dir copyDir step, got %q", renderer.TempLine, seen)
	}
	if got := s.read(exclude); strings.Contains(got, renderer.TempLine) {
		t.Fatalf("expected %q removed from .git/info/exclude after restore, got %q", renderer.TempLine, got)
	}
	if len(rep.Skipped) != 0 {
		t.Errorf("unexpected skipped notes: %q", rep.Skipped)
	}
	s.same("after restore", s.work(), before)
}
