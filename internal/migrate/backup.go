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
)

// BackedUpItem records the exact pre-adoption filesystem state of one target.
type BackedUpItem struct {
	Kind          string   `json:"kind"` // "repo_stub" | "foreign_plugin" | "global_config" | "manifest"
	Vendor        string   `json:"vendor,omitempty"`
	OriginalPath  string   `json:"original_path"`
	EntryType     string   `json:"entry_type"` // "absent" | "file" | "symlink" | "dir"
	Mode          uint32   `json:"mode,omitempty"`
	SymlinkTarget string   `json:"symlink_target,omitempty"`
	SnapshotRel   string   `json:"snapshot_rel,omitempty"`
	SHA256        string   `json:"sha256,omitempty"`
	PrunedServers []string `json:"pruned_servers,omitempty"`
}

// BackupRecord is the durable receipt saved at ~/.local/state/mcpscope/backups/<id>/receipt.json.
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
	return filepath.Join(stateDir, "backups")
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
		return item, nil
	}
	if fi.IsDir() {
		item.EntryType = "dir"
		subRel := filepath.Join("dirs", fmt.Sprintf("%d-%s", time.Now().UnixNano(), filepath.Base(origPath)))
		dst := filepath.Join(bundleDir, subRel)
		if err := copyDirPrivate(origPath, dst); err != nil {
			return item, err
		}
		item.SnapshotRel = subRel
		return item, nil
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

	// Preflight: verify every snapshot object SHA-256 before touching disk.
	for _, item := range rec.Items {
		if item.EntryType == "file" {
			data, err := os.ReadFile(filepath.Join(bundleDir, item.SnapshotRel))
			if err != nil {
				return nil, fmt.Errorf("missing snapshot for %s: %w", item.OriginalPath, err)
			}
			sum := sha256.Sum256(data)
			if hex.EncodeToString(sum[:]) != item.SHA256 {
				return nil, fmt.Errorf("snapshot checksum mismatch for %s", item.OriginalPath)
			}
		}
	}

	rep := &RestoreReport{
		BackupID:      backupID,
		RestoredItems: []string{},
		RemovedPaths:  []string{},
	}

	// 1. Remove paths created purely during adopt.
	for _, cp := range rec.CreatedPaths {
		if _, err := os.Lstat(cp); err == nil {
			if err := os.RemoveAll(cp); err == nil {
				rep.RemovedPaths = append(rep.RemovedPaths, cp)
			}
		}
	}

	// 2. Restore backed-up items in reverse order.
	for i := len(rec.Items) - 1; i >= 0; i-- {
		item := rec.Items[i]
		switch item.EntryType {
		case "absent":
			if fi, err := os.Lstat(item.OriginalPath); err == nil {
				if fi.Mode()&os.ModeSymlink != 0 || !fi.IsDir() {
					_ = os.Remove(item.OriginalPath)
					rep.RemovedPaths = append(rep.RemovedPaths, item.OriginalPath)
				}
			}
		case "symlink":
			_ = os.MkdirAll(filepath.Dir(item.OriginalPath), 0o755)
			_ = os.RemoveAll(item.OriginalPath)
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
			_ = os.Remove(item.OriginalPath)
			if err := writePrivateFile(item.OriginalPath, data, mode); err != nil {
				return rep, fmt.Errorf("restore file %s: %w", item.OriginalPath, err)
			}
			rep.RestoredItems = append(rep.RestoredItems, item.OriginalPath)
		case "dir":
			_ = os.RemoveAll(item.OriginalPath)
			if err := copyDirPrivate(filepath.Join(bundleDir, item.SnapshotRel), item.OriginalPath); err != nil {
				return rep, fmt.Errorf("restore dir %s: %w", item.OriginalPath, err)
			}
			rep.RestoredItems = append(rep.RestoredItems, item.OriginalPath)
		}
	}

	rec.RestoredAt = time.Now().UTC().Format(time.RFC3339)
	_ = saveReceipt(bundleDir, &rec)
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
			return os.Symlink(link, target)
		}
		if info.IsDir() {
			return os.MkdirAll(target, 0o700)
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
