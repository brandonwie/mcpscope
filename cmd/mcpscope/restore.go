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

func setupRestore(fs *flag.FlagSet) action {
	stateDir := stateDirFlag(fs)
	last := fs.Bool("last", false, "restore the newest backup, without its ID")
	asJSON := jsonFlag(fs)
	return func(args []string) error {
		switch {
		case len(args) == 0 && !*last:
			return usagef("missing <backup-id>, or --last for the newest one")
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
		if err == nil {
			err = nothingToRestore(rec, backups)
		}
		if err != nil {
			return err
		}
		rep, err := migrate.Undo(*stateDir, rec.ID)
		if err != nil {
			return err
		}
		rep.Skipped = append(rep.Skipped, migrate.Untraced(*stateDir, rec.ID)...)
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
// does not go on to the change before that: nobody who only wants to be sure expects this. A backup of
// lost servers does not count: there is no change of MCPScope behind it, and the service can make one.
func lastChange(backups []migrate.BackupRecord) (migrate.BackupRecord, error) {
	i := slices.IndexFunc(backups, func(b migrate.BackupRecord) bool { return b.Kind != "restore" && b.Kind != "lost" })
	if i < 0 {
		return migrate.BackupRecord{}, errors.New("there is no backup to restore. " + strings.TrimSuffix(backupMakers, "."))
	}
	if last := backups[i]; last.RestoredAt != "" {
		return last, fmt.Errorf("the last change is taken back already (%s: %s). Take back an older one with mcpscope restore <backup-id>. List them with: mcpscope backups", localTime(last.CreatedAt), changeOf(last, backups))
	}
	return backups[i], nil
}

// nothingToRestore refuses a change that never finished when a restore of it can only do harm.
func nothingToRestore(rec migrate.BackupRecord, backups []migrate.BackupRecord) error {
	why, later := whyNotRestored(rec, backups)
	if why == "" {
		return nil
	}
	if later != nil {
		why += ". Take that one back with: mcpscope restore " + later.ID
	}
	return fmt.Errorf("there is nothing to restore. This change did not finish (%s: %s), and %s", localTime(rec.CreatedAt), changeOf(rec, backups), why)
}

// whyNotRestored is the rest of a sentence about a change that did not finish, and names the later change that keeps
// it from going back. It is empty when a restore can help. The app reads the same answer in the list of the backups.
func whyNotRestored(rec migrate.BackupRecord, backups []migrate.BackupRecord) (why string, later *migrate.BackupRecord) {
	if !rec.Finished() && rec.RestoredAt != "" {
		return "it is taken back already", nil
	}
	if later = rec.Later(backups); later == nil {
		return "", nil
	}
	return fmt.Sprintf("a later one worked (%s: %s)", localTime(later.CreatedAt), changeOf(*later, backups)), later
}

func printRestore(rep *migrate.RestoreReport, rec migrate.BackupRecord, backups []migrate.BackupRecord) {
	when, change := localTime(rec.CreatedAt), changeOf(rec, backups)
	same := len(rep.RestoredItems)+len(rep.RemovedPaths) == 0
	switch {
	case same:
		say("Nothing had to change. The backup is of %s: %s.\n", when, change)
	case rec.Kind == "lost":
		say("Put servers of %s back that had gone away with their file.\n", rec.RepoSlug)
	case rec.RepoPath != "":
		say("Put %s back to how it was before %s. This took back: %s.\n", rec.RepoSlug, when, change)
	default:
		say("Took back what MCPScope did at %s: %s.\n", when, change)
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
	if !same {
		say("Undo with: mcpscope restore %s\n", rep.UndoBackupID)
	}
}
