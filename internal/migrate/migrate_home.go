package migrate

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/brandonwie/mcpscope/internal/manifest"
	"github.com/brandonwie/mcpscope/internal/renderer"
)

type HomeReport struct {
	DryRun             bool     `json:"dry_run"`
	HomeDir            string   `json:"home_dir"`
	BackupID           string   `json:"backup_id"`
	MigratedFiles      []string `json:"migrated_files"`
	CleanedLegacyStubs []string `json:"cleaned_legacy_stubs"`
	Skipped            []string `json:"skipped"`
	AlreadyMigrated    bool     `json:"already_migrated"`
}

func HasLegacyHome(path string, m *manifest.Manifest) bool {
	if manifest.LegacyHomePending(path) {
		return true
	}
	for _, repo := range m.Repos {
		if len(repo.Vendors) == 0 {
			continue
		}
		root, err := manifest.ExpandHome(repo.Path)
		if err != nil {
			continue
		}
		real, err := filepath.EvalSymlinks(root)
		if err != nil {
			continue
		}
		files, err := renderer.LegacyFiles(real)
		if err != nil || len(files) == 0 {
			continue
		}
		enabled := map[string]bool{}
		for _, v := range repo.Vendors {
			enabled[v] = true
		}
		base := filepath.Join(real, ".local", "mcpscope")
		for p := range files {
			rel, _ := filepath.Rel(base, p)
			v := "claude"
			if strings.HasPrefix(rel, "codex/") {
				v = "codex"
			} else if strings.HasPrefix(rel, "agy/") {
				v = "agy"
			}
			if enabled[v] {
				return true
			}
		}
	}
	return false
}

