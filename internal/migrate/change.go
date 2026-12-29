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

	"github.com/brandonwie/mcpscope/internal/gitrepo"
	"github.com/brandonwie/mcpscope/internal/manifest"
	"github.com/brandonwie/mcpscope/internal/oauth"
	"github.com/brandonwie/mcpscope/internal/renderer"
)

// change is one change of MCPScope together with the backup that can take it back.
//
// MCPScope knows what it wrote, and it never guesses that from a look at the disk afterwards. The owner and other
// programs write into the same files, also in the same second, and their work is no part of the change. So each write
// goes through put, which notes it in the backup right before it happens. A rollback and every later restore take back
// what the notes say and nothing else, also when the computer stopped in the middle. Only the settings of MCPScope, its
// receipts and its key store need no notes, because nobody writes there without their lock.
type change struct {
	*BackupRecord
	state, bundle string
	wrote         map[string]string       // the sum of what this change left at a path
	first         map[string]BackedUpItem // the items as they were before somebody else worked there too, by path
	failed        bool                    // it goes back now
	met           func() error            // is called when somebody else worked at a path that this change is about to write
	names         map[string]string       // the folders that a step names in its own way, and their names in the backup
}

// withBackup makes a change that a backup can take back. capture saves everything that the
// change can touch, and an error there leaves nothing behind. When do fails, everything goes
// back to the way it was, and the error says so. last runs after do and before complete (for
// example updating the key store), so a stop before last never marks the backup complete.
// The caller holds the locks. The id of the backup is empty when the change was not made.
func withBackup(stateDir string, rec BackupRecord, capture, do func(*change) error, last ...func() error) (id string, err error) {
	_, _ = dropLeftovers(stateDir) // one that stays harms nobody, and `mcpscope backups delete` names it
	rec.SchemaVersion, rec.ID, rec.CreatedAt = 1, newBackupID(rec.idName()), nextBackupTime(stateDir)
	c := &change{BackupRecord: &rec, state: stateDir, bundle: filepath.Join(backupsRoot(stateDir), rec.ID), wrote: map[string]string{}, first: map[string]BackedUpItem{}}
	if err := errors.Join(manifest.PrivateDir(backupsRoot(stateDir)), os.MkdirAll(c.bundle, 0o700)); err != nil {
		return "", fmt.Errorf("create backup bundle: %w", err)
	}
	defer holdBundle(c.bundle)()
	err = capture(c)
	if err == nil {
		err = c.prepare()
	}
	if err != nil {
		return "", errors.Join(err, os.RemoveAll(c.bundle)) // nothing was changed yet
	}
	for _, step := range append(append([]func() error{func() error { return do(c) }}, last...), c.complete) {
		if err := step(); err != nil {
			return "", c.rollbackError(err)
		}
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
	case rec.GlobalServer != "":
		return "global-" + rec.GlobalServer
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
		if err == nil && !last.Before(now) {
			now = last.Add(time.Second)
		}
	}
	return now.Format(time.RFC3339)
}

// named returns a path as the backup has it. Git and the settings can write the same folder in two ways, because most
// disks of a Mac take upper and lower case for the same. Under two names, a restore would take a file back twice.
func (c *change) named(path string) string {
	for dir, name := range c.names {
		if rel, inside := strings.CutPrefix(path, dir+"/"); inside {
			return filepath.Join(name, rel)
		}
	}
	return path
}

// save puts a path into the backup as it is now.
func (c *change) save(kind, vendor, path string) error {
	path = c.named(path)
	if c.at(path) != nil {
		return nil
	}
	item, err := snapshotPath(c.bundle, kind, vendor, path)
	if err != nil {
		return err
	}
	if !slices.Contains(locked, kind) {
		item.untouch()
	}
	c.Items = append(c.Items, item)
	return nil
}

// locked are the kinds of files in which nobody writes without a lock.
var locked = []string{"manifest", "vault", "receipt", "global_record"}

