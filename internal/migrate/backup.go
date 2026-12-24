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
	"sort"
	"strings"
	"time"

	"github.com/brandonwie/mcpscope/internal/manifest"
	"github.com/brandonwie/mcpscope/internal/oauth"
)

// BackedUpItem records the exact pre-adoption filesystem state of one target.
type BackedUpItem struct {
	Kind          string        `json:"kind"` // "repo_stub" | "foreign_plugin" | "global_config" | "manifest"
	Vendor        string        `json:"vendor,omitempty"`
	OriginalPath  string        `json:"original_path"`
	EntryType     string        `json:"entry_type"` // "absent" | "file" | "symlink" | "dir"
	Mode          uint32        `json:"mode,omitempty"`
	Referent      *BackedUpItem `json:"referent,omitempty"`
	SymlinkTarget string        `json:"symlink_target,omitempty"`
	SnapshotRel   string        `json:"snapshot_rel,omitempty"`
	SHA256        string        `json:"sha256,omitempty"`
	PrunedServers []string      `json:"pruned_servers,omitempty"`
}

// BackupRecord is the durable receipt saved at ~/.mcpscope/backups/<id>/receipt.json.
type BackupRecord struct {
	SchemaVersion int            `json:"schema_version"`
	ID            string         `json:"id"`
	CreatedAt     string         `json:"created_at"`
	RepoSlug      string         `json:"repo_slug"`
	RepoPath      string         `json:"repo_path"`
	ManifestPath  string         `json:"manifest_path"`
	PlanSHA256    string         `json:"plan_sha256,omitempty"`
	Items         []BackedUpItem `json:"items"`
	CreatedPaths  []string       `json:"created_paths,omitempty"`
	CompletedAt   string         `json:"completed_at,omitempty"`
	RestoredAt    string         `json:"restored_at,omitempty"`
}

// RestoreReport summarizes a `mcpscope restore <id>` invocation.
type RestoreReport struct {
	BackupID      string   `json:"backup_id"`
	RestoredItems []string `json:"restored_items"`
	RemovedPaths  []string `json:"removed_paths"`
	Skipped       []string `json:"skipped,omitempty"`
}

func backupsRoot(stateDir string) string {
	if stateDir == "" {
		stateDir = manifest.DefaultStateDir()
	}
	return manifest.BackupsDir(stateDir)
}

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
	return fmt.Sprintf("%s-%s-%s", time.Now().UTC().Format("20060102-150405"), safeSlug, hex.EncodeToString(b[:]))
}

// snapshotPath captures the exact pre-change state of origPath into bundleDir/objects/.
func snapshotPath(bundleDir, kind, vendor, origPath string) (BackedUpItem, error) {
	item := BackedUpItem{
		Kind:         kind,
		Vendor:       vendor,
		OriginalPath: origPath,
	}
	fi, err := os.Lstat(origPath)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			item.EntryType = "absent"
			return item, nil
		}
		return item, err
	}
	item.Mode = uint32(fi.Mode().Perm())
	if fi.Mode()&os.ModeSymlink != 0 {
		item.EntryType = "symlink"
		target, err := os.Readlink(origPath)
		if err != nil {
			return item, err
		}
		item.SymlinkTarget = target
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
		return item, nil
	}
	if fi.IsDir() {
		item.EntryType = "dir"
		subRel := filepath.Join("dirs", fmt.Sprintf("%d-%s", time.Now().UnixNano(), filepath.Base(origPath)))
		dst := filepath.Join(bundleDir, subRel)
		if rel, e := filepath.Rel(origPath, dst); e == nil && filepath.IsLocal(rel) {
			return item, fmt.Errorf("backup would contain itself: %s", origPath)
		}
		if err := copyDirPrivate(origPath, dst); err != nil {
			return item, err
		}
		item.SnapshotRel = subRel
		item.SHA256, err = treeDigest(origPath)
		if err != nil {
			return item, err
		}
		return item, nil
	}

	if !fi.Mode().IsRegular() {
		return item, fmt.Errorf("not a regular file: %s", origPath)
	}
	item.EntryType = "file"
	raw, err := os.ReadFile(origPath)
	if err != nil {
		return item, err
	}
	sum := sha256.Sum256(raw)
	hash := hex.EncodeToString(sum[:])
	item.SHA256 = hash
	item.SnapshotRel = filepath.Join("objects", hash)
	objPath := filepath.Join(bundleDir, item.SnapshotRel)
	if err := writePrivateFile(objPath, raw, 0o600); err != nil {
		return item, err
	}
	return item, nil
}

func saveReceipt(bundleDir string, rec *BackupRecord) error {
	raw, err := json.MarshalIndent(rec, "", "  ")
	if err != nil {
		return err
	}
	raw = append(raw, '\n')
	return writePrivateFile(filepath.Join(bundleDir, "receipt.json"), raw, 0o600)
}

