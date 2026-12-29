package migrate

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"syscall"
	"time"

	"github.com/brandonwie/mcpscope/internal/manifest"
	"github.com/brandonwie/mcpscope/internal/renderer"
)

// BackedUpItem records how one file, folder or link was before a change.
type BackedUpItem struct {
	Kind          string        `json:"kind"` // "manifest" | "vault" | "repo_stub" | "global_config" | "global_record" | "receipt" | "exclude" | "legacy" | "source" | "destination" | "codex_trust" | "referent" | "lost_servers"
	Vendor        string        `json:"vendor,omitempty"`
	OriginalPath  string        `json:"original_path"`
	EntryType     string        `json:"entry_type"` // "absent" | "file" | "symlink" | "dir"
	Mode          uint32        `json:"mode,omitempty"`
	Referent      *BackedUpItem `json:"referent,omitempty"`
	SymlinkTarget string        `json:"symlink_target,omitempty"`
	SnapshotRel   string        `json:"snapshot_rel,omitempty"`
	SHA256        string        `json:"sha256,omitempty"`
	RealDir       string        `json:"real_dir,omitempty"` // the folder that it is in, without links
	Moved         bool          `json:"moved,omitempty"`    // a config file of the repository that is behind a link of its owner. Like a global one, only entries of it change
	PrunedServers []string      `json:"pruned_servers,omitempty"`

	// What the change made of it, since version 0.4. A restore needs that to tell the change
	// from later work.
	NewFolders  int        `json:"new_folders,omitempty"`     // folders above an absent file that were absent too
	AfterRel    string     `json:"after_rel,omitempty"`       // the settings of MCPScope after the change
	AfterSHA256 string     `json:"after_sha256,omitempty"`    // what the change left there: see sum. Empty when nobody noted it
	AfterMode   uint32     `json:"after_mode,omitempty"`      // of that file
	Removed     []EntryRef `json:"removed_entries,omitempty"` // entries that left an agent config, or lines that left .git/info/exclude
	Added       []EntryRef `json:"added_entries,omitempty"`   // those that came
	ByEntry     bool       `json:"by_entry,omitempty"`        // Removed and Added have all that the change did to the entries
	StoredKeys  []KeyRef   `json:"stored_keys,omitempty"`     // keys that came into the key store
	TrustFolder string     `json:"trust_folder,omitempty"`    // of kind codex_trust: the folder that Codex trusts more or less since then
	TrustLevel  string     `json:"trust_level,omitempty"`     // of kind codex_trust: the level of that folder, empty when it has none
}

// KeyRef names a key in the key store, without its value.
type KeyRef struct {
	Ref       string    `json:"ref"`
	URL       string    `json:"url"`
	UpdatedAt time.Time `json:"updated_at"`
}

// BackupRecord is the durable receipt saved at ~/.mcpscope/backups/<id>/receipt.json.
type BackupRecord struct {
	GlobalServer  string         `json:"global_server,omitempty"` // a reversible change of one server's scope
	SchemaVersion int            `json:"schema_version"`
	ID            string         `json:"id"`
	Kind          string         `json:"kind"`                 // "connect" | "read_only" | "disconnect" | "agents" | "import" | "move" | "remove" | "trust" | "restore" | "lost"
	RestoreOf     string         `json:"restore_of,omitempty"` // of kind restore: the backup that was restored
	Server        string         `json:"server,omitempty"`     // of kind remove, and of the restore of one: the server that left all repositories
	SignedOut     bool           `json:"signed_out,omitempty"` // of kind remove: a sign-in went away, and no restore brings it back
	KeysRel       string         `json:"keys_rel,omitempty"`   // of kind remove, and of the restore of one: the keys of that server, encrypted
	Ahead         bool           `json:"ahead,omitempty"`      // of kind lost: a disconnect made it, while the files still had these servers
	GitFolder     string         `json:"git_folder,omitempty"` // of kind lost, and of the restore of one: the one that the folders of the repository share. Of others, the exclude file tells
	CreatedAt     string         `json:"created_at"`
	RepoSlug      string         `json:"repo_slug"`
	RepoPath      string         `json:"repo_path"`
	ManifestPath  string         `json:"manifest_path"`
	PlanSHA256    string         `json:"plan_sha256,omitempty"`
	Items         []BackedUpItem `json:"items"`
	CreatedPaths  []string       `json:"created_paths,omitempty"`
	CompletedAt   string         `json:"completed_at,omitempty"` // empty when the change was stopped in the middle
	RestoredAt    string         `json:"restored_at,omitempty"`
	bundle        string         // backup folder on disk, populated when read from stateDir
}

