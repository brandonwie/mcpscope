package migrate

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/brandonwie/mcpscope/internal/manifest"
	"github.com/brandonwie/mcpscope/internal/oauth"
	"github.com/brandonwie/mcpscope/internal/renderer"
	"github.com/brandonwie/mcpscope/internal/words"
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
		return emptyManifest(manifest.DefaultBroker()), nil
	}
	return m, err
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
		m, err = emptyManifest(manifest.DefaultBroker()), nil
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
		if err := checkMoveSource(src); err != nil {
			return nil, err
		}
		if raw, e := os.ReadFile(src); e == nil && name == "vault.key" && oauth.ParseKey(raw) == nil { // it would stop the next sign-in
			r.Skipped = append(r.Skipped, src)
			continue
		}
		copies[dst] = src
	}
	// Never pair a legacy ciphertext with a different destination key.
	if _, ok := copies[filepath.Join(manifest.VaultDir(state), "tokens.enc")]; ok {
		if keys := oauth.FindDamage(old); keys.Err != nil {
			keys.Way = strings.Replace(keys.Way, "restart the service", "run `mcpscope migrate-home` again", 1) // that comes first
			return nil, fmt.Errorf("nothing was moved: %w", keys)
		}
		srcKey, e := os.ReadFile(filepath.Join(old, "vault.key"))
		if e != nil {
			return nil, fmt.Errorf("legacy tokens require vault.key: %w", e)
		}
		if dstKey, e := os.ReadFile(filepath.Join(manifest.VaultDir(state), "vault.key")); e == nil && sha256.Sum256(dstKey) != sha256.Sum256(srcKey) {
			vault := words.ShellPath(manifest.VaultDir(state))
			return nil, fmt.Errorf("nothing was moved, because %s has the key of another key store. Move it away first: mv %s %s-before", words.Path(manifest.VaultDir(state)), vault, vault)
		}
	}
	if entries, e := os.ReadDir(filepath.Join(old, "backups")); e == nil {
		for _, entry := range entries {
			dst := filepath.Join(manifest.BackupsDir(state), entry.Name())
			if _, e := os.Lstat(dst); os.IsNotExist(e) {
				src := filepath.Join(old, "backups", entry.Name())
				if err := checkMoveSource(src); err != nil {
					return nil, err
				}
				copies[dst] = src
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
	// Adopt itself needs the new settings. Point to a way to clear the
	// obstacle that works before the move, without taking over an owner's file.
	for i, a := range pre.Actions {
		if strings.HasPrefix(a.Repair, "mcpscope adopt ") {
			if a.Status == "refused_tracked" && a.Vendor == "claude" {
				settings := path
				if first {
					settings = manifest.LegacyManifestPath()
				}
				pre.Actions[i].Effect = fmt.Sprintf("Leave the shared file in place. In %s, set \"claude_local_fallback\": true in the entry for %s under \"repos\" so Claude Code uses its own settings.", words.Path(settings), a.Repo)
			} else {
				pre.Actions[i].Effect = "Move this file or link to a private folder outside the repository. After migrating, merge your settings back."
			}
			pre.Actions[i].Repair = "mcpscope migrate-home"
		}
	}
	if err := pre.RefusedError(); err != nil {
		return nil, fmt.Errorf("nothing was moved, because %w", err)
	}
	for _, a := range pre.Actions {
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

	r.BackupID, err = withBackup(state, BackupRecord{Kind: "move", RepoSlug: "home", ManifestPath: path}, func(c *change) error {
		if err := c.save("manifest", "", path); err != nil {
			return err
		}
		if err := c.plan(m); err != nil {
			return err
		}
		if first {
			if err := c.save("source", "", manifest.LegacyManifestPath()); err != nil {
				return err
			}
		}
		for _, dst := range sortedKeys(copies) {
			if err := c.save("source", "", copies[dst]); err != nil {
				return err
			}
			if err := c.save("destination", "", dst); err != nil {
				return err
			}
		}
		for _, slug := range sortedKeys(roots) {
			if err := c.savePlaces(m, slug, m.Repos[slug].Vendors, renderer.Options{StateDir: state}); err != nil {
				return err
			}
		}
		return nil
	}, func(c *change) error {
		for _, dst := range sortedKeys(copies) {
			if err := c.copyTo(dst, copies[dst]); err != nil {
				return err
			}
		}
		if err := manifest.Save(path, m); err != nil {
			return err
		}
		opts := c.options()
		opts.EnsureExclude = true
		rendered, err := renderer.Render(m, opts)
		if err != nil {
			return err
		}
		if err := rendered.RefusedError(); err != nil {
			return err
		}
		for root, files := range legacy {
			if err := c.options().RemoveLegacy(root, files); err != nil {
				return err
			}
		}
		return nil
	})
	return r, err
}

// checkMoveSource rejects a link in the preview too. A snapshot of a link
// cannot be copied as though it contained the file or directory behind it.
func checkMoveSource(path string) error {
	fi, err := os.Lstat(path)
	if err == nil && fi.Mode()&os.ModeSymlink != 0 {
		return fmt.Errorf("nothing was moved, because %s is a link. Put a private copy of its target in its place and run mcpscope migrate-home again", words.Path(path))
	}
	return err
}

// copyTo writes the saved copy of one path to another path and checks the result.
func (c *change) copyTo(dst, src string) error {
	item := *c.at(src)
	saved := filepath.Join(c.bundle, item.SnapshotRel)
	return c.put(c.at(dst).place(), &item, nil, func() error {
		switch item.EntryType {
		case "file":
			raw, err := os.ReadFile(saved)
			if err != nil {
				return err
			}
			if digest(raw) != item.SHA256 {
				return fmt.Errorf("invalid backup %s", saved)
			}
			return writePrivateFile(dst, raw, 0o600)
		case "dir":
			if err := copyDirPrivate(saved, dst); err != nil {
				return err
			}
			if sum, err := renderer.TreeDigest(dst); err != nil || sum != item.SHA256 {
				return fmt.Errorf("invalid backup copy %s", dst)
			}
			return nil
		}
		return fmt.Errorf("unsupported legacy source %s", src)
	})
}