// ListBackups returns all saved backup receipts sorted newest-first.
func ListBackups(stateDir string) ([]BackupRecord, error) {
	root := backupsRoot(stateDir)
	entries, err := os.ReadDir(root)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return []BackupRecord{}, nil
		}
		return nil, err
	}
	out := make([]BackupRecord, 0, len(entries))
	for _, e := range entries {
		if !e.IsDir() {
			continue
		}
		raw, err := os.ReadFile(filepath.Join(root, e.Name(), "receipt.json"))
		if err != nil {
			continue
		}
		var rec BackupRecord
		if json.Unmarshal(raw, &rec) == nil && rec.ID != "" {
			out = append(out, rec)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].CreatedAt > out[j].CreatedAt })
	return out, nil
}

// Restore reverses a backed-up adopt transaction: verifies snapshot SHA-256 hashes first,
// removes newly created mcpscope-owned paths, and restores original files/symlinks/dirs atomically.
func Restore(stateDir, backupID string) (*RestoreReport, error) {
	rec, err := readReceipt(stateDir, backupID)
	if err != nil {
		return nil, err
	}
	var rep *RestoreReport
	restore := func() (err error) {
		rep, err = restoreLocked(stateDir, backupID, rec)
		return err
	}
	// The manifest lock comes first, as in onboarding, so that the two cannot wait for each other.
	if vault := rec.item("vault"); vault != nil {
		inner := restore
		restore = func() error { return oauth.WithVaultLock(filepath.Dir(vault.OriginalPath), inner) }
	}
	if m := rec.item("manifest"); m != nil {
		inner := restore
		restore = func() error { return manifest.WithLock(m.OriginalPath, inner) }
	}
	err = restore()
	return rep, err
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

	return &rec, nil
}

func restoreLocked(stateDir, backupID string, rec *BackupRecord) (*RestoreReport, error) {
	bundleDir := filepath.Join(backupsRoot(stateDir), backupID)
	items := rec.restoreItems(false)
	if err := verifySnapshots(bundleDir, items); err != nil {
		return nil, err
	}
	rep := &RestoreReport{
		BackupID:      backupID,
		RestoredItems: []string{},
		RemovedPaths:  []string{},
	}

	// 1. Remove paths created purely during adopt.
	for _, cp := range rec.CreatedPaths {
		if err := os.RemoveAll(cp); err != nil {
			return rep, err
		}
		rep.RemovedPaths = append(rep.RemovedPaths, cp)
	}

	// 2. Restore backed-up items in reverse order.
	for i := len(items) - 1; i >= 0; i-- {
		item := items[i]
		switch item.EntryType {
		case "absent":
			if item.Kind == "destination" {
				if err := os.RemoveAll(item.OriginalPath); err != nil {
					return rep, err
				}
				continue
			}
			if err := os.Remove(item.OriginalPath); err == nil {
				rep.RemovedPaths = append(rep.RemovedPaths, item.OriginalPath)
			} else if !os.IsNotExist(err) {
				return rep, err
			}
		case "symlink":
			if fi, e := os.Lstat(item.OriginalPath); e == nil && fi.IsDir() && item.Kind == "repo_stub" {
				for _, name := range map[string][]string{"codex": {"config.toml"}, "agy": {"plugin.json", "mcp_config.json"}}[item.Vendor] {
					if err := os.Remove(filepath.Join(item.OriginalPath, name)); err != nil && !os.IsNotExist(err) {
						return rep, err
					}
				}
			}
			if err := os.MkdirAll(filepath.Dir(item.OriginalPath), 0700); err != nil {
				return rep, err
			}
			if err := os.Remove(item.OriginalPath); err != nil && !os.IsNotExist(err) {
				return rep, err
			}
			if err := os.Symlink(item.SymlinkTarget, item.OriginalPath); err != nil {
				return rep, fmt.Errorf("restore symlink %s: %w", item.OriginalPath, err)
			}
			rep.RestoredItems = append(rep.RestoredItems, item.OriginalPath)
		case "file":
			data, err := os.ReadFile(filepath.Join(bundleDir, item.SnapshotRel))
			if err != nil {
				return rep, err
			}
			mode := os.FileMode(item.Mode)
			if mode == 0 {
				mode = 0o600
			}
			if err := writePrivateFile(item.OriginalPath, data, mode); err != nil {
				return rep, fmt.Errorf("restore file %s: %w", item.OriginalPath, err)
			}
			rep.RestoredItems = append(rep.RestoredItems, item.OriginalPath)
		case "dir":
			if item.Kind == "referent" {
				if sum, e := treeDigest(item.OriginalPath); e == nil && sum == item.SHA256 {
					continue
				}
			}
			if err := os.RemoveAll(item.OriginalPath); err != nil {
				return rep, err
			}
			if err := copyDirPrivate(filepath.Join(bundleDir, item.SnapshotRel), item.OriginalPath); err != nil {
				return rep, fmt.Errorf("restore dir %s: %w", item.OriginalPath, err)
			}
			rep.RestoredItems = append(rep.RestoredItems, item.OriginalPath)
		}
	}

	rec.RestoredAt = time.Now().UTC().Format(time.RFC3339)
	if err := saveReceipt(bundleDir, rec); err != nil {
		return rep, err
	}
	return rep, nil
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
			return os.MkdirAll(target, 0o700)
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

func treeDigest(root string) (string, error) {
	h := sha256.New()
	err := filepath.Walk(root, func(p string, fi os.FileInfo, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(root, p)
		if err != nil {
			return err
		}
		var data []byte
		switch {
		case fi.Mode().IsRegular():
			data, err = os.ReadFile(p)
		case fi.Mode()&os.ModeSymlink != 0:
			var t string
			t, err = os.Readlink(p)
			data = []byte(t)
		case !fi.IsDir():
			return fmt.Errorf("unsupported file %s", p)
		}
		if err != nil {
			return err
		}
		fmt.Fprintf(h, "%q %d %x\n", rel, fi.Mode().Type(), sha256.Sum256(data))
		return nil
	})
	return hex.EncodeToString(h.Sum(nil)), err
}

func (rec *BackupRecord) restoreItems(includeSources bool) []BackedUpItem {
	// Preflight: verify every snapshot object SHA-256 before touching disk.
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
			sum, err := treeDigest(filepath.Join(bundleDir, item.SnapshotRel))
			if err != nil || sum != item.SHA256 {
				return fmt.Errorf("directory snapshot checksum mismatch for %s", item.OriginalPath)
			}
		}
		if item.EntryType == "file" {
			data, err := os.ReadFile(filepath.Join(bundleDir, item.SnapshotRel))
			if err != nil {
				return fmt.Errorf("missing snapshot for %s: %w", item.OriginalPath, err)
			}
			sum := sha256.Sum256(data)
			if hex.EncodeToString(sum[:]) != item.SHA256 {
				return fmt.Errorf("snapshot checksum mismatch for %s", item.OriginalPath)
			}
		}
	}

	return nil
}

