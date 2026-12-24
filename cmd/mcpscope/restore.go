package main

import (
	"errors"
	"flag"
	"fmt"
	"slices"

	"github.com/brandonwie/mcpscope/internal/manifest"
	"github.com/brandonwie/mcpscope/internal/migrate"
)

func setupRestore(fs *flag.FlagSet) action {
	stateDir := stateDirFlag(fs)
	last := fs.Bool("last", false, "take back the newest change, without its ID")
	asJSON := jsonFlag(fs)
	return func(args []string) error {
		switch {
		case len(args) == 0 && !*last:
			return usagef("missing <backup-id>, or --last for the newest change")
		case len(args) > 0 && *last:
			return usagef("name a backup or use --last, but not both")
		}
		backups, err := migrate.ListBackups(*stateDir)
		if err != nil {
			return err
		}
		var rec migrate.BackupRecord
		if *last {
			rec, err = lastChange(backups)
		} else if i := slices.IndexFunc(backups, func(b migrate.BackupRecord) bool { return b.ID == args[0] }); i >= 0 {
			rec = backups[i]
		} else {
			err = unknownBackup(backups, args[0])
		}
		if err != nil {
			return err
		}
		rep, err := migrate.Undo(*stateDir, rec.ID)
		if err != nil {
			return err
		}
		path := rec.ManifestPath
		if path == "" { // a very old backup
			path = manifest.DefaultManifestPath()
		}
		tellService(path, *stateDir)
		if *asJSON {
			return printJSON(rep)
		}
		printRestore(rep, rec, backups)
		return nil
	}
}

// lastChange returns the backup of the newest change that is not a restore itself. Run twice, it
// does not go on to the change before that: nobody who only wants to be sure expects this.
func lastChange(backups []migrate.BackupRecord) (migrate.BackupRecord, error) {
	i := slices.IndexFunc(backups, func(b migrate.BackupRecord) bool { return b.Kind != "restore" })
	if i < 0 {
		return migrate.BackupRecord{}, errors.New("there is no change to take back. MCPScope makes a backup before it changes a config file")
	}
	if last := backups[i]; last.RestoredAt != "" {
		return last, fmt.Errorf("the last change is taken back already (%s: %s). Take back an older one with mcpscope restore <backup-id>. List them with: mcpscope backups", localTime(last.CreatedAt), changeOf(last, backups))
	}
	return backups[i], nil
}

func printRestore(rep *migrate.RestoreReport, rec migrate.BackupRecord, backups []migrate.BackupRecord) {
	if rec.RepoPath != "" {
		say("Put %s back to how it was before %s.\n", rec.RepoSlug, localTime(rec.CreatedAt))
	} else {
		say("Took back what MCPScope did at %s: %s.\n", localTime(rec.CreatedAt), changeOf(rec, backups))
	}
	for _, row := range []struct {
		label string
		paths []string
	}{{"put back", rep.RestoredItems}, {"removed, because it was not there", rep.RemovedPaths}} {
		if paths := slices.Compact(slices.Sorted(slices.Values(tildes(row.paths)))); len(paths) > 0 {
			say("  %s: %s\n", row.label, join(paths))
		}
	}
	for _, note := range rep.Skipped {
		say("  %s\n", note)
	}
	say("Undo with: mcpscope restore %s\n", rep.UndoBackupID)
}
