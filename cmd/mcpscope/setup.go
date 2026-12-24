package main

import (
	"errors"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"time"

	"github.com/brandonwie/mcpscope/internal/manifest"
	"github.com/brandonwie/mcpscope/internal/migrate"
	"github.com/brandonwie/mcpscope/internal/oauth"
	"github.com/brandonwie/mcpscope/internal/onboard"
	"github.com/brandonwie/mcpscope/internal/term"
)

func newManifest() *manifest.Manifest {
	return &manifest.Manifest{
		SchemaVersion: manifest.SchemaVersion,
		Broker:        manifest.DefaultBroker(),
		Servers:       map[string]manifest.ServerConfig{},
		Repos:         map[string]manifest.RepoConfig{},
	}
}

// oldManifest says where the settings are that a new manifest replaced.
type oldManifest struct{ backup, file string }

func (o oldManifest) print() {
	if o.backup != "" {
		say("Bring the old one back with: mcpscope restore %s\n", o.backup)
	}
	if o.file != "" {
		say("MCPScope could not read the old one. It is now here: %s\n", tilde(o.file))
	}
}

// createManifest writes a whole new manifest. It looks for an old one under the lock, so
// that two commands cannot both find none. With force it replaces the old one.
func createManifest(path string, force bool, m *manifest.Manifest) (old oldManifest, err error) {
	err = manifest.WithLock(path, func() (err error) {
		if err = checkOldHome(path); err != nil {
			return err
		}
		save := func() error { return manifest.Save(path, m) }
		switch now, loadErr := manifest.Load(path); {
		case errors.Is(loadErr, os.ErrNotExist):
			return save()
		case !force && loadErr != nil:
			return fmt.Errorf("there is already a manifest, but MCPScope cannot read it. Repair it, or start over with --force, which keeps the old file: %w", loadErr)
		case !force:
			return fmt.Errorf("there is already a manifest at %s, with %s and %s. Add to it with mcpscope onboard or mcpscope adopt <folder>",
				tilde(path), count(len(now.Repos), "repository", "repositories"), count(len(now.Servers), "server", "servers"))
		case loadErr != nil: // a restore could not read it either
			old.file = path + time.Now().Format(".20060102-150405")
			if err := os.Rename(path, old.file); err != nil {
				return err
			}
			if err := save(); err != nil {
				return errors.Join(err, os.Rename(old.file, path))
			}
			return nil
		}
		old.backup, err = backUp(manifest.DefaultStateDir(), path, nil, save)
		return err
	})
	if err == nil {
		tellService(path, manifest.DefaultStateDir())
	}
	return old, err
}

// backUp makes a backup of the manifest, the key store and the files before it runs change, and
// returns its ID. When change fails, everything goes back. The caller holds the lock of the
// manifest.
func backUp(state, path string, files []string, change func() error) (id string, err error) {
	vault := manifest.VaultDir(state)
	err = oauth.WithVaultLock(vault, func() (err error) {
		noCheck := func() error { return nil }
		id, err = migrate.OnboardTransaction(state, path, filepath.Join(vault, "tokens.enc"), "", files, noCheck, change)
		return err
	})
	return id, err
}

func setupInit(fs *flag.FlagSet) action {
	path := manifestFlag(fs)
	force := fs.Bool("force", false, "start over: replace the manifest that is there, after a backup")
	empty := fs.Bool("empty", false, "start without servers")
	return func([]string) error {
		m := newManifest()
		m.Cache = manifest.CacheConfig{Tier1TTLSec: 300, Tier2TTLSec: 60, MaxEntries: 512}
		if !*empty {
			m.Servers["notion"] = manifest.ServerConfig{
				Transport: "http", URL: "https://mcp.notion.com/mcp", BrokerID: "notion",
				AuthTier: "broker", AccessContract: "read_write",
			}
		}
		old, err := createManifest(*path, *force, m)
		if err != nil {
			return err
		}
		say("Created %s.\n", tilde(*path))
		old.print()
		say("Next, import the servers that your agents already have: mcpscope onboard\nOr connect a repository: mcpscope adopt <folder>\n")
		return nil
	}
}