// kindOf names the change behind a backup. Up to version 0.3 the record did not say it.
func (rec *BackupRecord) kindOf() string {
	switch {
	case rec.Kind != "":
		return rec.Kind
	case rec.RepoPath != "":
		return "connect"
	case rec.RepoSlug == "home":
		return "move"
	}
	return "import"
}

// Finished reports whether the change behind a backup reached its end. Version 0.2 never said so, and its
// backups hold none of MCPScope's own records.
func (rec *BackupRecord) Finished() bool {
	oldKind := slices.Contains([]string{"connect", "import", "move"}, rec.kindOf())
	return rec.CompletedAt != "" || oldKind && !slices.ContainsFunc(rec.Items, func(item BackedUpItem) bool {
		return slices.Contains([]string{"receipt", "vault", "source"}, item.Kind)
	})
}

// Later returns the first change of the same thing that finished after a change that did not. A restore
// of the older one would only break what works since then. It is nil when there is none. One that is taken back
// does not count, and neither does the restore that did this. Nor does one that changed nothing: nobody can take it
// back. Lost servers are no change at all.
func (rec *BackupRecord) Later(all []BackupRecord) (later *BackupRecord) {
	if rec.Finished() {
		return nil
	}
	after := func(b BackupRecord) bool { return b.CreatedAt > rec.CreatedAt }
	for i, b := range all {
		if !b.replaces(rec) {
			continue // it leaves the older one alone
		}
		same := b.GlobalServer == rec.GlobalServer && b.RepoPath == rec.RepoPath && (rec.RepoPath != "" || b.RepoSlug == rec.RepoSlug && b.Server == rec.Server)
		undone := b.Kind == "lost" || b.RestoredAt != "" || slices.ContainsFunc(all, func(first BackupRecord) bool { return first.ID == b.RestoreOf && after(first) })
		if same && b.Finished() && after(b) && !undone && (later == nil || b.CreatedAt < later.CreatedAt) && b.changedAnything() {
			later = &all[i]
		}
	}
	return later
}

// replaces reports whether the work of an older change of the same thing is over. After a change that did nothing it
// is not. Neither is it after an import that covered other servers: only the older backup has its ones (or knows about
// keys written to the vault before the stop), and to bring them back breaks nothing.
func (rec *BackupRecord) replaces(old *BackupRecord) bool {
	if rec.RestoreOf != "" && rec.RestoreOf == old.ID {
		return slices.ContainsFunc(rec.Items, func(item BackedUpItem) bool { return item.changed() })
	}
	if old.isImport() {
		if taken := old.pruned(); len(taken) > 0 {
			return slices.ContainsFunc(rec.pruned(), func(entry string) bool { return slices.Contains(taken, entry) })
		}
		if planned := old.importServers(); len(planned) > 0 {
			got := rec.importServers()
			return len(got) > 0 && !slices.ContainsFunc(planned, func(name string) bool { return !slices.Contains(got, name) })
		}
	}
	return slices.ContainsFunc(rec.Items, func(item BackedUpItem) bool { return item.changed() })
}

// importServers returns the servers that an import added or changed in manifest.json,
// or pruned from global configs.
func (rec *BackupRecord) importServers() (names []string) {
	add := func(name string) {
		if name != "" && !slices.Contains(names, name) {
			names = append(names, name)
		}
	}
	for _, item := range rec.Items {
		if item.Kind == "global_config" {
			for _, e := range item.Removed {
				add(e.Name)
			}
		}
	}
	if rec.bundle != "" {
		if before, after, err := rec.manifests(rec.bundle); err == nil && before != nil && after != nil {
			for name, srv := range after.Servers {
				if prev, had := before.Servers[name]; !had || !sameJSON(prev, srv) {
					add(name)
				}
			}
		}
	}
	return names
}

// changed reports whether a finished change left something else at a place, also when a backup of an older version
// cannot tell. The records of MCPScope about its files do not count.
func (item *BackedUpItem) changed() bool {
	switch item.Kind {
	case "receipt", "global_record":
		return false
	case "manifest":
		return item.AfterRel != filepath.Join("objects", item.file().SHA256)
	case "vault":
		return item.AfterSHA256 != item.SHA256
	}
	return item.touched()
}

