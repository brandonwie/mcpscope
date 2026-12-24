package main

import (
	"errors"
	"flag"
	"fmt"
	"slices"
	"strings"

	"github.com/brandonwie/mcpscope/internal/manifest"
	"github.com/brandonwie/mcpscope/internal/migrate"
)

// restored is what restore prints as JSON.
type restored struct {
	*migrate.RestoreReport
	UndoBackupID string `json:"undo_backup_id"` // a restore of this backup takes the restore back
}

func setupRestore(fs *flag.FlagSet) action {
	stateDir := stateDirFlag(fs)
	confirm := fs.String("confirm", "", "accept this `effect`: overwrite, when later work goes away too")
	asJSON := jsonFlag(fs)
	return func(args []string) error {
		backups, err := migrate.ListBackups(*stateDir)
		if err != nil {
			return err
		}
		i := slices.IndexFunc(backups, func(b migrate.BackupRecord) bool { return b.ID == args[0] })
		if i < 0 {
			return unknownBackup(backups, args[0])
		}
		rec := backups[i]
		rec.RepoSlug = aboutRepo(*stateDir, rec)
		if rec.ManifestPath == "" {
			rec.ManifestPath = manifest.DefaultManifestPath()
		}
		if !slices.Contains(splitList(*confirm), "overwrite") {
			lost, err := losses(*stateDir, rec, backups)
			if err != nil {
				return err
			}
			if len(lost) > 0 {
				return fmt.Errorf("a restore of this backup takes more back than its own change. This would go away too:\n  %s\nTo do it anyway, with a new backup first: mcpscope restore %s --confirm overwrite", strings.Join(lost, "\n  "), rec.ID)
			}
		}
		out := restored{}
		if out.UndoBackupID, err = saveBeforeRestore(*stateDir, rec); err != nil {
			return err
		}
		if out.RestoreReport, err = migrate.Restore(*stateDir, rec.ID); err != nil {
			_, back := migrate.Restore(*stateDir, out.UndoBackupID)
			return errors.Join(fmt.Errorf("the restore failed, so everything went back to how it was: %w", err), back)
		}
		tellService(rec.ManifestPath, *stateDir)
		if *asJSON {
			return printJSON(out)
		}
		out.print(rec)
		return nil
	}
}

func unknownBackup(backups []migrate.BackupRecord, id string) error {
	var ids []string
	for _, b := range backups {
		ids = append(ids, b.ID)
	}
	hint := didYouMean(id, ids)
	if hint == "" {
		hint = "."
	}
	return fmt.Errorf("there is no backup %q%s List them with: mcpscope backups", id, hint)
}

func (r *restored) print(rec migrate.BackupRecord) {
	what := rec.RepoSlug + " back to how it was"
	if rec.RepoSlug == "" || rec.RepoSlug == "home" { // an import, or the move of the old data folders
		what = "the settings back to how they were"
	}
	say("Put %s before %s.\n", what, localTime(rec.CreatedAt))
	for _, row := range []struct {
		label string
		paths []string
	}{{"put back", r.RestoredItems}, {"removed, because it was not there", r.RemovedPaths}} {
		if paths := slices.Compact(slices.Sorted(slices.Values(tildes(row.paths)))); len(paths) > 0 {
			say("  %s: %s\n", row.label, join(paths))
		}
	}
	for _, note := range r.Skipped {
		say("  %s\n", note)
	}
	say("Undo with: mcpscope restore %s\n", r.UndoBackupID)
}