func setupImportB3(fs *flag.FlagSet) action {
	path := manifestFlag(fs)
	catalogOnly := fs.Bool("catalog-only", false, "import the servers and leave out the repositories")
	force := fs.Bool("force", false, "replace the manifest that is there, after a backup")
	asJSON := jsonFlag(fs)
	return func(args []string) error {
		m, skipped, err := manifest.ImportB3WithSkipped(args[0])
		if err != nil {
			return err
		}
		if *catalogOnly {
			m.Repos = map[string]manifest.RepoConfig{}
		}
		old, err := createManifest(*path, *force, m)
		if err != nil {
			return err
		}
		if *asJSON {
			return printJSON(map[string]any{
				"manifest": *path, "servers": len(m.Servers), "repos": len(m.Repos),
				"skipped": append([]string{}, skipped...), "backup_id": old.backup,
			})
		}
		say("Imported %s and %s into %s.\n", count(len(m.Servers), "server", "servers"),
			count(len(m.Repos), "repository", "repositories"), tilde(*path))
		if len(skipped) > 0 {
			say("Left out, because their start command is unknown: %s\n", join(skipped))
		}
		old.print()
		return nil
	}
}

func setupMigrateHome(fs *flag.FlagSet) action {
	path := manifestFlag(fs)
	dry := fs.Bool("dry-run", false, "show what would move, and change nothing")
	asJSON := jsonFlag(fs)
	return func([]string) error {
		r, err := migrate.MigrateHome(*path, *dry)
		if err != nil {
			return err
		}
		if !*dry && !r.AlreadyMigrated {
			tellService(*path, manifest.DefaultStateDir())
		}
		old := leftOut(*path)
		if old != "" {
			r.Skipped = append(r.Skipped, old)
		}
		if *asJSON {
			return printJSON(r)
		}
		what := fmt.Sprintf("%s to %s and %s", count(len(r.MigratedFiles), "file", "files"), tilde(r.HomeDir),
			count(len(r.CleanedLegacyStubs), "old file", "old files"))
		switch {
		case r.AlreadyMigrated && old != "":
			say("Nothing moved, because there are newer settings in %s.\n", tilde(r.HomeDir))
		case r.AlreadyMigrated:
			say("There is nothing to move. Everything is in %s.\n", tilde(r.HomeDir))
		case r.DryRun:
			say("Would move or write %s would go away. Do it with: mcpscope migrate-home\n", what)
		default:
			say("Moved or wrote %s are gone. Undo with: mcpscope restore %s\n", what, r.BackupID)
		}
		for _, path := range r.Skipped {
			say("  left alone: %s\n", tilde(path))
		}
		if old != "" {
			say("To use the old settings instead, move %s away and run this again.\n", tilde(*path))
		}
		return nil
	}
}

// leftOut returns the settings of version 0.2 that did not move, because there were new ones
// already. A move that took them has them in its backup.
func leftOut(path string) string {
	old := manifest.LegacyManifestPath()
	_, oldErr := os.Stat(old)
	_, newErr := os.Stat(path)
	if oldErr != nil || newErr != nil || filepath.Clean(path) != filepath.Join(manifest.DefaultHomeDir(), "manifest.json") {
		return ""
	}
	backups, _ := migrate.ListBackups(manifest.DefaultStateDir())
	for _, b := range backups {
		if slices.ContainsFunc(b.Items, func(item migrate.BackedUpItem) bool { return item.Kind == "source" && item.OriginalPath == old }) {
			return ""
		}
	}
	return old
}

