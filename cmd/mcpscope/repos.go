package main

import (
	"errors"
	"flag"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"github.com/brandonwie/mcpscope/internal/audit"
	"github.com/brandonwie/mcpscope/internal/manifest"
	"github.com/brandonwie/mcpscope/internal/migrate"
	"github.com/brandonwie/mcpscope/internal/renderer"
	"github.com/brandonwie/mcpscope/internal/scanner"
	"github.com/brandonwie/mcpscope/internal/term"
	"github.com/brandonwie/mcpscope/internal/words"
)

func unknownServer(m *manifest.Manifest, name string) error {
	names := slices.Sorted(maps.Keys(m.Servers))
	if near := didYouMean(name, names); near != "" {
		return fmt.Errorf("MCPScope has no server named %q%s", name, near)
	}
	if len(names) == 0 {
		return fmt.Errorf("MCPScope has no server named %q. Import the servers of your agents with: mcpscope onboard", name)
	}
	return fmt.Errorf("MCPScope has no server named %q. It has: %s", name, join(names))
}

func setupAdopt(fs *flag.FlagSet) action {
	var o migrate.AdoptOptions
	fs.StringVar(&o.ManifestPath, "manifest", manifest.DefaultManifestPath(), "manifest `file`")
	fs.StringVar(&o.StateDir, "state-dir", manifest.DefaultStateDir(), "state `folder`, which holds the backups")
	fs.StringVar(&o.Slug, "slug", "", "`name` of the repository in MCPScope (default: the folder name)")
	vendors := vendorsFlag(fs)
	servers := fs.String("servers", "", "also turn on these `servers`, separated by commas")
	fs.BoolVar(&o.ClaudeLocalFallback, "claude-local-fallback", false, "when Git shares or shows .mcp.json, use your own Claude Code settings instead")
	fs.BoolVar(&o.NoClaudeLocalFallback, "no-claude-local-fallback", false, "take --claude-local-fallback back, and use .mcp.json again")
	fs.StringVar(&o.FromConfig, "from-config", "", "take the servers from this `file` only")
	fs.StringVar(&o.PlanSHA256, "plan-sha", "", "stop if the files changed since the audit with this `hash`")
	fs.BoolVar(&o.TakeoverForeign, "takeover-foreign", false, "replace the entries of the servers that MCPScope takes over; the backup keeps them")
	fs.BoolVar(&o.PruneGlobal, "prune-global", false, "remove the remote servers of this repository from the global settings of your agents")
	fs.BoolVar(&o.ShadowOnly, "shadow", false, "connect it read only: show its servers, and never write to it")
	confirm := fs.String("confirm", "", "accept these `effects`: worktree gives it separate switches, untrack stops file updates, prune removes global entries")
	fs.BoolVar(&o.DryRun, "dry-run", false, "show what would happen, and change nothing")
	asJSON := jsonFlag(fs)
	return func(args []string) (err error) {
		if o.RepoPath, err = repoFolder(args[0]); err != nil {
			return err
		}
		o.Servers, o.Confirm = splitList(*servers), splitList(*confirm)
		fs.Visit(func(f *flag.Flag) { // scripts for version 0.3 pass --claude-local-fallback=false
			o.NoClaudeLocalFallback = o.NoClaudeLocalFallback || f.Name == "claude-local-fallback" && !o.ClaudeLocalFallback
		})
		if o.Vendors, err = agentsOf(*vendors); err != nil {
			return err
		}
		before, err := checkAdoption(o)
		if err != nil {
			return err
		}
		rep, err := migrate.Adopt(o)
		if err == nil && !o.DryRun {
			tellServiceAfter(o.ManifestPath, o.StateDir, rep.BackupID)
		}
		if *asJSON && rep != nil {
			_ = printJSON(rep)
		}
		if err != nil || *asJSON {
			return adoptError(err, o, rep, before)
		}
		err = printAdoption(term.New(os.Stdout), o, rep, before)
		if after, _ := loadManifest(o.ManifestPath); after != nil && !o.DryRun {
			sayStopped(after, rep.Slug)
		}
		return err
	}
}

