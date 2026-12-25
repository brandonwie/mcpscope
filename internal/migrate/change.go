package migrate

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"time"

	"github.com/brandonwie/mcpscope/internal/manifest"
	"github.com/brandonwie/mcpscope/internal/oauth"
	"github.com/brandonwie/mcpscope/internal/renderer"
)

// change is one change of MCPScope together with the backup that can take it back.
type change struct {
	*BackupRecord
	bundle string
}

// withBackup makes a change that a backup can take back. capture saves everything that the
// change can touch, and an error there leaves nothing behind. When do fails, everything goes
// back to the way it was, and the error says so. The caller holds the locks. The id of the
// backup is empty when the change was not made.
func withBackup(stateDir string, rec BackupRecord, capture func(*change) error, do func() error) (id string, err error) {
	rec.SchemaVersion, rec.ID, rec.CreatedAt = 1, newBackupID(rec.idName()), nextBackupTime(stateDir)
	c := &change{&rec, filepath.Join(backupsRoot(stateDir), rec.ID)}
	if err := os.MkdirAll(c.bundle, 0o700); err != nil {
		return "", fmt.Errorf("create backup bundle: %w", err)
	}
	err = capture(c)
	if err == nil {
		err = c.prepare()
	}
	if err != nil {
		return "", errors.Join(err, os.RemoveAll(c.bundle)) // nothing was changed yet
	}
	if err = do(); err == nil {
		err = c.complete(stateDir)
	}
	if err != nil {
		return "", rollbackError(stateDir, rec.ID, err)
	}
	return rec.ID, nil
}

// inOrder makes the steps of a change. The order matters: the computer can stop between any two
// of them, and then nothing may be lost, and Git may not see the access token.
func inOrder(steps ...func() error) error {
	for n, step := range steps {
		err := atStep(n)
		if err == nil {
			err = step()
		}
		if err != nil {
			return err
		}
	}
	return nil
}

// atStep lets a test stop a change before one of its steps, or make the step fail.
var atStep = func(n int) error { return nil }

// idName is the part of the id that people can read.
func (rec *BackupRecord) idName() string {
	switch {
	case rec.Kind == "restore":
		return "undo-restore"
	case rec.Kind == "import":
		return "onboard"
	}
	return rec.RepoSlug
}

// nextBackupTime returns the time for a new backup. The list is sorted by it, and a restore of
// an old backup looks for the next one, so two backups never have the same time.
func nextBackupTime(stateDir string) string {
	now := time.Now().UTC().Truncate(time.Second)
	if list, err := ListBackups(stateDir); err == nil && len(list) > 0 {
		last, err := time.Parse(time.RFC3339, list[0].CreatedAt)
		if err == nil && !last.Before(now) && last.Sub(now) < time.Minute {
			now = last.Add(time.Second)
		}
	}
	return now.Format(time.RFC3339)
}

func (rec *BackupRecord) capture(bundle, kind, vendor, path string) error {
	for _, item := range rec.Items {
		if item.OriginalPath == path {
			return nil
		}
	}
	item, err := snapshotPath(bundle, kind, vendor, path)
	if err != nil {
		return err
	}
	rec.Items = append(rec.Items, item)
	return nil
}

func (c *change) save(kind, vendor, path string) error {
	return c.capture(c.bundle, kind, vendor, path)
}

// savePlaces saves all that MCPScope may change for the config of some agents of a repository.
func (c *change) savePlaces(m *manifest.Manifest, slug string, agents []string, opts renderer.Options) error {
	places, err := renderer.Places(m, slug, agents, opts)
	if err != nil {
		return err
	}
	for _, p := range places {
		if err := c.save(p.Kind, p.Agent, p.Path); err != nil {
			return err
		}
		if p.Moved {
			c.at(p.Path).Moved = true
		}
	}
	return nil
}

// plan notes the settings that the change is going to save. When it is stopped in the middle, a
// restore knows from them what the change did, and does not have to guess.
func (c *change) plan(after *manifest.Manifest) error {
	path := filepath.Join(c.bundle, "planned.json")
	if err := manifest.Save(path, after); err != nil {
		return err
	}
	return errors.Join(c.noteSettings(path), os.Remove(path))
}

// noteSettings keeps a copy of the settings after the change.
func (c *change) noteSettings(path string) error {
	after, raw, err := describe(realPath(path))
	if err != nil || after.EntryType != "file" {
		return err
	}
	item := c.item("manifest")
	item.AfterRel = filepath.Join("objects", after.SHA256)
	return writePrivateFile(filepath.Join(c.bundle, item.AfterRel), raw, 0o600)
}

func (c *change) prepare() error {
	if err := verifySnapshots(c.bundle, c.restoreItems(true)); err != nil {
		return err
	}
	return saveReceipt(c.bundle, c.BackupRecord)
}