// isImport reports whether a change is an import from the global configs, or the restore of one.
func (rec *BackupRecord) isImport() bool {
	return rec.RepoPath == "" && rec.RepoSlug == "" && rec.Server == "" && rec.GlobalServer == ""
}

// pruned returns the servers that a change took out of the global configs, each with its file.
func (rec *BackupRecord) pruned() (entries []string) {
	for _, item := range rec.Items {
		for _, e := range item.Removed {
			if item.Kind == "global_config" {
				entries = append(entries, item.OriginalPath+"\x00"+e.key())
			}
		}
	}
	return entries
}

func backupsRoot(stateDir string) string {
	if stateDir == "" {
		stateDir = manifest.DefaultStateDir()
	}
	return manifest.BackupsDir(stateDir)
}

// backupTime is how the name of a backup begins.
const backupTime = "20060102-150405"

func newBackupID(slug string) string {
	var b [4]byte
	_, _ = rand.Read(b[:])
	safeSlug := strings.Map(func(r rune) rune {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '-' || r == '_' {
			return r
		}
		return '-'
	}, slug)
	if len(safeSlug) > 24 {
		safeSlug = safeSlug[:24]
	}
	return fmt.Sprintf("%s-%s-%s", time.Now().UTC().Format(backupTime), safeSlug, hex.EncodeToString(b[:]))
}

// describe tells what is at a path. It returns the content of a file too, so that a copy and its
// checksum are of the same moment.
func describe(path string) (item BackedUpItem, raw []byte, err error) {
	item.OriginalPath = path
	fi, err := os.Lstat(path)
	if noFile(err) {
		item.EntryType = "absent"
		return item, nil, nil
	}
	if err != nil {
		return item, nil, err
	}
	item.Mode = uint32(fi.Mode().Perm())
	switch {
	case fi.Mode()&os.ModeSymlink != 0:
		item.EntryType = "symlink"
		item.SymlinkTarget, err = os.Readlink(path)
	case fi.IsDir():
		item.EntryType = "dir"
		item.SHA256, err = renderer.TreeDigest(path)
	case fi.Mode().IsRegular():
		item.EntryType = "file"
		raw, err = os.ReadFile(path)
		item.SHA256 = digest(raw)
	default:
		err = fmt.Errorf("not a regular file: %s", path)
	}
	return item, raw, err
}

// sameAs reports whether what is at a path now is what a backup saved.
func (item *BackedUpItem) sameAs(now BackedUpItem) bool {
	sameMode := item.EntryType != "file" || item.Mode == 0 || item.Mode == now.Mode
	return item.EntryType == now.EntryType && item.SHA256 == now.SHA256 && item.SymlinkTarget == now.SymlinkTarget && sameMode
}

// sum tells what is at a path in one word, also for a link and for nothing.
func (item *BackedUpItem) sum() string {
	switch item.EntryType {
	case "absent":
		return "absent"
	case "symlink":
		return digest([]byte("link to " + item.SymlinkTarget))
	}
	return item.SHA256
}

// repo returns the name of the repository that a receipt is about.
func (item *BackedUpItem) repo() string {
	return strings.TrimSuffix(filepath.Base(item.OriginalPath), ".json")
}

// holds reports whether an item is a file that can have entries of MCPScope for an agent in a folder.
func (item *BackedUpItem) holds(dir, agent string) bool {
	if item.Vendor != agent {
		return false
	}
	switch item.Kind {
	case "repo_stub", "foreign_plugin":
		return item.folder() == dir
	case "global_config": // Claude Code's own settings for a folder
		return agent == "claude" && (item.AfterSHA256 == "" || slices.ContainsFunc(slices.Concat(item.Removed, item.Added), func(e EntryRef) bool {
			return len(e.Object) > 1 && e.Object[1] == dir
		}))
	}
	return false
}