func (rec *BackupRecord) prepare(bundle string) error {
	if err := verifySnapshots(bundle, rec.restoreItems(true)); err != nil {
		return err
	}
	return saveReceipt(bundle, rec)
}

func (rec *BackupRecord) complete(bundle string) error {
	rec.CompletedAt = time.Now().UTC().Format(time.RFC3339)
	return saveReceipt(bundle, rec)
}

// OnboardTransaction snapshots all destinations, including absent files, before
// the first write. The caller holds both manifest and vault locks.
func OnboardTransaction(stateDir, manifestPath, vaultPath, planSHA string, globals []string, check, write func() error) (string, error) {
	rec := BackupRecord{SchemaVersion: 1, ID: newBackupID("onboard"), CreatedAt: time.Now().UTC().Format(time.RFC3339), ManifestPath: manifestPath, PlanSHA256: planSHA}
	bundle := filepath.Join(backupsRoot(stateDir), rec.ID)
	if err := os.MkdirAll(bundle, 0700); err != nil {
		return "", err
	}
	for _, path := range append([]string{manifestPath, vaultPath}, globals...) {
		kind := "global_config"
		switch path {
		case manifestPath:
			kind = "manifest"
		case vaultPath:
			kind = "vault"
		}
		item, err := snapshotPath(bundle, kind, "", path)
		if err != nil {
			return "", err
		}
		rec.Items = append(rec.Items, item)
	}
	if err := rec.prepare(bundle); err != nil {
		return "", err
	}
	if err := check(); err != nil {
		return "", err
	}
	err := write()
	if err == nil {
		err = rec.complete(bundle)
	}
	if err != nil {
		_, rollback := restoreLocked(stateDir, rec.ID, &rec)
		return "", errors.Join(err, rollback)
	}
	return rec.ID, nil
}

// WriteGlobalConfig replaces the referent, preserving a user's symlink.
func WriteGlobalConfig(path string, raw []byte) error {
	target, err := filepath.EvalSymlinks(path)
	if err != nil {
		return err
	}
	mode := os.FileMode(0600)
	if fi, err := os.Stat(target); err == nil && fi.Mode().Perm() != 0 {
		mode = fi.Mode().Perm()
	}
	return writePrivateFile(target, raw, mode)
}

// WriteGlobalConfigVerified verifies the resolved symlink referent has not swapped since snapshotting
// and preserves the referent's original file mode.
func WriteGlobalConfigVerified(path, expectedTarget string, mode os.FileMode, raw []byte) error {
	target, err := filepath.EvalSymlinks(path)
	if err != nil {
		return err
	}
	if expectedTarget != "" && target != expectedTarget {
		return fmt.Errorf("global config target changed during apply (%s -> %s)", expectedTarget, target)
	}
	if mode == 0 {
		mode = 0600
	}
	return writePrivateFile(target, raw, mode)
}
