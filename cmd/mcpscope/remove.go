package main

import (
	"cmp"
	"context"
	"errors"
	"flag"
	"fmt"
	"slices"
	"time"

	"github.com/brandonwie/mcpscope/internal/manifest"
	"github.com/brandonwie/mcpscope/internal/migrate"
)

func setupRemove(fs *flag.FlagSet) action {
	path := manifestFlag(fs)
	state := stateDirFlag(fs)
	dryRun := fs.Bool("dry-run", false, "show what would happen, and change nothing")
	asJSON := jsonFlag(fs)
	return func(args []string) error {
		name := args[0]
		m, err := loadManifest(*path)
		if err != nil {
			return err
		}
		_, known := m.Servers[name]
		if _, repo := m.Repos[name]; !known && repo {
			return fmt.Errorf("%s is a repository and not a server. Disconnect it with: mcpscope remove-repo %s", name, name)
		}
		rep, err := migrate.RemoveServer(migrate.RemoveOptions{ManifestPath: *path, StateDir: *state, Server: name, DryRun: *dryRun})
		if errors.Is(err, migrate.ErrNoServer) { // not in settings (or another command took it out just now)
			if _, gone := loadServer(*path, name); gone != nil {
				return gone
			}
			return unknownServer(m, name)
		}
		if err != nil {
			return err
		}
		var late error
		if !*dryRun {
			late = reloadServiceAfter(m.Broker, *state, switchTimeout, rep.BackupID)
		}
		warning := ""
		if late != nil {
			warning = fmt.Sprintf("Agents that run now can still reach %s, because %s", name, late)
		}
		if *asJSON {
			if warning != "" { // a program reads only the answer
				rep.Skipped = append(rep.Skipped, warning)
			}
			return printJSON(rep)
		}
		printRemoval(rep, m)
		if len(rep.Repos) > 0 {
			sayUnfinished(*state, *path, foldersOf(m, rep.Repos...)...)
		}
		if warning != "" {
			warn("%s\n", warning)
		}
		return nil
	}
}

// printRemoval says what a removal did. m has the settings from before it.
func printRemoval(r *migrate.RemoveReport, m *manifest.Manifest) {
	srv, had := m.Servers[r.Server]
	where, off := "in no repository", except(r.Repos, r.On)
	switch {
	case len(r.On) > 0 && len(off) > 0:
		where = "on in " + inWords(r.On) + ", and off in " + inWords(off)
	case len(r.On) > 0:
		where = "on in " + inWords(r.On)
	case len(off) > 0:
		where = "off in " + inWords(off)
	}
	gone := "is deleted"
	if r.DryRun {
		say("Without --dry-run, this takes %s out of MCPScope. It is %s.\n", r.Server, where)
		gone = "goes away"
	} else {
		say("Removed %s. It was %s.\n", r.Server, where)
	}
	if r.Key {
		say("  Its key %s. The backup keeps it, encrypted.\n", gone)
	}
	switch {
	case r.SignIn && r.Key:
		say("  The sign-in that it had before the key %s too, and no backup keeps it.\n", gone)
	case r.SignIn:
		say("  Its sign-in %s.\n", gone)
	}
	if len(r.SharedWith) > 0 {
		say("  Its key stays, because %s %s it too.\n", inWords(r.SharedWith), oneOrMany(r.SharedWith, "uses", "use"))
	}
	if had && !throughService(srv) {
		say("  Each agent connects to %s by itself, and MCPScope does not change that.\n", r.Server)
	} else if had && startedByAgent(srv) && slices.ContainsFunc(r.On, func(slug string) bool {
		return len(m.Repos[slug].Vendors) > 0 && m.Repos[slug].Servers[r.Server].EffectiveExposure() == "native"
	}) {
		say("  Agents that run now keep it until their session ends.\n")
	}
	for _, note := range r.Skipped {
		say("  %s\n", note)
	}
	for _, file := range r.Left {
		say("  %s: %s. ", tilde(file.Path), file.Reason)
		if file.Repair != "" {
			say("To take %s out of it too: %s\n", r.Server, file.Repair)
		} else {
			say("Take %s out of it by hand.\n", r.Server)
		}
	}
	if r.DryRun {
		return
	}
	say("Undo with: mcpscope restore %s\n", r.BackupID)
	switch {
	case r.SignIn && r.Key:
		say("That does not bring the sign-in back. To use one again after it: mcpscope vault clear-headers %s --sign-in, and then mcpscope login %s\n", r.Server, r.Server)
	case r.SignIn:
		say("That does not bring the sign-in back. After it, sign in again with: mcpscope login %s\n", r.Server)
	}
}

// reloadService makes a running service read the settings now, and its error says why the service does
// not have them. tellService is the one for a change that can wait a moment. Without a service there
// is nobody to tell, and that is no error.
func reloadService(cfg manifest.BrokerConfig, stateDir string, limit time.Duration) error {
	return reloadServiceAfter(cfg, stateDir, limit, "")
}

func reloadServiceAfter(cfg manifest.BrokerConfig, stateDir string, limit time.Duration, backupID string) error {
	bc, err := clientOf(cfg, stateDir)
	if err != nil {
		return err
	}
	bc.HTTPClient.Timeout = 0 // the limit counts, which can be longer
	ctx, cancel := context.WithTimeout(context.Background(), limit)
	defer cancel()
	if backupID != "" {
		err = bc.ReloadAfterBackup(ctx)
	} else {
		err = bc.Reload(ctx)
	}
	if notRunning(err) {
		return nil
	}
	return cmp.Or(refusal(err), serviceError(tooSlow(bc, "the MCPScope service", err)))
}