// checkAdoption finds what a person typed wrong, and returns the settings before the change.
func checkAdoption(o migrate.AdoptOptions) (before *manifest.Manifest, err error) {
	if o.ClaudeLocalFallback && o.NoClaudeLocalFallback {
		return nil, usagef("--claude-local-fallback and --no-claude-local-fallback are opposites. Use one of them")
	}
	if err := checkOldHome(o.ManifestPath); err != nil {
		return nil, err
	}
	if before, err = loadOrNew(o.ManifestPath); err != nil {
		return nil, err
	}
	for _, name := range o.Servers {
		if _, ok := before.Servers[name]; !ok {
			return nil, unknownServer(before, name)
		}
	}
	return before, checkHome(o.RepoPath)
}

// adoptError adds the command that helps where the package cannot know it.
func adoptError(err error, o migrate.AdoptOptions, rep *migrate.AdoptReport, before *manifest.Manifest) error {
	switch {
	case errors.Is(err, migrate.ErrPlanChanged):
		return fmt.Errorf("the config files changed since the audit. Look at them again with: mcpscope audit %s", shellPath(o.RepoPath))
	case errors.Is(err, migrate.ErrNeedsConfirmation) && rep.UsePath != "" && len(before.Repos[connectedAt(before, rep.UsePath)].Vendors) == 0:
		return wholeInstead(err, rep.UsePath)
	}
	return err
}

// wholeInstead ends the question about a linked worktree with the better way.
func wholeInstead(question error, main string) error {
	return fmt.Errorf("%w\nTo connect the whole repository instead: mcpscope adopt %s", question, shellPath(main))
}

// printAdoption names all servers of the repository, and not only those that this run took over:
// a repository that was connected before already has some.
func printAdoption(p *term.Printer, o migrate.AdoptOptions, rep *migrate.AdoptReport, before *manifest.Manifest) error {
	servers := "through MCPScope"
	if o.ShadowOnly {
		servers = "servers"
	}
	switch {
	case o.DryRun:
		p.Printf("This is what connecting %s would do. Nothing was changed.\n  name: %s\n", tilde(rep.RepoPath), rep.Slug)
	case o.ShadowOnly:
		p.Printf("Connected %s read only. MCPScope shows its servers and never writes to it.\n", rep.Slug)
	default:
		p.Printf("Connected %s.\n", rep.Slug)
	}
	if o.Slug == "" {
		sayName(before, rep.Slug, rep.RepoPath)
	}
	for _, row := range []struct {
		label string
		names []string
	}{
		{servers, rep.ServersOn},
		{"left as they are", except(rep.PreservedDirect, rep.SkippedSecretServers)},
		{"left as they are, because they hold a key", rep.SkippedSecretServers},
		{"removed from your global settings", prunedNames(rep.PrunedGlobal)},
	} {
		if len(row.names) > 0 { // the app looks for the words of the report, so they change only here
			p.Printf("  %s: %s\n", row.label, strings.ReplaceAll(join(row.names), "(catalog URL mismatch)", "(MCPScope has another address for it)"))
		}
	}
	for _, f := range rep.SkippedAgents {
		p.Printf("  not for %s: %s: %s\n", agentName(f.Agent), tilde(f.Path), f.Reason)
	}
	for _, note := range rep.Notes {
		p.Printf("  note: %s\n", note)
	}
	if len(rep.LeftFiles) > 0 {
		if o.DryRun {
			p.Printf("For the agents that leave, not everything would be as it was before MCPScope:\n")
		} else {
			p.Printf(notAsBefore)
		}
		sayLeft(rep.LeftFiles)
	}
	switch {
	case o.DryRun:
		return printPlannedFiles(p, o, rep)
	case o.ShadowOnly:
	case len(rep.ServersOn) == 0:
		p.Printf("No server goes through MCPScope yet. Turn one on with: mcpscope on <server> --repo %s\n", rep.Slug)
	default:
		p.Printf("New agent sessions use it.\n")
		sayTrust(rep.Slug, rep.CodexTrust)
	}
	if rep.BackupID != "" {
		p.Printf("Undo with: mcpscope restore %s%s\n", rep.BackupID, stateOption(o.StateDir))
	}
	return nil
}