func LoadForStatus(path string) (*manifest.Manifest, error) {
	m, err := manifest.Load(path)
	if !errors.Is(err, os.ErrNotExist) || !manifest.LegacyHomePending(path) {
		return m, err
	}
	m, err = manifest.Load(manifest.LegacyManifestPath())
	if errors.Is(err, os.ErrNotExist) {
		return &manifest.Manifest{SchemaVersion: manifest.SchemaVersion, Broker: manifest.DefaultBroker(), Servers: map[string]manifest.ServerConfig{}, Repos: map[string]manifest.RepoConfig{}}, nil
	}
	return m, err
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

// Snapshot individual files, never a whole physical .codex directory.
func snapshotRepo(bundle string, rec *BackupRecord, state, slug, root string, vendors []string, fallback bool, claudeDir string) error {
	if err := rec.capture(bundle, "receipt", "", filepath.Join(manifest.ReceiptsDir(state), slug+".json")); err != nil {
		return err
	}
	out, err := exec.Command("git", "-C", root, "rev-parse", "--path-format=absolute", "--git-common-dir").Output()
	if err != nil {
		return err
	}
	if err := rec.capture(bundle, "exclude", "", filepath.Join(strings.TrimSpace(string(out)), "info", "exclude")); err != nil {
		return err
	}
	for _, wt := range append([]string{root}, renderer.LinkedWorktrees(root)...) {
		for _, vendor := range vendors {
			rel := stubRelForVendor(vendor)
			if rel == "" {
				return fmt.Errorf("unsupported vendor %q", vendor)
			}
			path := filepath.Join(wt, rel)
			if vendor == "claude" && fallback && renderer.IsGitTracked(wt, rel) {
				if err := rec.capture(bundle, "global_config", vendor, renderer.ClaudeConfigPath(claudeDir)); err != nil {
					return err
				}
				continue
			}
			if vendor == "agy" {
				b3Plugin := filepath.Join(wt, ".agents", "plugins", "b3-repo-mcp")
				if _, e := os.Lstat(b3Plugin); e == nil {
					if err := rec.capture(bundle, "repo_stub", vendor, b3Plugin); err != nil {
						return err
					}
				}
			}
			if vendor != "claude" {
				dir := path
				if vendor == "codex" {
					dir = filepath.Dir(path)
				}
				if fi, e := os.Lstat(dir); e == nil && fi.Mode()&os.ModeSymlink != 0 {
					if err := rec.capture(bundle, "repo_stub", vendor, dir); err != nil {
						return err
					}
					continue
				}
			}
			paths := []string{path}
			if vendor == "agy" {
				paths = []string{filepath.Join(path, "plugin.json"), filepath.Join(path, "mcp_config.json")}
			}
			for _, p := range paths {
				if err := rec.capture(bundle, "repo_stub", vendor, p); err != nil {
					return err
				}
			}
		}
	}
	return nil
}

func MigrateHome(path string, dry bool) (*HomeReport, error) {
	if dry { // taking the lock would create the new home
		return migrateHome(path, true)
	}
	var rep *HomeReport
	err := manifest.WithLock(path, func() (err error) {
		rep, err = migrateHome(path, false)
		return err
	})
	return rep, err
}

func migrateHome(path string, dry bool) (*HomeReport, error) {
	state := manifest.DefaultStateDir()
	old := manifest.LegacyStateDir()
	r := &HomeReport{DryRun: dry, HomeDir: manifest.DefaultHomeDir(), MigratedFiles: []string{}, CleanedLegacyStubs: []string{}, Skipped: []string{}}
	m, err := LoadForStatus(path)
	if errors.Is(err, os.ErrNotExist) {
		// A legacy installation may have only backups or an unused key.
		_, keyErr := os.Stat(filepath.Join(old, "vault.key"))
		_, backupErr := os.Stat(filepath.Join(old, "backups"))
		if os.IsNotExist(keyErr) && os.IsNotExist(backupErr) {
			r.AlreadyMigrated = true
			return r, nil
		}
		m = &manifest.Manifest{SchemaVersion: manifest.SchemaVersion, Broker: manifest.DefaultBroker(), Servers: map[string]manifest.ServerConfig{}, Repos: map[string]manifest.RepoConfig{}}
		err = nil
	}
	if err != nil {
		return nil, err
	}
	_, statErr := os.Stat(path)
	first := os.IsNotExist(statErr)
	if statErr != nil && !first {
		return nil, statErr
	}
	if first || m.Broker.SocketPath == "$HOME/.local/state/mcpscope/mcpscope.sock" {
		m.Broker.SocketPath = manifest.DefaultBroker().SocketPath
		r.MigratedFiles = append(r.MigratedFiles, path)
	}
	copies := map[string]string{}
	for _, name := range []string{"vault.key", "tokens.enc"} {
		src, dst := filepath.Join(old, name), filepath.Join(manifest.VaultDir(state), name)
		if _, e := os.Stat(src); os.IsNotExist(e) {
			continue
		} else if e != nil {
			return nil, e
		}
		if _, e := os.Stat(dst); e == nil {
			r.Skipped = append(r.Skipped, dst)
			continue
		} else if !os.IsNotExist(e) {
			return nil, e
		}
		copies[dst] = src
	}
	// Never pair a legacy ciphertext with a different destination key.
	if _, ok := copies[filepath.Join(manifest.VaultDir(state), "tokens.enc")]; ok {
		srcKey, e := os.ReadFile(filepath.Join(old, "vault.key"))
		if e != nil {
			return nil, fmt.Errorf("legacy tokens require vault.key: %w", e)
		}
		if dstKey, e := os.ReadFile(filepath.Join(manifest.VaultDir(state), "vault.key")); e == nil && sha256.Sum256(dstKey) != sha256.Sum256(srcKey) {
			return nil, errors.New("destination vault key differs from legacy vault key")
		}
	}
	if entries, e := os.ReadDir(filepath.Join(old, "backups")); e == nil {
		for _, entry := range entries {
			dst := filepath.Join(manifest.BackupsDir(state), entry.Name())
			if _, e := os.Lstat(dst); os.IsNotExist(e) {
				copies[dst] = filepath.Join(old, "backups", entry.Name())
			} else if e != nil {
				return nil, e
			}
		}
	} else if !os.IsNotExist(e) {
		return nil, e
	}
	for dst := range copies {
		r.MigratedFiles = append(r.MigratedFiles, dst)
	}
	roots := map[string]string{}
	legacy := map[string]map[string]string{}
	for slug, repo := range m.Repos {
		if len(repo.Vendors) == 0 {
			continue
		}
		root, e := manifest.ExpandHome(repo.Path)
		if e != nil {
			return nil, e
		}
		real, e := filepath.EvalSymlinks(root)
		if os.IsNotExist(e) {
			r.Skipped = append(r.Skipped, root)
			continue
		}
		if e != nil {
			return nil, e
		}
		roots[slug] = real
		files, e := renderer.LegacyFiles(real)
		if e != nil {
			return nil, e
		}
		// Leave files from disabled vendors and unknown contents untouched.
		base := filepath.Join(real, ".local", "mcpscope")
		for p := range files {
			rel, _ := filepath.Rel(base, p)
			v, _, _ := strings.Cut(rel, "/")
			if strings.HasPrefix(v, "claude.") {
				v = "claude"
			}
			if !containsStr(repo.Vendors, v) {
				delete(files, p)
			}
		}
		if err := filepath.WalkDir(base, func(p string, d os.DirEntry, e error) error {
			if os.IsNotExist(e) && p == base {
				return nil
			}
			if e != nil {
				return e
			}
			if !d.IsDir() && files[p] == "" {
				r.Skipped = append(r.Skipped, p)
			}
			return nil
		}); err != nil {
			return nil, err
		}
		legacy[real] = files
		for p := range files {
			r.CleanedLegacyStubs = append(r.CleanedLegacyStubs, p)
		}
	}
	pre, err := renderer.Render(m, renderer.Options{DryRun: true})
	if err != nil {
		return nil, err
	}
	for _, a := range pre.Actions {
		if strings.HasPrefix(a.Status, "refused") {
			return nil, fmt.Errorf("migration %s: %s (%s)", a.Status, a.Path, a.Detail)
		}
		if a.Status == "would_update" {
			r.MigratedFiles = append(r.MigratedFiles, a.Path)
		}
	}
	sort.Strings(r.MigratedFiles)
	sort.Strings(r.CleanedLegacyStubs)
	sort.Strings(r.Skipped)
	r.AlreadyMigrated = len(r.MigratedFiles) == 0 && len(r.CleanedLegacyStubs) == 0
	if dry || r.AlreadyMigrated {
		return r, nil
	}

	r.BackupID = newBackupID("home")
	bundle := filepath.Join(manifest.BackupsDir(state), r.BackupID)
	if err := os.MkdirAll(bundle, 0700); err != nil {
		return nil, err
	}
	rec := &BackupRecord{SchemaVersion: 1, ID: r.BackupID, CreatedAt: time.Now().UTC().Format(time.RFC3339), ManifestPath: path, RepoSlug: "home"}
	if err := rec.capture(bundle, "manifest", "", path); err != nil {
		return nil, err
	}
	if first {
		if err := rec.capture(bundle, "source", "", manifest.LegacyManifestPath()); err != nil {
			return nil, err
		}
	}
	for dst, src := range copies {
		if err := rec.capture(bundle, "source", "", src); err != nil {
			return nil, err
		}
		if err := rec.capture(bundle, "destination", "", dst); err != nil {
			return nil, err
		}
	}
	for slug, root := range roots {
		repo := m.Repos[slug]
		if err := snapshotRepo(bundle, rec, state, slug, root, repo.Vendors, repo.ClaudeLocalFallback, ""); err != nil {
			return nil, err
		}
		for p := range legacy[root] {
			if err := rec.capture(bundle, "legacy", "", p); err != nil {
				return nil, err
			}
		}
	}
	if err := rec.prepare(bundle); err != nil {
		return nil, err
	}
	rollback := func(e error) (*HomeReport, error) { return r, rollbackError(state, r.BackupID, e) }
	for _, item := range rec.Items {
		if item.Kind != "destination" {
			continue
		}
		dst := item.OriginalPath
		for _, src := range rec.Items {
			if src.OriginalPath != copies[dst] {
				continue
			}
			source := filepath.Join(bundle, src.SnapshotRel)
			switch src.EntryType {
			case "file":
				data, e := os.ReadFile(source)
				if e != nil {
					return rollback(e)
				}
				if fmt.Sprintf("%x", sha256.Sum256(data)) != src.SHA256 {
					return rollback(fmt.Errorf("invalid backup %s", source))
				}
				if e := writePrivateFile(dst, data, 0600); e != nil {
					return rollback(e)
				}
			case "dir":
				if e := copyDirPrivate(source, dst); e != nil {
					return rollback(e)
				}
				if sum, e := treeDigest(dst); e != nil || sum != src.SHA256 {
					return rollback(fmt.Errorf("invalid backup copy %s", dst))
				}
			default:
				return rollback(fmt.Errorf("unsupported legacy source %s", src.OriginalPath))
			}
		}
	}
	if err := manifest.Save(path, m); err != nil {
		return rollback(err)
	}
	rendered, err := renderer.Render(m, renderer.Options{EnsureExclude: true})
	if err != nil {
		return rollback(err)
	}
	if rendered.Refused {
		return rollback(errors.New("attachment refused during migration"))
	}
	for root, files := range legacy {
		if _, err := renderer.RemoveLegacy(root, files); err != nil {
			return rollback(err)
		}
	}
	if err := rec.complete(bundle); err != nil {
		return rollback(err)
	}
	return r, nil
}