// complete records what the change made of the files that other programs change too. Without
// that, a restore could not tell the change from later work.
func (c *change) complete(stateDir string) error {
	for i := range c.Items {
		item := &c.Items[i]
		var err error
		switch item.Kind {
		case "manifest":
			err = c.noteSettings(item.OriginalPath)
		case "vault":
			err = c.completeVault(item, stateDir)
		case "global_config":
			err = c.completeGlobal(item)
		case "repo_stub", "legacy":
			err = c.completeFile(item)
		}
		if err != nil {
			return err
		}
	}
	c.CompletedAt = time.Now().UTC().Format(time.RFC3339)
	return saveReceipt(c.bundle, c.BackupRecord)
}

// completeVault notes which keys came with the servers that the change added.
func (c *change) completeVault(item *BackedUpItem, stateDir string) error {
	now, _, err := describe(item.OriginalPath)
	if err != nil {
		return err
	}
	item.AfterSHA256 = now.SHA256
	settings := c.item("manifest")
	if settings == nil || settings.AfterRel == "" || settings.AfterRel == settings.SnapshotRel {
		return nil
	}
	before, after, err := c.manifests(c.bundle)
	if err != nil {
		return err
	}
	store, err := oauth.NewStore(stateDir) // only to read: the caller has the lock
	if err != nil {
		return err
	}
	for name, srv := range after.Servers {
		if _, known := before.Servers[name]; known {
			continue
		}
		for _, ref := range vaultedRefs(srv) {
			if key, ok := store.Get(oauth.HeaderServerID(ref), srv.URL); ok {
				item.StoredKeys = append(item.StoredKeys, KeyRef{ref, srv.URL, key.UpdatedAt})
			}
		}
	}
	return nil
}

// completeFile notes how the change left a file of a repository, because it also saves files that it
// then does not have to touch. The entries tell a restore what to take back when the file is another one
// by then.
func (c *change) completeFile(item *BackedUpItem) error {
	now, _, err := describe(item.OriginalPath)
	if err != nil {
		return err
	}
	if item.AfterSHA256, item.AfterMode = now.sum(), now.Mode; !item.isConfig() && item.EntryType != "symlink" {
		return nil
	}
	f, saved, text, err := item.around(c.bundle)
	if err == nil {
		item.ByEntry = item.note(f, saved, text)
	}
	return err
}

func (c *change) completeGlobal(item *BackedUpItem) error {
	saved, err := item.content(c.bundle)
	if err != nil {
		return err
	}
	now, text, err := describe(realPath(item.OriginalPath))
	if err != nil {
		return err
	}
	item.AfterSHA256 = now.sum()
	item.ByEntry = item.note(item.config(), saved, text) // so far it had the plan
	return nil
}

// note says which entries a change takes out of a config file, and which ones it puts there. It is not ok
// when nobody can compare the two texts.
func (item *BackedUpItem) note(f configFile, before, after []byte) (ok bool) {
	removed, added, ok := f.compare(before, after)
	item.Removed, item.Added = refsOf(removed), refsOf(added)
	return ok
}

// around returns the saved text of the config file of a repository that an item is about, and the text of
// today. The item can also be a link to its folder. Such a folder has at least the file with the servers.
func (item *BackedUpItem) around(bundle string) (f configFile, saved, now []byte, err error) {
	f = configFile{item.OriginalPath, true}
	name, behind := serverFile[item.Vendor], item.Referent
	if item.EntryType == "symlink" && name != "" && filepath.Base(f.path) != name {
		f.path = filepath.Join(f.path, name)
		if behind != nil && behind.EntryType == "dir" {
			saved, err = readFile(filepath.Join(bundle, behind.SnapshotRel, name))
		}
	} else {
		saved, err = item.content(bundle)
	}
	if err != nil {
		return f, nil, nil, err
	}
	if now, err = readFile(f.path); errors.Is(err, syscall.EISDIR) {
		err = nil // the item is a whole folder
	}
	return f, saved, now, err
}

// manifests returns the settings of MCPScope before and after the change. Settings that did not
// exist are nil.
func (rec *BackupRecord) manifests(bundle string) (before, after *manifest.Manifest, err error) {
	item := rec.item("manifest")
	if item == nil {
		return nil, nil, nil
	}
	saved := item
	if item.Referent != nil { // the settings are a link to a file somewhere else
		saved = item.Referent
	}
	if saved.SnapshotRel != "" {
		if before, err = manifest.Load(filepath.Join(bundle, saved.SnapshotRel)); err != nil {
			return nil, nil, err
		}
	} else {
		before = emptyManifest(manifest.DefaultBroker())
	}
	if item.AfterRel != "" {
		after, err = manifest.Load(filepath.Join(bundle, item.AfterRel))
	}
	return before, after, err
}