const notAsBefore = "For the agents that left, not everything is as it was before MCPScope:\n"

var numbered = regexp.MustCompile(`^(.+)-[0-9]+$`)

// sayName tells a person about a name that they did not expect: another folder has the name that
// a new one would get.
func sayName(before *manifest.Manifest, slug, dir string) {
	if _, known := before.Repos[slug]; known || strings.EqualFold(slug, filepath.Base(dir)) {
		return
	}
	if parts := numbered.FindStringSubmatch(slug); parts != nil {
		if other, taken := before.Repos[parts[1]]; taken {
			say("  its name is %s, because %s has the other one. Choose another name with --slug\n", slug, tilde(other.Path))
		}
	}
}

// prunedNames turns "<file>:<server>" of a report into words. "#project" stands for the entry
// that Claude Code has for one folder.
func prunedNames(labels []string) (names []string) {
	for _, label := range labels {
		i := strings.LastIndex(label, ":")
		file, own := strings.CutSuffix(label[:max(i, 0)], "#project")
		name := label[i+1:] + " from " + tilde(file)
		if own {
			name += " for this folder"
		}
		names = append(names, name)
	}
	return names
}

// printPlannedFiles ends the text of a dry run: the files by folder, because every worktree gets
// its own, and what the person has to accept. A real run asks for that before it starts.
func printPlannedFiles(p *term.Printer, o migrate.AdoptOptions, rep *migrate.AdoptReport) error {
	plan, err := migrate.PlannedFiles(o)
	if err != nil {
		return err
	}
	folders := append([]string{rep.RepoPath}, renderer.LinkedWorktrees(rep.RepoPath)...)
	files := map[string][]string{} // "" is outside of them, in the settings of an agent
	for _, a := range plan.Actions {
		if a.Status != "would_update" {
			continue
		}
		best, name := "", tilde(a.Path)
		for _, dir := range folders { // a worktree can be inside the main folder
			if rel, below := strings.CutPrefix(a.Path, dir+string(filepath.Separator)); below && len(dir) > len(best) {
				best, name = dir, rel
			}
		}
		files[best] = append(files[best], name)
	}
	for _, dir := range folders {
		if len(files[dir]) > 0 {
			p.Printf("  writes in %s: %s\n", tilde(dir), join(files[dir]))
		}
	}
	if len(files[""]) > 0 {
		p.Printf("  writes %s\n", join(files[""]))
	}
	if len(files) == 0 && !o.ShadowOnly {
		p.Printf("  no config file has to change\n")
	}
	for _, r := range rep.Risks {
		p.Printf("  %s %s Accept it with: --confirm %s\n", p.Yellow("careful:"), r.Message, r.Code)
	}
	return nil
}

// newRepo is one run of add-repo: what it learned from its flags, and then what it did.
type newRepo struct {
	dir, slug, agents, fromConfig string
	servers, confirm              []string
	render                        bool
	chosen                        []string // the flags again, for the commands that it prints

	before, after    *manifest.Manifest
	source           *scanner.DiscoveredConfig
	backup           string
	trust            string // whether Codex uses its config files, in the words of audit.CodexTrust.Of
	empty            string // the file of fromConfig when it has no servers
	imported, secret []string
	partial          []string           // servers with variables or headers that it cannot copy
	different        []string           // servers that MCPScope has too, with another address or command
	unusable         []string           // servers whose name or address MCPScope does not take
	left             []migrate.FileNote // files that MCPScope could not clean, of agents that left
	notes            []string           // sentences about settings that the import does not copy
}

