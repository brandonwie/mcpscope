package main

import (
	"cmp"
	"flag"
	"os"
	"path/filepath"

	"github.com/brandonwie/mcpscope/internal/manifest"
	"github.com/brandonwie/mcpscope/internal/migrate"
	"github.com/brandonwie/mcpscope/internal/scanner"
)

func setupRemoveRepo(fs *flag.FlagSet) action {
	path := manifestFlag(fs)
	clean := fs.Bool("clean", false, "also remove what MCPScope wrote into the repository")
	asJSON := jsonFlag(fs)
	return func(args []string) error {
		m, err := loadManifest(*path)
		if err != nil {
			return err
		}
		repo, ok := m.Repos[args[0]]
		if !ok {
			return cmp.Or(leftBehind(*path, args[0]), unknownRepo(m, args[0]))
		}
		rep, err := migrate.Disconnect(migrate.DisconnectOptions{ManifestPath: *path, Slug: args[0], Clean: *clean})
		if err != nil {
			return err
		}
		tellServiceAfter(*path, manifest.DefaultStateDir(), rep.BackupID)
		if *asJSON {
			return printJSON(rep)
		}
		printDisconnect(rep, repo, *clean)
		if !*clean {
			sayStopped(m, rep.Removed) // by the files that are still there
		} else {
			sayLeftFolders(m) // the settings can have had another folder before
		}
		return nil
	}
}

// printDisconnect never says that everything went away when a file still has entries of MCPScope.
func printDisconnect(rep *migrate.DisconnectReport, repo manifest.RepoConfig, clean bool) {
	_, gone := repoFolder(repo.Path)
	switch {
	case len(rep.Left) > 0:
		say("Disconnected %s, but not everything there is as it was before MCPScope:\n", rep.Removed)
		sayLeft(rep.Left)
	case rep.WorktreeOf != "":
		say("Disconnected %s.\n", rep.Removed)
	case gone != nil:
		say("Disconnected %s. Its folder is gone, so there was nothing to remove from it.\n", rep.Removed)
	case clean:
		say("Disconnected %s and removed what MCPScope wrote into it.\n", rep.Removed)
	case len(repo.Vendors) == 0:
		say("Disconnected %s. It was connected read only, so its files stay as they are.\n", rep.Removed)
	default:
		say("Disconnected %s. What MCPScope wrote into it is still there.\nTo remove that too, undo this and then run: mcpscope remove-repo %s --clean\n", rep.Removed, rep.Removed)
	}
	if rep.WorktreeOf != "" {
		say("It is a worktree of %s, so it gets the servers of %s now.\n", rep.WorktreeOf, rep.WorktreeOf)
	}
	sayNotes(rep.Notes)
	for _, f := range rep.BlockedFiles {
		who := "not for its agents" // when the whole folder is in the way
		if f.Agent != "" {
			who = "not for " + agentName(f.Agent)
		}
		say("  %s: %s: %s.", who, tilde(f.Path), f.Reason)
		if f.Repair != "" {
			say(" Repair it with: %s", f.Repair)
		}
		say("\n")
	}
	say("Undo with: mcpscope restore %s\n", rep.BackupID)
}

// sayLeft names the files that MCPScope could not clean, with the reason. An entry that needs
// MCPScope does not work any more, so a person has to take it out.
func sayLeft(files []migrate.FileNote) {
	for _, f := range files {
		say("  %s: %s.", tilde(f.Path), f.Reason)
		if f.Repair != "" {
			say(" Remove them with: %s", f.Repair)
		} else if names := ownEntries(f); len(names) > 0 && f.Status != "replaced_link" { // those go away
			say(" Take out by hand: %s", join(names))
		}
		say("\n")
	}
}

// ownEntries names the servers in the config file of an agent that lead to MCPScope.
func ownEntries(f migrate.FileNote) (names []string) {
	path := f.Path
	if fi, err := os.Stat(path); err == nil && fi.IsDir() { // the note is about the folder of the file
		path = filepath.Join(path, map[string]string{"codex": "config.toml", "agy": "mcp_config.json"}[f.Agent])
	}
	cfg, err := scanner.InspectConfigFile("", path, f.Agent)
	if err != nil {
		return nil
	}
	for _, s := range cfg.Servers {
		if s.AlreadyBrokered {
			names = append(names, s.Name)
		}
	}
	return names
}