func emptyManifest(broker manifest.BrokerConfig) *manifest.Manifest {
	return &manifest.Manifest{
		SchemaVersion: manifest.SchemaVersion, Broker: broker,
		Servers: map[string]manifest.ServerConfig{}, Repos: map[string]manifest.RepoConfig{},
	}
}

// content returns the saved text of a file, also when it is behind a link. It is nil when there
// was no file.
func (item *BackedUpItem) content(bundle string) ([]byte, error) {
	if item = item.file(); item.EntryType != "file" {
		return nil, nil
	}
	return os.ReadFile(filepath.Join(bundle, item.SnapshotRel))
}

// putTextBack writes the saved text of a file word for word. now is the file that has its place today, with its
// text: it can be behind a link that the user made since then.
func (item *BackedUpItem) putTextBack(bundle string, now BackedUpItem, text []byte) error {
	saved, err := item.content(bundle)
	if err != nil {
		return err
	}
	return now.replace(text, saved, os.FileMode(item.file().Mode))
}

// file returns what a saved link leads to, or the item itself.
func (item *BackedUpItem) file() *BackedUpItem {
	if item.Referent != nil {
		return item.Referent
	}
	return item
}

// rollbackError undoes a change that failed with cause. Its caller holds the locks, which
// Restore would wait for. The backup goes away only when everything is as it was before.
func rollbackError(stateDir, id string, cause error) error {
	rec, err := readReceipt(stateDir, id)
	if err == nil {
		err = rec.rollback(filepath.Join(backupsRoot(stateDir), id))
	}
	if err != nil {
		return errors.Join(cause, fmt.Errorf("rollback failed (backup %s): %w", id, err))
	}
	return dropRolledBack(stateDir, id, cause)
}

// rollback puts everything back that the backup holds. Unlike a restore it is exact, because the
// change was stopped a moment ago and there is no later work yet. It goes on after an error, so
// that as much as possible comes back. At the end it looks at everything, and names what is not as
// it was: a write that reports no error can still have gone to another place.
func (rec *BackupRecord) rollback(bundle string) error {
	items := rec.restoreItems(false)
	if err := verifySnapshots(bundle, items); err != nil {
		return err
	}
	slices.Reverse(items) // the settings go back last
	slices.SortStableFunc(items, func(a, b BackedUpItem) int { return foldersFirst(&a, &b) })
	steps := []func() error{func() error { // the files that come back can have the access token
		for _, item := range items {
			if item.Kind == "exclude" {
				saved, _ := item.content(bundle)
				_, _ = renderer.AddExcludeLines(item.OriginalPath, lineSet(saved)...) // an error comes again below
			}
		}
		return nil
	}}
	reasons := make([]error, len(items))
	for i := range items {
		steps = append(steps, func() error { reasons[i] = items[i].goBack(bundle); return nil })
	}
	if err := inOrder(steps...); err != nil {
		return err
	}
	var left []string
	for i, item := range items {
		if item.isBack(bundle) { // then an error in between does not matter
			continue
		}
		note := renderer.Tilde(item.OriginalPath) + " is different"
		if reasons[i] != nil {
			note = renderer.FileError(item.OriginalPath, reasons[i]).Error()
		}
		left = append(left, note)
	}
	if len(left) == 0 {
		return nil
	}
	return fmt.Errorf("not everything is as it was before the change:\n  %s\nThe backup has these files as they were. When nothing is in the way any more, put them back with: mcpscope restore %s", strings.Join(left, "\n  "), rec.ID)
}

// foldersFirst is the order in which things go back. Folders and links come first, because files belong
// into them. While a link stands where a folder was, a file would go to the owner of another folder.
func foldersFirst(a, b *BackedUpItem) int { return a.rank() - b.rank() }

func (item *BackedUpItem) rank() int {
	_, err := os.Readlink(item.OriginalPath)
	switch {
	case item.EntryType == "dir":
		return -2
	case item.EntryType == "symlink", err == nil:
		return -1
	}
	return 0
}

// goBack makes a path what it was before the change.
func (item *BackedUpItem) goBack(bundle string) error {
	now, _, err := describe(item.OriginalPath)
	switch {
	case err != nil || item.sameAs(now):
		return err
	case item.Kind == "referent" && now.EntryType != "absent":
		return nil // it is behind a link of the owner, and no change writes there
	case item.RealDir != "" && realPath(filepath.Dir(item.OriginalPath)) != item.RealDir:
		return errors.New("its folder is a link to another one now")
	case item.Kind == "global_config" && now.EntryType != "absent" && (item.EntryType == "symlink") != (now.EntryType == "symlink"):
		return errors.New("another program put something else in its place") // no change does that there
	case item.Kind == "global_config" && item.EntryType != "symlink":
		if err = item.putGlobalBack(bundle); errors.Is(err, errNoGlobal) { // without entries, only the whole text helps
			err = item.putBack(bundle, now)
		}
		return err
	case item.Kind == "codex_trust":
		return editGlobal(item.OriginalPath, func(now []byte) ([]byte, error) {
			text, err := item.trustBack(bundle, string(now))
			return []byte(text), err
		})
	case item.EntryType == "absent" && item.Kind != "destination" && now.EntryType == "dir" && now.sum() != item.AfterSHA256:
		return errors.New("there is a folder now that has other files") // see restoration.capture
	}
	return item.putBack(bundle, now)
}

