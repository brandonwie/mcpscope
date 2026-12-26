package main

import (
	"context"
	"flag"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/brandonwie/mcpscope/internal/manifest"
	"github.com/brandonwie/mcpscope/internal/migrate"
	"github.com/brandonwie/mcpscope/internal/term"
)

// listedBackup adds what only the list needs.
type listedBackup struct {
	migrate.BackupRecord
	SizeBytes  int64    `json:"size_bytes"`
	CanRestore bool     `json:"can_restore"`
	WhyNot     string   `json:"why_not,omitempty"`      // for a person, when it cannot
	Later      string   `json:"later,omitempty"`        // of a change that did not finish: the backup to restore before this one
	OnlyCopyOf []string `json:"only_copy_of,omitempty"` // what the owner has nowhere else
}

// keptBackup is one that is old enough to go, and that stays all the same.
type keptBackup struct {
	ID         string   `json:"id"`
	OnlyCopyOf []string `json:"only_copy_of"`
}

func setupBackups(fs *flag.FlagSet) action {
	stateDir := stateDirFlag(fs)
	olderThan := fs.String("older-than", "", "with delete: safely discard backups older than this `age`, such as 30d")
	confirm := fs.String("confirm", "", "with a named backup: accept the `effect` lost, even when MCPScope cannot check the backup")
	asJSON := jsonFlag(fs)
	return func(args []string) error {
		if len(args) > 0 && args[0] == "delete" {
			return deleteBackups(*stateDir, args[1:], *olderThan, slices.Contains(splitList(*confirm), "lost"), *asJSON)
		}
		if len(args) > 1 {
			return usagef("unexpected argument %q", args[1])
		}
		if *olderThan != "" {
			return usagef("--older-than is only for: mcpscope backups delete")
		}
		if *confirm != "" {
			return usagef("--confirm is only for: mcpscope backups delete")
		}
		list, err := migrate.ListBackups(*stateDir)
		if err != nil {
			return err
		}
		only, err := migrate.OnlyCopies(*stateDir)
		if err != nil {
			return err
		}
		if *asJSON {
			sized := make([]listedBackup, len(list))
			for i, b := range list {
				why, _ := whyNotRestored(b, list)
				sized[i] = listedBackup{BackupRecord: b, SizeBytes: migrate.BackupSize(*stateDir, b.ID), CanRestore: why == "", OnlyCopyOf: only[b.ID]}
				if why != "" {
					sized[i].WhyNot = "There is nothing to restore. This change did not finish, and " + why + "."
				}
				if problem := b.AheadRestoreProblem(); problem != "" {
					sized[i].CanRestore, sized[i].WhyNot = false, problem
				}
				if later := b.Later(list); later != nil {
					sized[i].Later = later.ID
				}
			}
			return printJSON(sized)
		}
		printBackups(term.New(os.Stdout), list, only, *stateDir)
		return nil
	}
}

// backupMakers says which changes can be restored. A switch has no backup, and who does not know that
// would take back more than the switch.
const backupMakers = "Connecting, disconnecting, importing, moving, removing, trusting a folder and some agent changes make backups. Starting over backs up readable settings. Take a switch back with mcpscope on or off."

// Keep a command copied from the list in the same store, even when the next command runs elsewhere.
func backupStore(stateDir string) string {
	if stateDir == "" || stateDir == manifest.DefaultStateDir() {
		return ""
	}
	if path, err := filepath.Abs(stateDir); err == nil {
		stateDir = path
	}
	return " --state-dir " + shellPath(stateDir)
}

func printBackups(p *term.Printer, list []migrate.BackupRecord, only map[string][]string, stateDir string) {
	if len(list) == 0 {
		p.Printf("There are no backups. %s\n", backupMakers)
		return
	}
	rows, last := make([][]string, len(list)), []string{}
	for i, b := range list {
		note := ""
		switch {
		case !b.Finished() && b.RestoredAt != "":
			note = "did not finish, taken back"
		case !b.Finished():
			note = "did not finish"
		case b.RestoredAt != "":
			note = "restored " + localTime(b.RestoredAt)
		}
		rows[i] = []string{b.ID, localTime(b.CreatedAt), changeOf(b, list), p.Dim(note)}
		if only[b.ID] != nil {
			last = append(last, b.ID)
		}
	}
	p.Table("", rows)
	store := backupStore(stateDir)
	p.Printf("Take one of these changes back with: mcpscope restore <backup-id>%s\nDelete old ones with: mcpscope backups delete --older-than 30d%s\n", store, store)
	if len(last) > 0 {
		p.Printf("To prevent data loss, MCPScope keeps %s.\n", join(last))
	}
}