func setupOnboard(fs *flag.FlagSet) action {
	var o onboard.ApplyOptions
	fs.StringVar(&o.ManifestPath, "manifest", manifest.DefaultManifestPath(), "manifest `file`")
	fs.StringVar(&o.StateDir, "state-dir", manifest.DefaultStateDir(), "state `folder`")
	fs.StringVar(&o.PlanSHA, "plan-sha", "", "stop if the plan is not the one with this `hash`")
	fs.BoolVar(&o.VaultHeaders, "vault-headers", false, "also import servers with a key, and move the key to the encrypted vault")
	fs.BoolVar(&o.PruneGlobal, "prune-global", false, "remove the imported servers from the global settings of Claude Code, Codex and Antigravity")
	fs.BoolVar(&o.DryRun, "dry-run", false, "show the result of --apply, and change nothing")
	servers := fs.String("servers", "", "import only these `servers`, separated by commas")
	apply := fs.Bool("apply", false, "import the servers")
	asJSON := jsonFlag(fs)
	return func([]string) error {
		if err := checkOldHome(o.ManifestPath); err != nil {
			return err
		}
		if !*apply && !o.DryRun {
			plan, err := onboard.Scan(o.Options)
			if err != nil {
				return err
			}
			if *asJSON {
				return printJSON(plan)
			}
			printPlan(term.New(os.Stdout), plan)
			return nil
		}
		o.Servers = splitList(*servers)
		r, err := onboard.Apply(o)
		if err != nil {
			return err
		}
		if *asJSON {
			return printJSON(r)
		}
		printImport(term.New(os.Stdout), r)
		return nil
	}
}

var skipReasons = map[string]string{
	"already_in_catalog":           "already in MCPScope",
	"vendor_managed":               "each agent signs in to it by itself",
	"inline_secrets":               "its settings hold a key",
	"missing_command":              "it has no command",
	"invalid_or_nonportable_paths": "it uses a path that only works on another computer",
	"conflicting_credentials":      "your agents use different keys for it",
}

func printPlan(p *term.Printer, plan *onboard.Plan) {
	rows, ready := [][]string{}, 0
	for _, c := range plan.Candidates {
		kind := "remote"
		if c.Transport == "stdio" {
			kind = "local"
		}
		note := p.Green("ready")
		switch {
		case c.VaultImportable:
			note = p.Yellow("has a key: needs --vault-headers")
		case !c.Importable:
			note = p.Dim("skipped: " + skipReasons[c.SkipReason])
		default:
			ready++
		}
		var agents []string
		for _, s := range c.Sources {
			agents = append(agents, agentName(s.Vendor))
		}
		rows = append(rows, []string{c.ID, kind, join(agents), note})
	}
	p.Printf("Found %s in the global settings of your agents.\n", count(len(plan.Candidates), "server", "servers"))
	p.Table("  ", rows)
	for _, w := range plan.Warnings {
		p.Printf("%s %s\n", p.Yellow("warn"), w)
	}
	if ready > 0 {
		p.Printf("Import %s with: mcpscope onboard --apply --plan-sha %s\n", count(ready, "server", "servers"), plan.PlanSHA256)
	}
}

func printImport(p *term.Printer, r *onboard.ApplyResult) {
	verb := "Imported"
	if r.DryRun {
		verb = "Would import"
	}
	p.Printf("%s %s.\n", verb, count(len(r.ImportedServers), "server", "servers"))
	for _, row := range []struct {
		label string
		names []string
	}{
		{"imported", r.ImportedServers}, {"key in the vault", r.VaultedServers},
		{"skipped", r.SkippedServers}, {"removed from", r.PrunedGlobal},
	} {
		if len(row.names) > 0 {
			p.Printf("  %s: %s\n", row.label, join(row.names))
		}
	}
	for _, w := range r.Warnings {
		p.Printf("%s %s\n", p.Yellow("warn"), w)
	}
	if r.BackupID != "" {
		p.Printf("Next, connect a repository: mcpscope adopt <folder>\nUndo the import with: mcpscope restore %s\n", r.BackupID)
	}
}
