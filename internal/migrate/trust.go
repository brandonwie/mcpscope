package migrate

import (
	"errors"
	"fmt"
	"os"

	"github.com/brandonwie/mcpscope/internal/audit"
	"github.com/brandonwie/mcpscope/internal/manifest"
	"github.com/brandonwie/mcpscope/internal/renderer"
)

// PlanTrust says whether Codex uses the settings in dir, in the words of audit.CodexTrust.In, and which
// folder its global settings have to name for that. The error says why MCPScope cannot change them. It
// changes nothing.
func PlanTrust(dir string) (state, folder string, err error) {
	path := audit.CodexSettings()
	raw, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return audit.Unknown, dir, nil
	}
	if err != nil {
		return "", "", fmt.Errorf("MCPScope may not read %s. Repair it with: %s", renderer.Tilde(path), renderer.OpenCommand(path))
	}
	trust, err := audit.ReadCodexTrust(string(raw))
	if err != nil {
		return "", "", fmt.Errorf("MCPScope cannot read %s: %w. Repair the file. Codex cannot use it either", renderer.Tilde(path), err)
	}
	if state, folder = trust.In(dir), trust.FolderOf(dir); state == audit.Trusted {
		return state, folder, nil
	}
	if fi, _ := os.Lstat(path); fi != nil && fi.Mode()&os.ModeSymlink != 0 {
		err = errors.New("it is a link to another file") // of a program that looks after it
	} else {
		_, err = renderer.SetCodexTrust(string(raw), folder, audit.Trusted)
	}
	if err != nil {
		err = fmt.Errorf("MCPScope does not change %s, because %w. Codex trusts the folder when this stands there:\n  [projects.%q]\n  trust_level = \"trusted\"", renderer.Tilde(path), err, folder)
	}
	return state, folder, err
}

// TrustCodex lets Codex use the settings in dir, a folder of a repository, after a backup of its global
// settings. The id is empty when Codex does that already. state and folder are the plan that the person agreed to:
// Codex can get another answer while the question is open or this waits for another change, and also one for the
// folder of a worktree.
func TrustCodex(stateDir, manifestPath, slug, dir, state, folder string) (backupID string, err error) {
	err = manifest.WithLock(manifestPath, func() error {
		now, at, err := PlanTrust(dir)
		if err != nil || now == audit.Trusted {
			return err
		}
		if now != state || at != folder {
			return errors.New("the settings of Codex changed while the question was open, so nothing changed here. Run the command again")
		}
		rec := BackupRecord{Kind: "trust", RepoSlug: slug, ManifestPath: manifestPath}
		backupID, err = editTrust(stateDir, rec, audit.CodexSettings(), folder, func(now string) (string, error) {
			return renderer.SetCodexTrust(now, folder, audit.Trusted)
		})
		return err
	})
	return backupID, err
}

// editTrust changes the level of one folder in the settings of Codex, which can write them at the same time.
func editTrust(stateDir string, rec BackupRecord, path, folder string, edit func(now string) (string, error)) (backupID string, err error) {
	write := func(now []byte) ([]byte, error) {
		next, err := edit(string(now))
		if err != nil {
			return nil, renderer.FileError(path, err)
		}
		return []byte(next), nil
	}
	return withBackup(stateDir, rec, func(c *change) error {
		if err := c.save("codex_trust", "codex", path); err != nil {
			return err
		}
		item := c.item("codex_trust")
		saved, err := item.content(c.bundle)
		if err != nil {
			return err
		}
		next, err := write(saved)
		item.TrustFolder, item.TrustLevel = folder, levelIn(string(next), folder)
		return err
	}, func(c *change) error {
		return inOrder(func() error { return c.editGlobal(path, write) })
	})
}

func levelIn(settings, folder string) string {
	trust, _ := audit.ReadCodexTrust(settings)
	return trust.Level(folder)
}

// trustBack returns the settings of Codex without the change of this backup. What Codex and its owner
// changed since then stays, also another level for the folder, and so does a level that the change never wrote.
func (item *BackedUpItem) trustBack(bundle, now string) (string, error) {
	saved, err := item.content(bundle)
	if err != nil || digest([]byte(now)) == item.AfterSHA256 {
		return string(saved), err // word for word
	}
	trust, err := audit.ReadCodexTrust(now)
	if err != nil || !item.touched() || trust.Level(item.TrustFolder) != item.TrustLevel {
		return now, err
	}
	return renderer.SetCodexTrust(now, item.TrustFolder, levelIn(string(saved), item.TrustFolder))
}

// undoTrust takes back a change of the trust, or the restore of one.
func (r *restoration) undoTrust(item *BackedUpItem) error {
	if err := verifySnapshots(r.bundle, r.rec.Items); err != nil {
		return err
	}
	path := realPath(item.OriginalPath) // the owner can have moved it behind a link
	if _, err := os.Stat(path); err != nil {
		return renderer.FileError(path, err)
	}
	var now, next string // of the last try
	undo := BackupRecord{Kind: "restore", RestoreOf: r.rec.ID, RepoSlug: r.rec.RepoSlug, ManifestPath: r.rec.ManifestPath}
	id, err := editTrust(r.state, undo, path, item.TrustFolder, func(text string) (_ string, err error) {
		now = text
		next, err = item.trustBack(r.bundle, now)
		return next, err
	})
	if err != nil {
		return fmt.Errorf("the restore failed: %w", err)
	}
	r.rep.UndoBackupID = id
	r.markRestored(true)
	saved, err := item.content(r.bundle)
	switch {
	case now != next:
		r.rep.RestoredItems = append(r.rep.RestoredItems, path)
	case levelIn(now, item.TrustFolder) != levelIn(string(saved), item.TrustFolder):
		r.skip("Whether Codex trusts %s changed since then, so it stays as it is.", renderer.Tilde(item.TrustFolder))
	}
	return err
}