// savePlaces saves all that MCPScope may change for the config of some agents of a repository. With folders, those are
// the only ones of the repository in which it changes something.
func (c *change) savePlaces(m *manifest.Manifest, slug string, agents []string, opts renderer.Options, folders ...string) error {
	places, err := renderer.Places(m, slug, agents, opts)
	if err != nil {
		return err
	}
	for _, p := range places {
		if len(folders) > 0 && slices.Contains([]string{"repo_stub", "legacy"}, p.Kind) && !within(folders, p.Path) {
			continue
		}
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
	if c.item("manifest") != nil {
		c.settle()
	}
	return saveReceipt(c.bundle, c.BackupRecord)
}

// complete ends the notes of the change.
func (c *change) complete() error {
	if vault := c.item("vault"); vault != nil {
		if err := c.completeVault(vault, c.state); err != nil {
			return err
		}
	}
	c.CompletedAt = max(c.CreatedAt, time.Now().UTC().Format(time.RFC3339))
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

// note says which entries a change takes out of a config file, and which ones it puts there. It is not ok
// when nobody can compare the two texts.
func (item *BackedUpItem) note(f configFile, before, after []byte) (ok bool) {
	removed, added, ok := f.compare(before, after)
	item.Removed, item.Added = refsOf(removed), refsOf(added)
	return ok
}

// servers returns the saved text of the config file that an item is about. The item can also be a link to its folder.
// Such a folder has at least the file with the servers. f has no path when the item is about something else.
func (item *BackedUpItem) servers(bundle string) (f configFile, saved []byte, err error) {
	f = item.config()
	if name := serverFile[item.Vendor]; item.Kind == "repo_stub" && filepath.Base(f.path) != name {
		if item.EntryType != "symlink" { // such as the file that names the plugin of Antigravity
			return configFile{}, nil, nil
		}
		if f.path = filepath.Join(f.path, name); item.Referent != nil && item.Referent.EntryType == "dir" {
			saved, err = readFile(filepath.Join(bundle, item.Referent.SnapshotRel, name))
		}
		return f, saved, err
	}
	if !slices.Contains([]string{"repo_stub", "global_config", lostServers}, item.Kind) {
		f.path = ""
	}
	saved, err = item.content(bundle)
	return f, saved, err
}

// around returns the saved text of this config file, and the text of today.
func (item *BackedUpItem) around(bundle string) (f configFile, saved, now []byte, err error) {
	if f, saved, err = item.servers(bundle); err != nil {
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
		SchemaVersion: manifest.InitialSchema, Broker: broker,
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

// file returns what a saved link leads to, or the item itself.
func (item *BackedUpItem) file() *BackedUpItem {
	if item.Referent != nil {
		return item.Referent
	}
	return item
}

// rollbackError undoes a change that failed with cause. The caller holds the locks. The backup goes away
// only when everything is as it was before.
func (c *change) rollbackError(cause error) error {
	c.failed = true
	if c.CompletedAt != "" { // from now on the notes have to tell again what is left of the change
		c.CompletedAt = ""
		_ = saveReceipt(c.bundle, c.BackupRecord)
	}
	if err := c.rollback(); err != nil {
		return errors.Join(cause, fmt.Errorf("rollback failed (backup %s): %w", c.ID, err))
	}
	return dropRolledBack(c.state, c.ID, cause)
}

// rollback takes the change back. It goes on after an error, so that as much as possible comes back. At the
// end it looks at everything, and names what is not as it was: somebody else can have worked there at the same
// time, and a write that reports no error can still have gone to another place.
func (c *change) rollback() error {
	if err := verifySnapshots(c.bundle, c.restoreItems(false)); err != nil {
		return err
	}
	var items []*BackedUpItem
	for i := range c.Items {
		if c.Items[i].Kind != "source" {
			items = append(items, &c.Items[i])
		}
	}
	slices.Reverse(items) // the settings go back last
	slices.SortStableFunc(items, foldersFirst)
	var steps []func() error
	reasons := make([]error, len(items))
	for i, item := range items {
		steps = append(steps, func() error { reasons[i] = c.goBack(item); return nil })
	}
	if err := inOrder(steps...); err != nil {
		return err
	}
	var left []string
	again := ""
	for i, item := range items {
		was := c.asSaved(item)
		if was.isBack(c.bundle) { // then an error in between does not matter
			continue
		}
		note := renderer.Tilde(item.OriginalPath) + ": " + errOthers.Error() + ", so it stays as it is now"
		reason, hidden := reasons[i], c.stillHidden(item)
		switch {
		case reason != nil && !errors.Is(reason, errOthers) && !errors.Is(reason, errNoGlobal):
			note = renderer.FileError(item.OriginalPath, reason).Error()
		case len(hidden) == 1:
			note = renderer.Tilde(item.OriginalPath) + " still hides temporary files from Git"
		case len(hidden) > 1:
			note = renderer.Tilde(item.OriginalPath) + " still hides " + inWords(hidden[1:]) + " from Git"
		}
		if c.keepsToken(item) {
			note += ". The entries of MCPScope and its access token are still in it"
		}
		if rel := was.target().SnapshotRel; rel != "" {
			note += ". What was there before is in " + renderer.Tilde(filepath.Join(c.bundle, rel))
		}
		if left = append(left, note); item.touched() {
			again = "\nWhen nothing is in the way any more, take back the rest with: mcpscope restore " + c.ID
		}
	}
	if len(left) == 0 {
		return nil
	}
	return fmt.Errorf("not everything is as it was before the change:\n  %s%s", strings.Join(left, "\n  "), again)
}

// asSaved returns an item as it was before somebody else worked there too.
func (c *change) asSaved(item *BackedUpItem) *BackedUpItem {
	if was, met := c.first[item.OriginalPath]; met {
		return &was
	}
	return item
}

// keepsToken reports whether the access token of MCPScope came into a config file with the change and is still in it.
func (c *change) keepsToken(item *BackedUpItem) bool {
	_, saved, now, err := c.asSaved(item).around(c.bundle)
	return err == nil && renderer.HasToken(now) && !renderer.HasToken(saved)
}

// stillHidden returns the lines of an exclude file that have to stay when the change goes back, because they hide a file
// that did not go back. Then the first one is that for temporary files.
func (c *change) stillHidden(exclude *BackedUpItem) (lines []string) {
	if exclude.Kind != "exclude" {
		return nil
	}
	var folders []string
	for i := range c.Items {
		item := &c.Items[i]
		if item.Kind != "repo_stub" {
			continue
		}
		dir := item.folder()
		path, line, err := renderer.ExcludeFile(dir, item.Vendor)
		if err != nil || path != exclude.OriginalPath {
			continue
		}
		if !slices.Contains(folders, dir) {
			folders = append(folders, dir)
		}
		if c.keepsToken(item) && !slices.Contains(lines, line) {
			lines = append(lines, line)
		}
	}
	if len(lines) > 0 || slices.ContainsFunc(folders, renderer.NeedsTempLine) {
		lines = append([]string{renderer.TempLine}, lines...)
	}
	return lines
}

// foldersFirst is the order in which things go back. Folders and links come first, because files belong
// into them. While a link stands where a folder was, a file would go to the owner of another folder.
func foldersFirst(a, b *BackedUpItem) int { return a.rank() - b.rank() }

func (item *BackedUpItem) rank() int {
	_, err := os.Readlink(item.OriginalPath)
	switch {
	case item.Kind == "manifest":
		return 2
	case item.Kind == "exclude": // only after we know which files could go back
		return 1
	case item.EntryType == "dir":
		return -2
	case item.EntryType == "symlink", err == nil:
		return -1
	}
	return 0
}

// goBack takes the change out of one place. What somebody else did there stays, and when nobody can tell the
// two from each other, the whole place does.
func (c *change) goBack(item *BackedUpItem) error {
	saved := item.target()
	now, _, err := describe(saved.OriginalPath)
	isFile := func(i *BackedUpItem) bool { return i.EntryType == "file" || i.EntryType == "absent" }
	switch {
	case err != nil:
		return err
	case saved.sameAs(now):
		saved.removeFolders() // a write that failed can have made them
		return nil
	case item.Kind == "manifest" && now.sum() != filepath.Base(item.AfterRel):
		return errOthers
	case slices.Contains(locked, item.Kind):
		return saved.putBack(c.bundle, now)
	case !item.touched():
		return nil
	case saved.RealDir != "" && realPath(filepath.Dir(saved.OriginalPath)) != saved.RealDir:
		return errors.New("its folder is a link to another one now")
	case isFile(saved) && isFile(&now):
		if hidden := c.stillHidden(item); len(hidden) > 0 { // its files had their turn before
			part := *item
			part.Added = slices.DeleteFunc(slices.Clone(item.Added), func(e EntryRef) bool { return slices.Contains(hidden, e.Name) })
			part.AfterSHA256, item = mixed, &part
		}
		err := c.goBackFile(item, saved)
		saved.removeFolders()
		return err
	case !isLeft(item.AfterSHA256, now):
		return errOthers
	}
	return c.goBackEntry(item, saved, now)
}

// rollbackGuard checks Git tracking and lock state for a repository item before rollback writes or removes it.
func (c *change) rollbackGuard(item *BackedUpItem, retry bool) (func() error, error) {
	if c.GlobalServer != "" && item.Kind == "global_config" {
		return (personalEntry{Path: item.OriginalPath, Target: item.place()}).guard()
	}
	if item.Kind != "repo_stub" && item.Kind != "legacy" {
		return nil, nil
	}
	dir, path := item.folder(), item.OriginalPath
	if dir == "" {
		return nil, nil
	}
	if _, locErr := gitrepo.Locate(dir); gitrepo.IsOutside(locErr) {
		return nil, nil
	} else if locErr != nil {
		return nil, fmt.Errorf("Git gave no answer: %w", locErr)
	}
	var lock string
	if retry {
		lock = gitrepo.WaitLock(dir, time.Second)
	} else {
		lock = gitrepo.Settled(dir, time.Second)
	}
	if lock != "" {
		return nil, fmt.Errorf("Git is changing this folder at the moment. If no Git command runs here, delete %s", lock)
	}
	w := gitrepo.WatchIndex(dir)
	if rel, err := filepath.Rel(dir, path); err == nil {
		if tracked, err := renderer.GitTracked(dir, rel); err != nil {
			return nil, fmt.Errorf("Git gave no answer: %w", err)
		} else if tracked {
			return nil, errors.New("Git shares it now")
		}
	}
	return func() error {
		if w.Changed() {
			return renderer.ErrFileChanged
		}
		return nil
	}, nil
}

func (c *change) goBackFile(item, saved *BackedUpItem) error {
	retry := false
	return renderer.Again(func() error {
		ready, err := c.rollbackGuard(item, retry)
		retry = true
		if err != nil {
			return err
		}
		return c.editFileOnce(saved.OriginalPath, os.FileMode(saved.Mode), ready, func(now []byte) ([]byte, error) {
			text, _, err := item.without(c.bundle, now)
			if err == nil {
				err = item.hide(c.options(), text)
			}
			return text, err
		})
	})
}

func (c *change) goBackEntry(item, saved *BackedUpItem, now BackedUpItem) error {
	retry := false
	return renderer.Again(func() error {
		ready, err := c.rollbackGuard(item, retry)
		retry = true
		if err != nil {
			return err
		}
		return c.putBackGuarded(item.place(), saved, nil, c.bundle, now, ready)
	})
}

// putBack makes a path what a backup has. now says what is there, and text what a file has then. For a folder or a link
// that has to go first. It is a write of its own, because the second one can fail.
func (c *change) putBack(path string, saved *BackedUpItem, text []byte, bundle string, now BackedUpItem) error {
	return c.putBackGuarded(path, saved, text, bundle, now, nil)
}

func (c *change) putBackGuarded(path string, saved *BackedUpItem, text []byte, bundle string, now BackedUpItem, ready func() error) error {
	if now.EntryType != "absent" && (saved.EntryType == "dir" || saved.EntryType == "symlink") {
		none := &BackedUpItem{EntryType: "absent", OriginalPath: saved.OriginalPath}
		if err := c.put(path, none, nil, func() error { return none.putBackWith(bundle, now, ready) }); err != nil {
			return err
		}
	}
	return c.put(path, saved, text, func() error { return saved.putBackWith(bundle, now, ready) })
}

// isBack reports whether a path is as the backup has it. Of a global agent config only the servers count, or how
// much Codex trusts a folder, because its agent can have changed the rest in the meantime.
func (item *BackedUpItem) isBack(bundle string) bool {
	saved := item.target()
	if link, _, err := describe(item.OriginalPath); saved != item && (err != nil || !item.sameAs(link)) {
		return false
	}
	now, text, err := describe(saved.OriginalPath)
	switch {
	case err != nil || saved.sameAs(now):
		return err == nil
	case item.Kind == "codex_trust":
		back, err := item.trustBack(bundle, string(text))
		return err == nil && back == string(text)
	case item.Kind != "global_config" || now.EntryType != "file":
		return false
	}
	before, err := item.content(bundle)
	removed, added, ok := item.config().compare(before, text)
	return err == nil && ok && len(removed)+len(added) == 0
}

// putBack makes a path what it was. now says what is there. A folder or a link only comes where nothing is.
func (item *BackedUpItem) putBack(bundle string, now BackedUpItem) error {
	return item.putBackWith(bundle, now, nil)
}

func (item *BackedUpItem) putBackWith(bundle string, now BackedUpItem, ready func() error) error {
	switch item.EntryType {
	case "absent":
		if ready != nil {
			if err := ready(); err != nil {
				return err
			}
		}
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
		if ready != nil {
			return renderer.Options{Ready: ready}.WriteFile(item.OriginalPath, raw, mode, now.EntryType == "absent")
		}
		if now.EntryType == "absent" {
			return renderer.NewFile(item.OriginalPath, raw, mode)
		}
		return writePrivateFile(item.OriginalPath, raw, mode)
	case "dir":
		if ready != nil {
			if err := ready(); err != nil {
				return err
			}
		}
		return copyDir(filepath.Join(bundle, item.SnapshotRel), item.OriginalPath)
	case "symlink":
		if ready != nil {
			if err := ready(); err != nil {
				return err
			}
		}
		if err := os.MkdirAll(filepath.Dir(item.OriginalPath), 0o700); err != nil {
			return err
		}
		return os.Symlink(item.SymlinkTarget, item.OriginalPath)
	}
	return fmt.Errorf("unknown entry type %q", item.EntryType)
}

// remove deletes what was not there before, and the folders above it that were not there either. When it is a whole
// folder, the caller knows from now that nobody else has files in it.
func (item *BackedUpItem) remove(now BackedUpItem) error {
	remove := os.Remove
	if now.EntryType == "dir" {
		remove = func(path string) error {
			return renderer.RemoveFolder(path, func(folder string) error {
				if is, _, err := describe(folder); err != nil || !now.sameAs(is) {
					return errors.Join(errOthers, err)
				}
				return nil
			})
		}
	}
	if err := remove(item.OriginalPath); err != nil && !os.IsNotExist(err) {
		return err
	}
	item.removeFolders()
	return nil
}

// removeFolders removes the folders above a path that were not there before the change, when nothing is in them.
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