// putGlobalBack takes back what a change did to a global agent config, which the agent can have
// written in the same moment. The file behind a link has an item of its own.
func (item *BackedUpItem) putGlobalBack(bundle string) error {
	saved, err := item.content(bundle)
	if err != nil {
		return err
	}
	return editFile(item.OriginalPath, os.FileMode(item.Mode), func(now []byte) ([]byte, error) {
		if now == nil {
			return saved, nil
		}
		f := item.config()
		removed, added, _ := f.compare(saved, now)
		text, _, err := f.takeBack(saved, now, takenEntries{refsOf(removed), refsOf(added)})
		return text, err
	})
}

// isBack reports whether a path is as the backup has it. Of a global agent config only the servers count, or how
// much Codex trusts a folder, because its agent can have changed the rest in the meantime.
func (item *BackedUpItem) isBack(bundle string) bool {
	now, text, err := describe(item.OriginalPath)
	if err != nil || item.sameAs(now) {
		return err == nil
	}
	if item.Kind == "codex_trust" {
		back, err := item.trustBack(bundle, string(text))
		return err == nil && back == string(text)
	}
	saved, err := item.content(bundle)
	if err != nil || item.Kind != "global_config" || item.EntryType == "symlink" || now.EntryType != "file" {
		return false
	}
	removed, added, ok := item.config().compare(saved, text)
	return ok && len(removed)+len(added) == 0
}

// putBack makes a path what it was. now says what is there.
func (item *BackedUpItem) putBack(bundle string, now BackedUpItem) error {
	switch item.EntryType {
	case "absent":
		return item.remove(now)
	case "file":
		if now.EntryType == "dir" {
			return errors.New("there is a folder now")
		}
		raw, err := os.ReadFile(filepath.Join(bundle, item.SnapshotRel))
		if err != nil {
			return err
		}
		mode := os.FileMode(item.Mode)
		if mode == 0 {
			mode = 0o600
		}
		return writePrivateFile(item.OriginalPath, raw, mode)
	case "dir":
		return replaceDir(filepath.Join(bundle, item.SnapshotRel), item.OriginalPath)
	case "symlink":
		if err := item.clear(now); err != nil {
			return err
		}
		if err := os.MkdirAll(filepath.Dir(item.OriginalPath), 0o700); err != nil {
			return err
		}
		return os.Symlink(item.SymlinkTarget, item.OriginalPath)
	}
	return fmt.Errorf("unknown entry type %q", item.EntryType)
}

// remove deletes what was not there before, and the folders above it that were not there either. When it
// is a whole folder, the caller knows that nobody else has files in it.
func (item *BackedUpItem) remove(now BackedUpItem) error {
	remove := os.Remove
	if now.EntryType == "dir" {
		remove = os.RemoveAll
	}
	if err := remove(item.OriginalPath); err != nil && !os.IsNotExist(err) {
		return err
	}
	item.removeFolders()
	return nil
}

// removeFolders removes the folders above a path that were not there before the change.
func (item *BackedUpItem) removeFolders() {
	dir := filepath.Dir(item.OriginalPath)
	for range item.NewFolders {
		if err := syscall.Rmdir(dir); err != nil && !os.IsNotExist(err) { // somebody else uses it, or put a link there
			return
		}
		dir = filepath.Dir(dir)
	}
}

// ownFiles are the files that MCPScope puts into a folder where an old version had a link, and
// serverFile the one of them with the servers.
var (
	ownFiles   = map[string][]string{"codex": {"config.toml"}, "agy": {"plugin.json", "mcp_config.json"}}
	serverFile = map[string]string{"claude": ".mcp.json", "codex": "config.toml", "agy": "mcp_config.json", "opencode": "opencode.json"}
)

// clear makes room for a link. A real folder goes away only when nobody else has files in it.
func (item *BackedUpItem) clear(now BackedUpItem) error {
	if now.EntryType == "dir" {
		for _, name := range ownFiles[item.Vendor] {
			if err := os.Remove(filepath.Join(item.OriginalPath, name)); err != nil && !os.IsNotExist(err) {
				return err
			}
		}
	}
	if err := os.Remove(item.OriginalPath); err != nil && !os.IsNotExist(err) {
		return err
	}
	return nil
}
