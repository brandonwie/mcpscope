package main

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"time"

	"github.com/brandonwie/mcpscope/internal/manifest"
	"github.com/brandonwie/mcpscope/internal/migrate"
)

// A restore of internal/migrate puts whole files back: the settings, the key store and the config
// files. So it also takes away what changed in them after the backup. This file finds that, and it
// makes the backup that can take the restore back. It is not needed any more as soon as the
// restore takes back only the change of its backup.

// losses lists the later work that a restore would take away.
func losses(state string, rec migrate.BackupRecord, all []migrate.BackupRecord) (lost []string, err error) {
	now, err := loadOrNew(rec.ManifestPath)
	if err != nil {
		return nil, err
	}
	// The change of an undo backup is the restore that followed it. That one left the settings as
	// they are in the backup that it restored.
	before, after := savedManifest(state, rec), nextManifest(state, rec, all)
	original := backupNote(state, rec.ID, "restore-of")
	if i := slices.IndexFunc(all, func(b migrate.BackupRecord) bool { return b.ID == original }); i >= 0 {
		before = savedManifest(state, all[i])
		after = before
	}
	if before == nil {
		return nil, fmt.Errorf("MCPScope cannot read the settings in the backup %s", rec.ID)
	}
	for _, slug := range slices.Sorted(maps.Keys(now.Repos)) {
		old, had := before.Repos[slug]
		switch {
		case slug == rec.RepoSlug: // this one goes back, and that is the purpose
		case !had:
			lost = append(lost, "the repository "+slug)
		case !sameJSON(old, now.Repos[slug]):
			lost = append(lost, "later changes of the repository "+slug)
		}
	}
	for _, slug := range slices.Sorted(maps.Keys(before.Repos)) {
		if _, there := now.Repos[slug]; !there && slug != rec.RepoSlug && !isReplaced(rec, now) {
			lost = append(lost, "that you disconnected the repository "+slug)
		}
	}
	for _, name := range slices.Sorted(maps.Keys(now.Servers)) {
		old, had := before.Servers[name]
		_, came := after.Servers[name]
		srv := now.Servers[name]
		old.Vendors, srv.Vendors = nil, nil // connecting a repository opens a server for its agents
		switch {
		case had && !sameJSON(old, srv):
			lost = append(lost, "later changes of the server "+name)
		case !had && !came:
			lost = append(lost, "the server "+name)
		}
	}
	return append(lost, changedFiles(state, rec)...), nil
}

// isReplaced reports whether the change of a backup was a new manifest over the old one, which
// dropped the repositories.
func isReplaced(rec migrate.BackupRecord, now *manifest.Manifest) bool {
	return rec.RepoSlug == "" && len(now.Repos) == 0
}

// A note is a small file in a backup that this command made. "repo" is the repository that the
// backup is about, and "restore-of" is the backup that was restored after it.
func backupNote(state, id, name string) string {
	raw, _ := os.ReadFile(filepath.Join(manifest.BackupsDir(state), id, name))
	return string(raw)
}

func writeNote(state, id, name, text string) error {
	return os.WriteFile(filepath.Join(manifest.BackupsDir(state), id, name), []byte(text), 0o600)
}

// aboutRepo returns the name of the repository that a backup is about, or "".
func aboutRepo(state string, rec migrate.BackupRecord) string {
	if rec.RepoSlug != "" {
		return rec.RepoSlug
	}
	return backupNote(state, rec.ID, "repo")
}

// savedManifest returns the settings from before the change of a backup, or nil when they cannot
// be read. A move of the old data folders has them under their old path.
func savedManifest(state string, rec migrate.BackupRecord) *manifest.Manifest {
	saved := newManifest()
	for _, item := range rec.Items {
		isManifest := item.Kind == "manifest" || item.Kind == "source" && item.OriginalPath == manifest.LegacyManifestPath()
		if !isManifest || item.SnapshotRel == "" {
			continue
		}
		m, err := manifest.Load(filepath.Join(manifest.BackupsDir(state), rec.ID, item.SnapshotRel))
		if err != nil {
			return nil
		}
		saved = m
	}
	return saved
}

// nextManifest returns the settings after the change of a backup: the next backup saved them. They
// are the ones of today when there is no later backup.
func nextManifest(state string, rec migrate.BackupRecord, all []migrate.BackupRecord) *manifest.Manifest {
	var next *manifest.Manifest
	for _, b := range all { // the newest is first
		if b.CreatedAt <= rec.CreatedAt {
			break
		}
		if m := savedManifest(state, b); m != nil && b.ManifestPath == rec.ManifestPath {
			next = m
		}
	}
	if next == nil {
		if next, _ = loadOrNew(rec.ManifestPath); next == nil {
			next = newManifest()
		}
	}
	return next
}

// changedFiles lists the files that somebody changed after MCPScope did.
func changedFiles(state string, rec migrate.BackupRecord) (changed []string) {
	done, err := time.Parse(time.RFC3339, rec.CompletedAt)
	if err != nil {
		return nil
	}
	wrote := writtenFiles(state, rec.RepoSlug)
	for _, item := range rec.Items {
		raw, err := os.ReadFile(item.OriginalPath)
		if err != nil {
			continue
		}
		fi, err := os.Stat(item.OriginalPath)
		later := err == nil && fi.ModTime().After(done.Add(2*time.Second)) // the time of the backup has no fractions
		sum := sha256.Sum256(raw)
		switch item.Kind {
		case "vault", "destination":
			if later {
				changed = append(changed, "the keys and sign-ins that are newer than the backup")
			}
		case "global_config":
			if later && hex.EncodeToString(sum[:]) != item.SHA256 {
				changed = append(changed, "later changes in "+tilde(item.OriginalPath))
			}
		case "repo_stub":
			if want := wrote[item.OriginalPath]; want != "" && want != hex.EncodeToString(sum[:]) {
				changed = append(changed, "your changes in "+tilde(item.OriginalPath))
			}
		}
	}
	return changed
}

// writtenFiles returns the checksums of the files as MCPScope wrote them.
func writtenFiles(state, slug string) map[string]string {
	raw, err := os.ReadFile(filepath.Join(manifest.ReceiptsDir(state), slug+".json"))
	if err != nil {
		return nil
	}
	var records map[string]struct {
		SHA string `json:"sha256"`
	}
	_ = json.Unmarshal(raw, &records)
	wrote := map[string]string{}
	for path, r := range records {
		wrote[path] = r.SHA
	}
	return wrote
}

// saveBeforeRestore makes a backup of everything that a restore is going to change.
func saveBeforeRestore(state string, rec migrate.BackupRecord) (id string, err error) {
	var files []string
	for _, item := range rec.Items {
		if item.Kind != "manifest" && item.Kind != "vault" && item.Kind != "source" && !slices.Contains(files, item.OriginalPath) {
			files = append(files, item.OriginalPath)
		}
	}
	err = manifest.WithLock(rec.ManifestPath, func() error {
		id, err = backUp(state, rec.ManifestPath, files, func() error { return nil })
		return err
	})
	if err != nil {
		return "", err
	}
	return id, errors.Join(writeNote(state, id, "restore-of", rec.ID), writeNote(state, id, "repo", rec.RepoSlug))
}

func sameJSON(a, b any) bool {
	one, errA := json.Marshal(a)
	other, errB := json.Marshal(b)
	return errA == nil && errB == nil && string(one) == string(other)
}
