package main

import (
	"flag"
	"fmt"
	"slices"

	"github.com/brandonwie/mcpscope/internal/manifest"
	"github.com/brandonwie/mcpscope/internal/migrate"
)

func setupRestore(fs *flag.FlagSet) action {
	stateDir := stateDirFlag(fs)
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
		printRestore(rep, rec)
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

// changeWords say what MCPScope did after it made a backup, by the kind of the backup.
var changeWords = map[string]string{
	"connect": "connected", "read_only": "connected read only:", "disconnect": "disconnected", "restore": "restored",
	"import": "imported servers", "move": "moved the files of version 0.2", "start_over": "started over",
}

// changeOf names the change that a restore of a backup takes back.
func changeOf(b migrate.BackupRecord) string {
	words := changeWords[b.Kind]
	if words == "" {
		words = b.Kind
	}
	if b.RepoPath != "" { // the other kinds are not about one repository
		words += " " + b.RepoSlug
	}
	return words
}

func printRestore(rep *migrate.RestoreReport, rec migrate.BackupRecord) {
	if rec.RepoPath != "" {
		say("Put %s back to how it was before %s.\n", rec.RepoSlug, localTime(rec.CreatedAt))
	} else {
		say("Took back what MCPScope did at %s: %s.\n", localTime(rec.CreatedAt), changeOf(rec))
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