func setupAddRepo(fs *flag.FlagSet) action {
	path := manifestFlag(fs)
	slug := fs.String("slug", "", "`name` of the repository in MCPScope (default: the folder name)")
	vendors := vendorsFlag(fs)
	servers := fs.String("servers", "", "turn on these `servers`, separated by commas")
	fromConfig := fs.String("from-config", "", "also import the servers of this MCP config `file`")
	noRender := fs.Bool("no-render", false, "change only the manifest, and write no config files; a running service still writes those of a new repository")
	confirm := fs.String("confirm", "", "accept the `effect` that the command warns about: worktree")
	asJSON := jsonFlag(fs)
	return func(args []string) error {
		dir, err := repoFolder(args[0])
		if err != nil {
			return err
		}
		r := newRepo{
			dir: dir, slug: *slug, agents: *vendors, fromConfig: strings.TrimSpace(*fromConfig),
			servers: splitList(*servers), confirm: splitList(*confirm),
			render: !*noRender, imported: []string{}, secret: []string{}, partial: []string{}, different: []string{}, unusable: []string{}, notes: []string{},
		}
		rendered, err := r.add(*path)
		if *asJSON && (err == nil || rendered != nil) {
			if e := printJSON(map[string]any{
				"slug": r.slug, "path": manifest.ContractHome(dir), "imported_servers": r.imported,
				"skipped_secret_servers": r.secret, "skipped_incomplete_servers": r.partial, "render": rendered,
				"skipped_different_servers": r.different, "skipped_unusable_servers": r.unusable, "notes": r.notes, "backup_id": r.backup,
				"codex_trust": r.trust,
			}); err == nil {
				err = e
			}
		}
		if err != nil || *asJSON {
			return err
		}
		say("Connected %s (%s).\n", r.slug, tilde(dir))
		if *slug == "" {
			sayName(r.before, r.slug, dir)
		}
		r.print()
		sayStopped(r.after, r.slug)
		return nil
	}
}

// print says what became of each server, and what is still to do, in the words of adopt.
func (r *newRepo) print() {
	var served, reasons []string
	servers := r.after.Repos[r.slug].Servers
	for _, name := range slices.Sorted(maps.Keys(servers)) {
		reason := notServed(r.after, r.slug, name)
		switch {
		case reason == nil && servers[name].Enabled:
			served = append(served, name)
		case reason != nil && slices.Contains(r.servers, name): // `on` refuses that, but a script of 0.3 can have it here
			reasons = append(reasons, reason.Error())
		}
	}
	if r.empty != "" {
		say("  %s has no servers\n", r.empty)
	}
	for _, row := range []struct {
		label string
		names []string
	}{
		{"through MCPScope", served},
		{"new servers in MCPScope", r.imported},
		{"left out, because their settings hold a key", r.secret},
		{"left out, because they need variables or headers that this command does not copy", r.partial},
		{"left out, because MCPScope has another address or command for it", r.different},
		{"left out, because MCPScope cannot use its name or address", r.unusable},
	} {
		if len(row.names) > 0 {
			say("  %s: %s\n", row.label, join(row.names))
		}
	}
	for _, reason := range reasons {
		say("  %s.\n", reason)
	}
	sayNotes(r.notes)
	if len(r.left) > 0 {
		say(notAsBefore)
		sayLeft(r.left)
	}
	switch {
	case !r.render:
		say("This command wrote no config files. A running service may write them shortly. To write them now: mcpscope render --repo %s\n", r.slug)
	case len(served) == 0:
		say("No server goes through MCPScope yet. Turn one on with: mcpscope on <server> --repo %s\n", r.slug)
	default:
		say("New agent sessions use it.\n")
		sayTrust(r.slug, r.trust)
	}
	say("Undo with: mcpscope restore %s\n", r.backup)
}

