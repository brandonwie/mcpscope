package main

import (
	"errors"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/brandonwie/mcpscope/internal/manifest"
	"github.com/brandonwie/mcpscope/internal/migrate"
	"github.com/brandonwie/mcpscope/internal/onboard"
	"github.com/brandonwie/mcpscope/internal/renderer"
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
type oldManifest struct {
	backup, file, earlier string
	notes                 []string // where servers of the owner are: see migrate.StartOver
}

func (o oldManifest) print() {
	sayNotes(o.notes)
	if o.backup != "" {
		say("Bring the old one back with: mcpscope restore %s\n", o.backup)
	}
	if o.earlier != "" {
		say("An earlier start over kept a damaged settings file at %s. Check it for changes you need.\n", tilde(o.earlier))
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
			old.earlier = manifest.DamagedCopy(path)
			return save()
		case errors.Is(loadErr, manifest.ErrNewer): // also with force: they are not damaged, and no backup could keep them
			return loadErr
		case !force && loadErr != nil:
			return fmt.Errorf("there is already a manifest, but MCPScope cannot read it. Repair it, or start over with --force, which keeps the old file: %w", loadErr)
		case !force:
			return fmt.Errorf("there is already a manifest at %s, with %s and %s. Add to it with mcpscope onboard or mcpscope adopt <folder>",
				tilde(path), count(len(now.Repos), "repository", "repositories"), count(len(now.Servers), "server", "servers"))
		case loadErr != nil: // a restore could not read it either
			old.file, err = replaceDamaged(path, save)
			return err
		}
		old.backup, old.notes, err = migrate.StartOver(manifest.DefaultStateDir(), path, m)
		return err
	})
	if err == nil {
		tellServiceAfter(path, manifest.DefaultStateDir(), old.backup)
	}
	return old, err
}

// replaceDamaged saves new settings in the place of a file that nobody can read, and returns the other name that this one
// has then. It gets that name first, so that there are settings at each moment.
func replaceDamaged(path string, save func() error) (kept string, err error) {
	kept = freePath(path + time.Now().Format(".20060102-150405"))
	real, err := filepath.EvalSymlinks(path)
	if err == nil {
		err = os.Link(real, kept)
	}
	if err != nil { // a link can also lead to a file on another disk
		text, err := os.ReadFile(path)
		if err != nil {
			return "", err
		}
		if err := renderer.NewFile(kept, text, 0o600); err != nil {
			return "", err
		}
	}
	if err := save(); err != nil {
		return "", errors.Join(err, os.Remove(kept))
	}
	return kept, nil
}

// freePath returns path, or the first of path-2, path-3 and so on that nothing has yet. Without that, the
// second start over in one second would replace the file that the first one kept.
func freePath(path string) string {
	free := path
	for n := 2; ; n++ {
		if _, err := os.Lstat(free); err != nil {
			return free
		}
		free = fmt.Sprintf("%s-%d", path, n)
	}
}

func setupInit(fs *flag.FlagSet) action {
	path := manifestFlag(fs)
	force := fs.Bool("force", false, "start over with a backup, or a dated copy if the manifest is damaged")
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
		sayLeftFolders(m)
		say("Next, import the servers that your agents already have: mcpscope onboard\nOr connect a repository: mcpscope adopt <folder>\n")
		return nil
	}
}

func setupImportB3(fs *flag.FlagSet) action {
	path := manifestFlag(fs)
	catalogOnly := fs.Bool("catalog-only", false, "import the servers and leave out the repositories")
	force := fs.Bool("force", false, "replace the manifest after a backup, or a dated copy if it is damaged")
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
				"skipped": append([]string{}, skipped...), "backup_id": old.backup, "kept_file": old.file, "notes": append([]string{}, old.notes...),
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
	dry := fs.Bool("dry-run", false, "show what would happen, and change nothing")
	asJSON := jsonFlag(fs)
	return func([]string) error {
		r, err := migrate.MigrateHome(*path, *dry)
		if err != nil {
			return err
		}
		if !*dry && !r.AlreadyMigrated {
			tellServiceAfter(*path, manifest.DefaultStateDir(), r.BackupID)
		}
		old := leftOut(*path)
		if old != "" {
			r.Skipped = append(r.Skipped, old)
		}
		if *asJSON {
			return printJSON(r)
		}
		what := fmt.Sprintf("%s to %s. Cleanup in repositories: %s", count(len(r.MigratedFiles), "file", "files"), tilde(r.HomeDir),
			count(len(r.CleanedLegacyStubs), "old file", "old files"))
		switch {
		case r.AlreadyMigrated && old != "":
			say("Nothing moved, because there are newer settings in %s.\n", tilde(r.HomeDir))
		case r.AlreadyMigrated:
			say("There is nothing to move. Everything is in %s.\n", tilde(r.HomeDir))
		case r.DryRun:
			say("Would copy or write %s. Do it with: mcpscope migrate-home\n", what)
		default:
			say("Moved to the new layout. Copied or wrote %s. To restore those repository files: mcpscope restore %s\n", what, r.BackupID)
		}
		for _, path := range r.Skipped {
			say("  left alone: %s\n", tilde(path))
		}
		return nil
	}
}

// leftOut returns the settings of version 0.2 when nothing proves that they moved, and there are new ones
// already. It can still be that they did, so the text gives no advice: these new ones are in use.
func leftOut(path string) string {
	old := manifest.LegacyManifestPath()
	_, oldErr := os.Stat(old)
	_, newErr := os.Stat(path)
	if oldErr != nil || newErr != nil || filepath.Clean(path) != filepath.Join(manifest.DefaultHomeDir(), "manifest.json") || migrate.OldSettingsMoved(manifest.DefaultStateDir()) {
		return ""
	}
	return old
}