// snapshotPath captures the exact pre-change state of origPath into bundleDir/objects/.
func snapshotPath(bundleDir, kind, vendor, origPath string) (BackedUpItem, error) {
	item, raw, err := describe(origPath)
	item.Kind, item.Vendor, item.RealDir = kind, vendor, realPath(filepath.Dir(origPath))
	var file *os.PathError
	if errors.Is(err, os.ErrPermission) && errors.As(err, &file) {
		err = fmt.Errorf("nothing was changed, because MCPScope may not read %s for the backup. Repair it with: %s", renderer.Tilde(file.Path), renderer.OpenCommand(file.Path))
	}
	if err != nil {
		return item, err
	}
	switch item.EntryType {
	case "absent":
		for dir := filepath.Dir(origPath); ; dir = filepath.Dir(dir) {
			if _, err := os.Lstat(dir); !errors.Is(err, os.ErrNotExist) {
				return item, nil
			}
			item.NewFolders++
		}
	case "symlink":
		real, err := filepath.EvalSymlinks(origPath)
		if os.IsNotExist(err) {
			return item, nil
		}
		if err != nil {
			return item, err
		}
		ref, err := snapshotPath(bundleDir, "referent", vendor, real)
		if err != nil {
			return item, err
		}
		item.Referent = &ref
	case "dir":
		item.SnapshotRel = filepath.Join("dirs", fmt.Sprintf("%d-%s", time.Now().UnixNano(), filepath.Base(origPath)))
		dst := filepath.Join(bundleDir, item.SnapshotRel)
		if rel, e := filepath.Rel(origPath, dst); e == nil && filepath.IsLocal(rel) {
			return item, fmt.Errorf("backup would contain itself: %s", origPath)
		}
		if err := copyDirPrivate(origPath, dst); err != nil {
			return item, err
		}
	case "file":
		item.SnapshotRel = filepath.Join("objects", item.SHA256)
		if err := writePrivateFile(filepath.Join(bundleDir, item.SnapshotRel), raw, 0o600); err != nil {
			return item, err
		}
	}
	return item, nil
}

func digest(raw []byte) string {
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:])
}

func saveReceipt(bundleDir string, rec *BackupRecord) error {
	raw, err := json.MarshalIndent(rec, "", "  ")
	if err != nil {
		return err
	}
	raw = append(raw, '\n')
	return writePrivateFile(filepath.Join(bundleDir, "receipt.json"), raw, 0o600)
}

// ListBackups returns all saved backup receipts sorted newest-first. It leaves out what it cannot read: see
// DamagedSince.
func ListBackups(stateDir string) ([]BackupRecord, error) {
	list, _, err := readBackups(stateDir)
	return list, err
}

// DamagedSince returns the folders of the backups that MCPScope cannot read and that can be newer than another one.
// Without an id, these are all.
func DamagedSince(stateDir, id string) (dirs []string, err error) {
	began := func(name string) string { return name[:min(len(name), len(backupTime))] }
	_, dirs, err = readBackups(stateDir)
	return slices.DeleteFunc(dirs, func(dir string) bool { return began(filepath.Base(dir)) < began(id) }), err
}

// readBackups returns the receipts, and the folders with one that nobody can read. A folder without a receipt is no
// backup: its change never began, or somebody is just deleting it.
func readBackups(stateDir string) (out []BackupRecord, damaged []string, err error) {
	root := backupsRoot(stateDir)
	entries, err := os.ReadDir(root)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return []BackupRecord{}, nil, nil
		}
		return nil, nil, err
	}
	out = make([]BackupRecord, 0, len(entries))
	for _, e := range entries {
		if !e.IsDir() {
			continue
		}
		raw, err := os.ReadFile(filepath.Join(root, e.Name(), "receipt.json"))
		if noFile(err) {
			continue
		}
		var rec BackupRecord
		if err != nil || json.Unmarshal(raw, &rec) != nil || rec.ID != e.Name() {
			damaged = append(damaged, filepath.Join(root, e.Name()))
			continue
		}
		rec.Kind = rec.kindOf()
		rec.bundle = filepath.Join(root, e.Name())
		out = append(out, rec)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].CreatedAt > out[j].CreatedAt })
	return out, damaged, nil
}

// at returns the item for a path, or nil.
func (rec *BackupRecord) at(path string) *BackedUpItem {
	for i := range rec.Items {
		if rec.Items[i].OriginalPath == path {
			return &rec.Items[i]
		}
	}
	return nil
}

func (rec *BackupRecord) item(kind string) *BackedUpItem {
	for i := range rec.Items {
		if rec.Items[i].Kind == kind {
			return &rec.Items[i]
		}
	}
	return nil
}