// add saves the repository and writes its config files, both or nothing. The report is not nil
// after an error when the renderer refused, so that the caller can show why.
func (r *newRepo) add(path string) (rendered *renderer.Report, err error) {
	stateDir := manifest.DefaultStateDir()
	err = manifest.WithLock(path, func() error {
		if err := checkOldHome(path); err != nil {
			return err
		}
		m, err := loadOrNew(path)
		if err != nil {
			return err
		}
		if r.before, err = loadOrNew(path); err != nil { // apply works on the maps of m
			return err
		}
		// adopt reads no config file from outside of the repository, so it does not know the servers that only this import has.
		known := slices.DeleteFunc(slices.Clone(r.servers), func(name string) bool { _, ok := m.Servers[name]; return !ok })
		r.chosen = migrate.Chosen(r.confirm, r.slug, splitList(r.agents), known, "")
		if err := r.apply(m); err != nil {
			return err
		}
		if err := r.losesNothing(path, m); err != nil {
			return err
		}
		var agents []string // those that it has, and those that leave
		if r.render {
			agents = append(slices.Clone(m.Repos[r.slug].Vendors), r.before.Repos[r.slug].Vendors...)
			pre, err := renderer.Render(m, renderer.Options{RepoFilter: r.slug, DryRun: true, Chosen: r.chosen})
			if err != nil {
				return err
			}
			pre.Actions = append(pre.Actions, renderer.CodexClashes(r.before, m, r.slug, renderer.Options{})...)
			if err := pre.RefusedError(); err != nil {
				rendered, pre.Refused = pre, true
				return err
			}
		}
		r.after = m
		gone, err := migrate.GoneSinceStop(stateDir, path, r.dir)
		if err != nil {
			return err
		}
		r.notes = append(r.notes, gone...)
		var theirs []string
		r.backup, theirs, err = migrate.SaveRepo(stateDir, path, m, r.slug, agents, func(opts renderer.Options) (err error) {
			if rendered, err = r.write(m, opts); err == nil && rendered.Refused { // somebody changed a file just now
				err = rendered.RefusedError()
			}
			return err
		})
		if err != nil {
			rendered = nil // the files are as they were
		} else if rendered != nil {
			r.notes = append(append(r.notes, rendered.News()...), theirs...)
		}
		return err
	})
	if err == nil {
		tellServiceAfter(path, stateDir, r.backup)
	}
	return rendered, err
}

// losesNothing refuses to connect a folder whose agents would lose servers: its files lead to MCPScope
// already, because somebody moved it or did not clean it. Only adopt starts with these servers.
func (r *newRepo) losesNothing(path string, m *manifest.Manifest) error {
	has, err := migrate.CheckAddRepo(path, r.dir, m, m.Repos[r.slug], r.source)
	if _, known := r.before.Repos[r.slug]; err != nil || known {
		return err
	}
	lost := slices.DeleteFunc(has, func(name string) bool { return m.Repos[r.slug].Servers[name].Enabled })
	if len(lost) == 0 {
		return nil
	}
	keeps := []string{"mcpscope adopt", shellPath(r.dir)}
	for _, flag := range r.chosen {
		if !strings.HasPrefix(flag, "--servers ") { // adopt starts with all of them
			keeps = append(keeps, flag)
		}
	}
	return fmt.Errorf("the config files of this folder already have servers of MCPScope, and its agents would lose these: %s. Keep them with: %s", join(lost), strings.Join(keeps, " "))
}

