package migrate

import (
	"errors"
	"fmt"
	"os"
	"time"

	"github.com/brandonwie/mcpscope/internal/audit"
	"github.com/brandonwie/mcpscope/internal/gitrepo"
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
	target, resErr := renderer.ResolveTarget(item.OriginalPath)
	if resErr != nil {
		r.skip("%s stays as it is, because Git gave no answer: %v.%s", renderer.Tilde(item.OriginalPath), resErr, r.backupCopyNote(item))
		return nil
	}
	if _, err := os.Stat(target); err != nil {
		return renderer.FileError(target, err)
	}
	base, _, baseErr := renderer.ExistingBase(target)
	if baseErr != nil {
		r.skip("%s stays as it is, because Git gave no answer: %v.%s", renderer.Tilde(target), baseErr, r.backupCopyNote(item))
		return nil
	}
	var watch gitrepo.IndexWatch
	inGit := false
	if _, locErr := gitrepo.Locate(base); !gitrepo.IsOutside(locErr) {
		if locErr != nil {
			r.skip("%s stays as it is, because Git gave no answer: %v.%s", renderer.Tilde(target), locErr, r.backupCopyNote(item))
			return nil
		}
		if lock := gitrepo.Settled(base, time.Second); lock != "" {
			r.skip("%s stays as it is, because Git is changing this folder at the moment. If no Git command runs here, delete %s.%s", renderer.Tilde(target), lock, r.backupCopyNote(item))
			return nil
		}
		watch = gitrepo.WatchIndex(base)
		if why := renderer.WhyShared(target); why != "" && why != renderer.OpenReason {
			r.skip("%s stays as it is: %s.%s", renderer.Tilde(target), why, r.backupCopyNote(item))
			return nil
		}
		inGit = true
	}
	var now, next string // of the last try
	skipped := false
	undo := BackupRecord{Kind: "restore", RestoreOf: r.rec.ID, RepoSlug: r.rec.RepoSlug, ManifestPath: r.rec.ManifestPath}
	id, err := withBackup(r.state, undo, func(c *change) error {
		if err := c.save("codex_trust", "codex", target); err != nil {
			return err
		}
		saved, err := c.item("codex_trust").content(c.bundle)
		if err != nil {
			return err
		}
		out, err := item.trustBack(r.bundle, string(saved))
		if err != nil {
			return renderer.FileError(target, err)
		}
		c.item("codex_trust").TrustFolder, c.item("codex_trust").TrustLevel = item.TrustFolder, levelIn(out, item.TrustFolder)
		return nil
	}, func(c *change) error {
		return inOrder(func() error {
			retry := false
			return renderer.Again(func() error {
				var ready func() error
				if inGit {
					if retry {
						if lock := gitrepo.WaitLock(base, time.Second); lock != "" {
							r.skip("%s stays as it is, because Git is changing this folder at the moment. If no Git command runs here, delete %s.%s", renderer.Tilde(target), lock, r.backupCopyNote(item))
							skipped = true
							return nil
						}
						watch = gitrepo.WatchIndex(base)
						if why := renderer.WhyShared(target); why != "" && why != renderer.OpenReason {
							r.skip("%s stays as it is: %s.%s", renderer.Tilde(target), why, r.backupCopyNote(item))
							skipped = true
							return nil
						}
					}
					ready = func() error {
						if watch.Changed() {
							return renderer.ErrFileChanged
						}
						return nil
					}
				}
				retry = true
				return c.editFileOnce(target, 0, ready, func(raw []byte) ([]byte, error) {
					if raw == nil {
						return nil, fmt.Errorf("%w: it is gone", errNoGlobal)
					}
					now = string(raw)
					var err error
					next, err = item.trustBack(r.bundle, now)
					if err != nil {
						return nil, renderer.FileError(target, err)
					}
					return []byte(next), nil
				})
			})
		})
	})
	if err != nil {
		return fmt.Errorf("the restore failed: %w", err)
	}
	if skipped {
		r.finish(id, false)
		return nil
	}
	r.finish(id, true)
	saved, err := item.content(r.bundle)
	switch {
	case now != next:
		r.rep.RestoredItems = append(r.rep.RestoredItems, target)
	case levelIn(now, item.TrustFolder) != levelIn(string(saved), item.TrustFolder):
		r.skip("Whether Codex trusts %s changed since then, so it stays as it is.", renderer.Tilde(item.TrustFolder))
	}
	return err
}