func readReceipt(stateDir, backupID string) (*BackupRecord, error) {
	if strings.Contains(backupID, "/") || strings.Contains(backupID, "..") || strings.TrimSpace(backupID) == "" {
		return nil, fmt.Errorf("invalid backup id %q", backupID)
	}
	bundleDir := filepath.Join(backupsRoot(stateDir), backupID)
	receiptPath := filepath.Join(bundleDir, "receipt.json")
	raw, err := os.ReadFile(receiptPath)
	if err != nil {
		return nil, fmt.Errorf("read backup receipt %s: %w", backupID, err)
	}
	var rec BackupRecord
	if err := json.Unmarshal(raw, &rec); err != nil {
		return nil, fmt.Errorf("parse backup receipt: %w", err)
	}
	rec.Kind = rec.kindOf()
	rec.bundle = bundleDir
	if rec.CompletedAt == "" {
		if err := rec.catchUp(bundleDir); err != nil {
			return nil, fmt.Errorf("read backup receipt %s: %w", backupID, err)
		}
	}
	return &rec, nil
}

// readFile returns the text of a file, or nil when there is none.
func readFile(path string) ([]byte, error) {
	raw, err := os.ReadFile(path)
	if noFile(err) {
		return nil, nil
	}
	return raw, err
}

// noFile reports whether an error says that nothing is at a path. A file can also be in the place of a
// folder above it.
func noFile(err error) bool {
	return errors.Is(err, os.ErrNotExist) || errors.Is(err, syscall.ENOTDIR)
}

func writePrivateFile(path string, data []byte, mode os.FileMode) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), ".mcpscope-bk-*.tmp")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	defer func() {
		if tmpName != "" {
			_ = os.Remove(tmpName)
		}
	}()
	if err := tmp.Chmod(mode); err != nil {
		_ = tmp.Close()
		return err
	}
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmpName, path); err != nil {
		return err
	}
	tmpName = ""
	return nil
}

// copyDir puts a copy of a folder where nothing is. The copy is complete before it gets that name, so
// a stop in the middle never leaves a part of it there.
func copyDir(src, dst string) error {
	if err := os.MkdirAll(filepath.Dir(dst), 0o700); err != nil {
		return err
	}
	tmp, err := os.MkdirTemp(filepath.Dir(dst), ".mcpscope-bk-*.tmp")
	if err != nil {
		return err
	}
	defer os.RemoveAll(tmp)
	made := filepath.Join(tmp, filepath.Base(dst))
	if err := copyDirPrivate(src, made); err != nil {
		return err
	}
	return os.Rename(made, dst)
}

func copyDirPrivate(src, dst string) error {
	return filepath.Walk(src, func(path string, info os.FileInfo, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(src, path)
		if err != nil {
			return err
		}
		target := filepath.Join(dst, rel)
		if info.Mode()&os.ModeSymlink != 0 {
			link, err := os.Readlink(path)
			if err != nil {
				return err
			}
			if err := os.Remove(target); err != nil && !os.IsNotExist(err) {
				return err
			}
			return os.Symlink(link, target)
		}
		if info.IsDir() {
			return os.MkdirAll(target, info.Mode().Perm()|0o700)
		}
		if !info.Mode().IsRegular() {
			return fmt.Errorf("unsupported snapshot file %s", path)
		}
		in, err := os.Open(path)
		if err != nil {
			return err
		}
		defer in.Close()
		data, err := io.ReadAll(in)
		if err != nil {
			return err
		}
		return writePrivateFile(target, data, info.Mode().Perm())
	})
}

func (rec *BackupRecord) restoreItems(includeSources bool) []BackedUpItem {
	items := []BackedUpItem{}
	for _, it := range rec.Items {
		if it.Kind == "source" && !includeSources {
			continue
		}
		items = append(items, it)
		if it.Referent != nil {
			items = append(items, *it.Referent)
		}
	}
	return items
}

func verifySnapshots(bundleDir string, items []BackedUpItem) error {
	for _, item := range items {
		if item.EntryType == "dir" && item.SHA256 != "" {
			sum, err := renderer.TreeDigest(filepath.Join(bundleDir, item.SnapshotRel))
			if err != nil || sum != item.SHA256 {
				return fmt.Errorf("directory snapshot checksum mismatch for %s", item.OriginalPath)
			}
		}
		if item.EntryType == "file" {
			data, err := os.ReadFile(filepath.Join(bundleDir, item.SnapshotRel))
			if err != nil {
				return fmt.Errorf("missing snapshot for %s: %w", item.OriginalPath, err)
			}
			if digest(data) != item.SHA256 {
				return fmt.Errorf("snapshot checksum mismatch for %s", item.OriginalPath)
			}
		}
	}
	return nil
}