// write brings the config files up to date. An agent that left loses the entries of MCPScope.
func (r *newRepo) write(m *manifest.Manifest, opts renderer.Options) (*renderer.Report, error) {
	opts.RepoFilter, opts.EnsureExclude, opts.Chosen = r.slug, true, r.chosen
	rendered, err := renderer.Render(m, opts)
	leaving := except(r.before.Repos[r.slug].Vendors, m.Repos[r.slug].Vendors)
	if err != nil || len(leaving) == 0 {
		return rendered, err
	}
	cleaned, lost, err := migrate.CleanAgents(m, r.slug, leaving, opts)
	if cleaned != nil {
		rendered.Actions = append(rendered.Actions, cleaned.Actions...)
		r.left, r.notes = migrate.LeftFiles(cleaned), append(r.notes, lost...)
	}
	return rendered, err
}

// check returns the folder with its name. It takes only what this command can connect.
func (r *newRepo) check(m *manifest.Manifest) (f migrate.Folder, err error) {
	if err := checkHome(r.dir); err != nil {
		return f, err
	}
	f, err = migrate.CheckFolder(m, manifest.DefaultStateDir(), r.dir, r.slug, false)
	here := shellPath(r.dir)
	switch {
	case errors.Is(err, migrate.ErrWrongFolder) && strings.HasSuffix(err.Error(), "--shadow"): // that is not a flag of this command
		return f, fmt.Errorf("%w: mcpscope adopt %s --shadow", err, here)
	case err != nil:
		return f, err
	case f.Keeper != "": // only adopt hands its switches and its files over
		return f, fmt.Errorf("%s is a worktree of %s, and MCPScope already keeps its config files up to date. To give it switches of its own: mcpscope adopt %s --confirm worktree", filepath.Base(r.dir), f.Keeper, here)
	case f.Known && len(m.Repos[f.Name].Vendors) == 0:
		return f, fmt.Errorf("%s is connected read only. To let MCPScope write its config files, with a backup of the old ones: mcpscope adopt %s", f.Name, here)
	}
	if err := f.Confirm(r.confirm); err != nil {
		return f, wholeInstead(err, f.Use)
	}
	return f, nil
}

// apply changes only what a flag names when the repository is connected already.
func (r *newRepo) apply(m *manifest.Manifest) error {
	f, err := r.check(m)
	if err != nil {
		return err
	}
	if r.slug = f.Name; f.Note != "" {
		r.notes = append(r.notes, f.Note)
	}
	repo := m.Repos[r.slug]
	if repo.Vendors, err = chosenAgents(r.agents, repo.Vendors); err != nil {
		return err
	}
	if !f.Known {
		repo.Path = manifest.ContractHome(r.dir)
	}
	if f.Alone { // nothing outside of it changes
		repo.Worktrees = "none"
	} else if repo.Worktrees == "" {
		repo.Worktrees = "auto"
	}
	if repo.Servers == nil {
		repo.Servers = map[string]manifest.ServerToggle{}
	}
	if r.fromConfig != "" {
		if err := r.importServers(m, repo); err != nil {
			return err
		}
	}
	for _, name := range r.servers {
		if _, ok := m.Servers[name]; !ok {
			return unknownServer(m, name)
		}
		turnOn(repo, name)
	}
	m.Repos[r.slug], r.trust = repo, audit.LoadCodexTrust().Of(repo)
	m.ApplyRepoDefaults(r.slug)
	return nil
}

// turnOn keeps how the agents of a repository get a server.
func turnOn(repo manifest.RepoConfig, server string) {
	toggle := repo.Servers[server]
	toggle.Enabled, toggle.Inherited = true, false
	repo.Servers[server] = toggle
}