func setupOnboard(fs *flag.FlagSet) action {
	var o onboard.ApplyOptions
	fs.StringVar(&o.ManifestPath, "manifest", manifest.DefaultManifestPath(), "manifest `file`")
	fs.StringVar(&o.StateDir, "state-dir", manifest.DefaultStateDir(), "state `folder`")
	fs.StringVar(&o.PlanSHA, "plan-sha", "", "stop if the plan is not the one with this `hash`")
	fs.BoolVar(&o.VaultHeaders, "vault-headers", false, "also import servers with a key, and copy the key to the encrypted vault")
	fs.BoolVar(&o.PruneGlobal, "prune-global", false, "take the remote servers that MCPScope has out of the global settings of Claude Code, Codex and Antigravity")
	fs.BoolVar(&o.DryRun, "dry-run", false, "show the result of --apply, and change nothing")
	servers := fs.String("servers", "", "import only these `servers`, separated by commas")
	apply := fs.Bool("apply", false, "import the servers")
	asJSON := jsonFlag(fs)
	return func([]string) error {
		if err := checkOldHome(o.ManifestPath); err != nil {
			return err
		}
		o.Servers = splitList(*servers)
		if !*apply && !o.DryRun {
			plan, err := onboard.Scan(o.Options)
			if err != nil {
				return err
			}
			if *asJSON {
				return printJSON(plan)
			}
			printPlan(term.New(os.Stdout), plan, o)
			sayUnfinished(o.StateDir, o.ManifestPath, "")
			return nil
		}
		r, err := onboard.Apply(o)
		if err != nil {
			return err
		}
		if *asJSON {
			return printJSON(r)
		}
		printImport(term.New(os.Stdout), r, o)
		return nil
	}
}

// pathOption keeps a copied command on the same files, even in another folder.
func pathOption(flag, path, usual string) string {
	if path == "" || path == usual {
		return ""
	}
	if full, err := filepath.Abs(path); err == nil {
		path = full
	}
	return " " + flag + " " + shellPath(path)
}

func stateOption(dir string) string {
	return pathOption("--state-dir", dir, manifest.DefaultStateDir())
}

func importPaths(o onboard.ApplyOptions) string {
	return pathOption("--manifest", o.ManifestPath, manifest.DefaultManifestPath()) + stateOption(o.StateDir)
}

// printPlan ends with the command for the import that the flags ask for.
func printPlan(p *term.Printer, plan *onboard.Plan, o onboard.ApplyOptions) {
	rows, ready := [][]string{}, 0
	for _, c := range plan.Candidates {
		kind := "remote"
		if c.Transport == "stdio" {
			kind = "local"
		}
		note := p.Dim(c.Reason)
		switch {
		case c.VaultImportable:
			note = p.Yellow(c.Reason)
		case c.Importable:
			note = p.Green(c.Reason)
		}
		if (c.Importable || o.VaultHeaders && c.VaultImportable) && (len(o.Servers) == 0 || slices.Contains(o.Servers, c.ID)) {
			ready++
		}
		var agents []string
		for _, s := range c.Sources {
			agents = append(agents, agentName(s.Vendor))
		}
		rows = append(rows, []string{c.FinalName, kind, join(agents), note})
	}
	p.Printf("Found %s in the global settings of your agents.\n", count(len(plan.Candidates), "server", "servers"))
	p.Table("  ", rows)
	for _, w := range plan.Warnings {
		p.Printf("%s\n", p.Yellow(w))
	}
	if ready == 0 {
		return
	}
	chosen := ""
	if len(o.Servers) > 0 {
		chosen += " --servers " + shellPath(strings.Join(o.Servers, ","))
	}
	if o.VaultHeaders {
		chosen += " --vault-headers"
	}
	if o.PruneGlobal {
		chosen += " --prune-global"
	}
	p.Printf("Import %s with: mcpscope onboard --apply --plan-sha %s%s\n", count(ready, "server", "servers"), plan.PlanSHA256, chosen+importPaths(o))
}

func printImport(p *term.Printer, r *onboard.ApplyResult, o onboard.ApplyOptions) {
	verb := "Imported"
	if r.DryRun {
		verb = "Preview only. No files changed. Would import"
	}
	p.Printf("%s %s.\n", verb, count(len(r.ImportedServers), "server", "servers"))
	for _, row := range []struct {
		label string
		names []string
	}{
		{"imported", r.ImportedServers}, {"key in the vault", r.VaultedServers},
		{"skipped for import", r.SkippedServers},
	} {
		if len(row.names) > 0 {
			p.Printf("  %s: %s\n", row.label, join(row.names))
		}
	}
	removal := "removed"
	if r.DryRun {
		removal = "would remove"
	}
	for _, file := range r.PrunedGlobal {
		p.Printf("  %s from %s: %s\n", removal, tilde(file), join(r.PrunedServers[file]))
	}
	for _, w := range r.Warnings {
		p.Printf("%s\n", p.Yellow(w))
	}
	if r.BackupID != "" {
		p.Printf("Next, connect a repository: mcpscope adopt <folder>%s\nUndo the import with: mcpscope restore %s%s\n", importPaths(o), r.BackupID, stateOption(o.StateDir))
	}
}
