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
	last := fs.Bool("last", false, "choose the newest change with a backup, skipping restores and copies of lost servers")
	asJSON := jsonFlag(fs)
	return func(args []string) error {
		switch {
		case len(args) == 0 && !*last:
			return usagef("missing <backup-id>, or --last for the newest change that has a backup")
		case len(args) > 0 && *last:
			return usagef("name a backup or use --last, but not both")
		}
		choose := func(backups []migrate.BackupRecord) (rec migrate.BackupRecord, err error) {
			if *last {
				rec, err = lastChange(*stateDir, backups)
			} else if i := slices.IndexFunc(backups, func(b migrate.BackupRecord) bool { return b.ID == args[0] }); i >= 0 {
				rec = backups[i]
			} else {
				err = unknownBackup(backups, args[0], *stateDir)
			}
			if err == nil {
				err = nothingToRestore(rec, backups, *stateDir)
			}
			return rec, err
		}
		backups, err := migrate.ListBackups(*stateDir)
		if err != nil {
			return err
		}
		rec, err := choose(backups)
		if err != nil {
			return err
		}
		rep, err := migrate.Undo(*stateDir, rec.ID, func(now []migrate.BackupRecord) error {
			again, err := choose(now) // another command can have been at work until this moment
			if err == nil && again.ID != rec.ID {
				err = fmt.Errorf("nothing was restored, because another command was at work until now, and the last change is another one: %s. To take that one back, run this command again", changeOf(again, now))
			}
			rec, backups = again, now
			return err
		})
		if err != nil {
			return err
		}
		rep.Skipped = append(rep.Skipped, migrate.Untraced(*stateDir, rec.ID)...)
		path := rec.ManifestPath
		if path == "" { // a very old backup
			path = manifest.DefaultManifestPath()
		}
		tellServiceAfter(path, *stateDir, rec.ID)
		if *asJSON {
			return printJSON(rep)
		}
		printRestore(rep, rec, backups, *stateDir)
		if m, _ := loadManifest(path); m != nil {
			sayStopped(m, rec.RepoSlug)
			sayUnfinished(*stateDir, path, rec.RepoPath) // one that this restore did not put behind it
		}
		return nil
	}
}

// lastChange returns the backup of the newest change that is not a restore itself. Run twice, it
// does not go on to the change before that: nobody who only wants to be sure expects this. A backup of
// lost servers does not count: there is no change of MCPScope behind it, and the service can make one. When nobody can
// tell which one is the last, it takes none: another one would take work away that the person wants to keep.
func lastChange(stateDir string, backups []migrate.BackupRecord) (last migrate.BackupRecord, err error) {
	store := stateOption(stateDir)
	changes := slices.DeleteFunc(slices.Clone(backups), func(b migrate.BackupRecord) bool { return b.Kind == "restore" || b.Kind == "lost" })
	if len(changes) > 0 {
		last = changes[0]
	}
	damaged, err := migrate.DamagedSince(stateDir, last.ID)
	switch {
	case err != nil:
		return last, err
	case len(damaged) > 0:
		for i, dir := range damaged {
			damaged[i] = tilde(dir)
		}
		return last, fmt.Errorf("nothing was restored, because MCPScope cannot read %s: %s. Take back another change with mcpscope restore <backup-id>%s. List them with: mcpscope backups%s", oneOrMany(damaged, "a backup that can be the newest one", "some backups that can be the newest one"), inWords(damaged), store, store)
	case len(changes) == 0:
		return last, errors.New("there is no backup to restore. " + strings.TrimSuffix(backupMakers, "."))
	}
	// Version 0.3 could make several in one second. One that failed there and went back did nothing.
	same := slices.DeleteFunc(changes, func(b migrate.BackupRecord) bool { return b.CreatedAt != last.CreatedAt })
	if did := slices.DeleteFunc(slices.Clone(same), func(b migrate.BackupRecord) bool { return !b.Finished() && b.RestoredAt != "" }); len(did) > 0 {
		same, last = did, did[0]
	}
	if len(same) > 1 {
		var list []string
		for _, b := range same {
			list = append(list, fmt.Sprintf("%s (mcpscope restore %s)", changeOf(b, backups), b.ID+store))
		}
		return last, fmt.Errorf("nothing was restored, because MCPScope cannot tell which change was the last one. These began in the same second (%s): %s. Take back the one that you mean with its command", localTime(last.CreatedAt), inWords(list))
	}
	if last.RestoredAt != "" {
		return last, fmt.Errorf("the last change is taken back already (%s: %s). Take back an older one with mcpscope restore <backup-id>%s. List them with: mcpscope backups%s", localTime(last.CreatedAt), changeOf(last, backups), store, store)
	}
	return last, nil
}

// nothingToRestore refuses a change that never finished when a restore of it can only do harm.
func nothingToRestore(rec migrate.BackupRecord, backups []migrate.BackupRecord, stateDir string) error {
	why, later := whyNotRestored(rec, backups)
	if why == "" {
		return nil
	}
	if later != nil {
		why += ". Take that one back with: mcpscope restore " + later.ID + stateOption(stateDir)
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

func printRestore(rep *migrate.RestoreReport, rec migrate.BackupRecord, backups []migrate.BackupRecord, stateDir string) {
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
	if !same && rep.UndoBackupID != "" {
		say("Undo with: mcpscope restore %s%s\n", rep.UndoBackupID, stateOption(stateDir))
	}
}