// importServers turns on the servers of a config file. New ones come into the list of MCPScope.
func (r *newRepo) importServers(m *manifest.Manifest, repo manifest.RepoConfig) error {
	file, err := manifest.ExpandHome(r.fromConfig)
	if err != nil {
		return err
	}
	if file, err = filepath.Abs(file); err != nil {
		return err
	}
	cfg, err := scanner.InspectConfigFile(r.dir, file, configFormat(file))
	if err != nil {
		return fmt.Errorf("read %s: %w", tilde(file), err)
	}
	if cfg.ParseError != "" {
		return fmt.Errorf("cannot read the servers of %s: %s", tilde(file), cfg.ParseError)
	}
	r.source = cfg
	if len(cfg.Servers) == 0 {
		r.empty = tilde(file)
	}
	for _, s := range cfg.Servers {
		known, exists := m.Servers[s.Name]
		switch {
		case s.Disabled && known.DefaultFor(repo):
			// A disabled import overrides inheritance, but not a repository choice.
			if toggle, listed := repo.Servers[s.Name]; !listed || toggle.Inherited {
				repo.Servers[s.Name] = manifest.ServerToggle{}
			}
			effect := "so it stays off for this repository"
			if repo.Servers[s.Name].Enabled || slices.Contains(r.servers, s.Name) {
				effect = "but the repository switch is on"
			}
			r.notes = append(r.notes, fmt.Sprintf("%s is turned off in %s, %s.", s.Name, tilde(file), effect))
		case s.AlreadyBrokered:
		case s.Disabled:
			r.notes = append(r.notes, fmt.Sprintf("%s is turned off in %s, so it was left out.", s.Name, tilde(file)))
		case s.HasInlineSecrets:
			r.secret = append(r.secret, s.Name)
		case exists && !sameServer(known, catalogEntry(s)):
			r.different = append(r.different, s.Name)
		case exists:
			turnOn(repo, s.Name)
		case len(s.EnvKeys)+len(s.HeaderKeys) > 0 || s.OwnAccess == scanner.OwnReference: // the scanner tells only their names
			r.partial = append(r.partial, s.Name)
		case !addServer(m, s):
			r.unusable = append(r.unusable, s.Name)
		default:
			r.imported = append(r.imported, s.Name)
			turnOn(repo, s.Name)
			if len(s.Options) > 0 {
				r.notes = append(r.notes, words.LostSettings(s.Name, file, s.Options))
			}
		}
	}
	return nil
}

// sameServer reports whether two entries with the same name lead to the same server.
func sameServer(a, b manifest.ServerConfig) bool {
	if a.Transport != "http" || b.Transport != "http" {
		return a.Transport == b.Transport && a.Command == b.Command && slices.Equal(a.Args, b.Args)
	}
	addressA, errA := manifest.CanonicalUpstreamURL(a.URL)
	addressB, errB := manifest.CanonicalUpstreamURL(b.URL)
	return errA == nil && errB == nil && addressA == addressB
}

// addServer puts a new server into the list of MCPScope, unless its name or address cannot be there.
func addServer(m *manifest.Manifest, s scanner.DiscoveredServer) bool {
	m.Servers[s.Name] = catalogEntry(s)
	if m.Validate() == nil {
		return true
	}
	delete(m.Servers, s.Name)
	return false
}

func catalogEntry(s scanner.DiscoveredServer) manifest.ServerConfig {
	srv := manifest.ServerConfig{Transport: s.Transport, AuthTier: s.SuggestedAuthTier}
	if s.Transport == "http" {
		srv.URL = s.URL
		if srv.UsesDaemonProxy() {
			srv.BrokerID = s.Name
		}
		return srv
	}
	srv.Command = manifest.ContractHome(s.Command)
	for _, a := range s.Args {
		srv.Args = append(srv.Args, manifest.ContractHome(a))
	}
	return srv
}

func configFormat(path string) string {
	base := filepath.Base(path)
	switch {
	case filepath.Ext(base) == ".toml":
		return "codex"
	case base == "opencode.json" || base == "opencode.jsonc":
		return "opencode"
	case base == "mcp_config.json":
		return "agy"
	case strings.Contains(path, ".cursor"):
		return "cursor"
	case strings.Contains(path, ".vscode"):
		return "vscode"
	default:
		return "claude"
	}
}