// deleteBackups deletes named backups, or old ones. Only a named backup can be given up with --confirm lost.
func deleteBackups(stateDir string, ids []string, age string, lost, asJSON bool) error {
	switch {
	case len(ids) == 0 && age == "":
		return usagef("missing <backup-id>, or --older-than 30d for all old ones")
	case len(ids) > 0 && age != "":
		return usagef("name the backups or use --older-than, but not both")
	}
	list, err := migrate.ListBackups(stateDir)
	if err != nil {
		return err
	}
	only, err := migrate.OnlyCopies(stateDir)
	if err != nil {
		return err
	}
	kept := []keptBackup{}
	if age != "" {
		limit, err := parseAge(age)
		if err != nil {
			return err
		}
		before := time.Now().Add(-limit)
		for _, b := range list {
			made, err := time.Parse(time.RFC3339, b.CreatedAt)
			switch {
			case err != nil || !made.Before(before):
			case only[b.ID] != nil:
				kept = append(kept, keptBackup{b.ID, only[b.ID]})
			default:
				ids = append(ids, b.ID)
			}
		}
	}
	for _, id := range ids {
		if !slices.ContainsFunc(list, func(b migrate.BackupRecord) bool { return b.ID == id }) && !migrate.IsLeftover(stateDir, id) {
			return unknownBackup(list, id, stateDir)
		}
	}
	store := backupStore(stateDir)
	var last []string
	for _, id := range ids {
		if len(only[id]) > 0 {
			last = append(last, fmt.Sprintf("\n  %s: %s. Bring it back with: mcpscope restore %s%s", id, inWords(only[id]), id, store))
		}
	}
	if len(last) > 0 && !lost {
		return fmt.Errorf("nothing was deleted, because nothing else has this of yours:%s\nTo delete it for good, add: --confirm lost", strings.Join(last, ""))
	}
	deleted, err := migrate.DeleteBackups(stateDir, ids, func(id string, only []string) error {
		if len(only) > 0 && (age != "" || !lost) {
			return fmt.Errorf("only this backup still has %s. Bring it back with: mcpscope restore %s%s\nTo delete it for good: mcpscope backups delete %s --confirm lost%s", inWords(only), id, store, id, store)
		}
		return nil
	})
	if len(deleted) > 0 {
		backupsChanged(stateDir)
	}
	switch {
	case asJSON: // also next to an error, because some can be gone by then
		if e := printJSON(map[string]any{"deleted": deleted, "kept": kept}); err == nil {
			err = e
		}
	case len(ids)+len(kept) == 0:
		say("No backup is that old.\n")
	case len(deleted) > 0:
		say("Deleted %s for good.\n", count(len(deleted), "backup", "backups"))
	}
	if !asJSON {
		for _, b := range kept {
			say("%s stays, because only this backup has %s. To delete it too: mcpscope backups delete %s --confirm lost%s\n", b.ID, inWords(b.OnlyCopyOf), b.ID, store)
		}
	}
	return err
}

// Deleting backups changes no settings, so it needs no manifest reload.
func backupsChanged(stateDir string) {
	// A different store has its own socket. The usual settings may override the default one.
	cfg := manifest.DefaultBroker()
	if stateDir == manifest.DefaultStateDir() {
		if m, err := manifest.Load(manifest.DefaultManifestPath()); err == nil {
			cfg = m.Broker
		}
	}
	if client, err := clientOf(cfg, stateDir); err == nil {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		_ = client.BackupsChanged(ctx) // an older or stopped service has no readers to tell
	}
}

// parseAge reads an age such as 30d, 4w or 12h.
func parseAge(age string) (time.Duration, error) {
	units := map[byte]time.Duration{'h': time.Hour, 'd': 24 * time.Hour, 'w': 7 * 24 * time.Hour}
	last := len(age) - 1
	n, err := strconv.ParseUint(age[:last], 10, 16)
	// An age that is too large for a Duration would be negative, and then every backup is old.
	if unit := units[age[last]]; err == nil && unit > 0 && time.Duration(n) <= math.MaxInt64/unit {
		return time.Duration(n) * unit, nil
	}
	return 0, usagef("--older-than takes a number of days, weeks or hours, such as 30d, 4w or 12h, and not %q", age)
}

// changeWords say what MCPScope did after it made a backup, by the kind of the backup.
var changeWords = map[string]string{
	"connect": "connected", "read_only": "connected read only:", "disconnect": "disconnected", "restore": "restored",
	"import": "imported servers", "move": "moved the files of version 0.2", "start_over": "started over", "remove": "removed",
	"agents": "changed the agents of", "trust": "let Codex trust", "lost": "kept lost servers of",
}

// changeOf names the change that a restore of a backup takes back. all are the backups that there
// are: the backup of a restore only names the one that it restored.
func changeOf(b migrate.BackupRecord, all []migrate.BackupRecord) string {
	words := changeWords[b.Kind]
	if words == "" {
		words = b.Kind
	}
	switch {
	case b.Ahead:
		return "copied your servers in " + b.RepoSlug // nothing of them is lost yet
	case b.RepoPath != "", b.Kind == "trust": // the other kinds are not about one repository
		return words + " " + b.RepoSlug
	case b.Server != "":
		return words + " " + b.Server
	case b.Kind != "restore":
		return words
	}
	i := slices.IndexFunc(all, func(old migrate.BackupRecord) bool { return old.ID == b.RestoreOf })
	switch {
	case i < 0:
		return "restored a backup"
	case all[i].Kind == "restore":
		return "took a restore back"
	}
	return "took back: " + changeOf(all[i], nil)
}

// localTime shows a stored UTC time as the clock on the wall shows it.
func localTime(stamp string) string {
	t, err := time.Parse(time.RFC3339, stamp)
	if err != nil {
		return stamp
	}
	return t.Local().Format("2006-01-02 15:04")
}

func unknownBackup(backups []migrate.BackupRecord, id, stateDir string) error {
	var ids []string
	for _, b := range backups {
		ids = append(ids, b.ID)
	}
	hint := didYouMean(id, ids)
	if hint == "" {
		hint = "."
	}
	return fmt.Errorf("there is no backup %q%s List them with: mcpscope backups%s", id, hint, backupStore(stateDir))
}
