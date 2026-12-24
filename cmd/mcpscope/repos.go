package main

import (
	"errors"
	"flag"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/brandonwie/mcpscope/internal/manifest"
	"github.com/brandonwie/mcpscope/internal/migrate"
	"github.com/brandonwie/mcpscope/internal/renderer"
	"github.com/brandonwie/mcpscope/internal/scanner"
	"github.com/brandonwie/mcpscope/internal/term"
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
	fs.BoolVar(&o.ClaudeLocalFallback, "claude-local-fallback", false, "when Git tracks .mcp.json, use your own Claude Code settings instead")
	fs.StringVar(&o.FromConfig, "from-config", "", "take the servers from this `file` only")
	fs.StringVar(&o.PlanSHA256, "plan-sha", "", "stop if the files changed since the audit with this `hash`")
	fs.BoolVar(&o.TakeoverForeign, "takeover-foreign", false, "replace config files that you or another tool wrote; the backup keeps them")
	fs.BoolVar(&o.PruneGlobal, "prune-global", false, "remove these servers from the global settings of your agents")
	fs.BoolVar(&o.ShadowOnly, "shadow", false, "connect it read only: show its servers, and never write to it")
	confirm := fs.String("confirm", "", "accept these `effects`: worktree, untrack, prune")
	fs.BoolVar(&o.DryRun, "dry-run", false, "show what would happen, and change nothing")
	asJSON := jsonFlag(fs)
	return func(args []string) (err error) {
		if o.RepoPath, err = repoFolder(args[0]); err != nil {
			return err
		}
		o.Servers, o.Confirm = splitList(*servers), splitList(*confirm)
		given := false
		fs.Visit(func(f *flag.Flag) { given = given || f.Name == "claude-local-fallback" })
		f, err := checkAdoption(&o, *vendors, given)
		if err != nil {
			return err
		}
		rep, err := migrate.Adopt(o)
		if err == nil && !o.DryRun {
			tellService(o.ManifestPath, o.StateDir)
		}
		if err == nil && o.DryRun {
			f.addRisk(rep)
		}
		if *asJSON && rep != nil {
			_ = printJSON(rep)
		}
		if err != nil || *asJSON {
			return adoptError(err, o, rep)
		}
		return printAdoption(term.New(os.Stdout), o, rep, f)
	}
}

// checkAdoption looks at the folder first, and fills in what a connected repository keeps when no
// flag changes it: its name, its agents and its Claude fallback.
func checkAdoption(o *migrate.AdoptOptions, agents string, fallbackGiven bool) (f folder, err error) {
	if err := checkOldHome(o.ManifestPath); err != nil {
		return f, err
	}
	m, err := loadOrNew(o.ManifestPath)
	if err != nil {
		return f, err
	}
	for _, name := range o.Servers {
		if _, ok := m.Servers[name]; !ok {
			return f, unknownServer(m, name)
		}
	}
	if f, err = checkFolder(m, o.RepoPath, o.Slug, o.ShadowOnly); err != nil {
		return f, err
	}
	if f.main != "" && !o.DryRun && !slices.Contains(o.Confirm, "worktree") {
		return f, f.worktreeError(m)
	}
	repo := m.Repos[f.name]
	o.Slug = f.name
	if !fallbackGiven {
		o.ClaudeLocalFallback = repo.ClaudeLocalFallback
	}
	o.Vendors, err = chosenAgents(agents, repo.Vendors)
	return f, err
}

// adoptError names the flags of this command for what is in the way.
func adoptError(err error, o migrate.AdoptOptions, rep *migrate.AdoptReport) error {
	dir := shellPath(o.RepoPath)
	if err != nil && rep != nil && rep.Render != nil && rep.Render.Refused { // and everything went back
		o.DryRun = true
		if m, e := connectedSettings(o, rep); e == nil {
			return fmt.Errorf("%w\nTo connect it read only instead: mcpscope adopt %s --shadow", refusal(nothingChanged, m, rep.Render.Actions), dir)
		}
	}
	switch {
	case err == migrate.ErrTakeoverRequired: // one with more to say is wrapped
		return fmt.Errorf("the repository has config files that MCPScope did not write. Use --takeover-foreign, which keeps a backup, or --shadow to connect it read only. See them with: mcpscope audit %s", dir)
	case errors.Is(err, migrate.ErrPlanChanged):
		return fmt.Errorf("the config files changed since the audit. Look at them again with: mcpscope audit %s", dir)
	case err != nil && strings.HasPrefix(err.Error(), "refused_tracked"):
		return errors.New("Git tracks .mcp.json, so MCPScope does not change it. Use --claude-local-fallback to put the servers into your own Claude Code settings, or --shadow to connect it read only")
	}
	return err
}

// printAdoption names all servers of the repository, and not only those that this run took over:
// a repository that was connected before already has some.
func printAdoption(p *term.Printer, o migrate.AdoptOptions, rep *migrate.AdoptReport, f folder) error {
	m, err := connectedSettings(o, rep)
	if err != nil {
		return err
	}
	repo := m.Repos[rep.Slug]
	var on []string
	for _, name := range slices.Sorted(maps.Keys(repo.Servers)) {
		if repo.Servers[name].Enabled && throughService(m.Servers[name]) {
			on = append(on, name)
		}
	}
	readOnly := len(repo.Vendors) == 0
	servers := "through MCPScope"
	if readOnly {
		servers = "servers"
	}
	switch {
	case o.DryRun:
		p.Printf("This is what connecting %s would do. Nothing was changed.\n  name: %s\n", tilde(rep.RepoPath), rep.Slug)
	case o.ShadowOnly:
		p.Printf("Connected %s read only. MCPScope shows its servers and never writes to it.\n", rep.Slug)
	case readOnly:
		p.Printf("Connected %s, but MCPScope writes no config file there, because Git tracks them all. Its agents get no server from MCPScope.\n", rep.Slug)
	default:
		p.Printf("Connected %s.\n", rep.Slug)
	}
	f.printName()
	for _, row := range []struct {
		label string
		names []string
	}{
		{servers, on},
		{"left as they are", rep.PreservedDirect},
		{"tracked by Git, so not changed", tildes(rep.TrackedSkipped)},
		{"removed from global settings", rep.PrunedGlobal},
	} {
		if len(row.names) > 0 {
			p.Printf("  %s: %s\n", row.label, join(row.names))
		}
	}
	switch {
	case o.DryRun:
		return printPlannedFiles(p, m, rep)
	case readOnly:
	case len(on) == 0:
		p.Printf("No server goes through MCPScope yet. Turn one on with: mcpscope on <server> --repo %s\n", rep.Slug)
	default:
		p.Printf("New agent sessions use it.\n")
	}
	if rep.BackupID != "" {
		p.Printf("Undo with: mcpscope restore %s\n", rep.BackupID)
	}
	return nil
}

// connectedSettings returns the settings with the repository in them. After a dry run it is not
// there, so this puts it into what it returns.
func connectedSettings(o migrate.AdoptOptions, rep *migrate.AdoptReport) (*manifest.Manifest, error) {
	m, err := loadOrNew(o.ManifestPath)
	if err != nil || !o.DryRun {
		return m, err
	}
	repo := m.Repos[rep.Slug]
	repo.Path, repo.Vendors = manifest.ContractHome(rep.RepoPath), o.Vendors
	if o.ShadowOnly {
		repo.Vendors = nil
	}
	if repo.Servers == nil {
		repo.Servers = map[string]manifest.ServerToggle{}
	}
	for _, name := range rep.AdoptedServers {
		turnOn(repo, name)
		if _, ok := m.Servers[name]; !ok { // it comes with this repository
			m.Servers[name] = manifest.ServerConfig{Transport: "http"}
		}
	}
	m.Repos[rep.Slug] = repo
	return m, nil
}

// printPlannedFiles ends the text of a dry run: the files by folder, because every worktree gets
// its own, and what the person has to accept. A real run asks for that before it starts.
func printPlannedFiles(p *term.Printer, m *manifest.Manifest, rep *migrate.AdoptReport) error {
	plan, err := renderer.Render(m, renderer.Options{RepoFilter: rep.Slug, DryRun: true, Takeover: true})
	if err != nil {
		return err
	}
	folders := append([]string{rep.RepoPath}, renderer.LinkedWorktrees(rep.RepoPath)...)
	files := map[string][]string{}
	for _, a := range plan.Actions {
		best := ""
		for _, dir := range folders { // a worktree can be inside the main folder
			if strings.HasPrefix(a.Path, dir+string(filepath.Separator)) && len(dir) > len(best) {
				best = dir
			}
		}
		if strings.HasPrefix(a.Status, "refused") || a.Status == "skipped_missing" || best == "" {
			continue
		}
		files[best] = append(files[best], strings.TrimPrefix(a.Path, best+string(filepath.Separator)))
	}
	for _, dir := range folders {
		if len(files[dir]) > 0 {
			p.Printf("  writes in %s: %s\n", tilde(dir), join(files[dir]))
		}
	}
	for _, r := range rep.Risks {
		p.Printf("  %s %s Accept it with: --confirm %s\n", p.Yellow("careful:"), r.Message, r.Code)
	}
	return nil
}

// newRepo is what add-repo learned from its flags before it takes the manifest lock.
type newRepo struct {
	dir, slug, agents, fromConfig string
	servers, confirm              []string
	render                        bool

	folder           folder
	imported, secret []string
}

func setupAddRepo(fs *flag.FlagSet) action {
	path := manifestFlag(fs)
	slug := fs.String("slug", "", "`name` of the repository in MCPScope (default: the folder name)")
	vendors := vendorsFlag(fs)
	servers := fs.String("servers", "", "turn on these `servers`, separated by commas")
	fromConfig := fs.String("from-config", "", "also import the servers of this MCP config `file`")
	noRender := fs.Bool("no-render", false, "change only the manifest, and write no config files")
	confirm := fs.String("confirm", "", "accept this `effect`: worktree")
	asJSON := jsonFlag(fs)
	return func(args []string) error {
		dir, err := repoFolder(args[0])
		if err != nil {
			return err
		}
		r := newRepo{
			dir: dir, slug: *slug, agents: *vendors, fromConfig: strings.TrimSpace(*fromConfig),
			servers: splitList(*servers), confirm: splitList(*confirm),
			render: !*noRender, imported: []string{}, secret: []string{},
		}
		rendered, err := r.add(*path)
		if *asJSON && (err == nil || rendered != nil) {
			if e := printJSON(map[string]any{
				"slug": r.slug, "path": manifest.ContractHome(dir), "imported_servers": r.imported,
				"skipped_secret_servers": r.secret, "render": rendered,
			}); err == nil {
				err = e
			}
		}
		if err != nil || *asJSON {
			return err
		}
		say("Connected %s (%s). New agent sessions use it.\n", r.slug, tilde(dir))
		r.folder.printName()
		if len(r.imported) > 0 {
			say("  new servers in MCPScope: %s\n", join(r.imported))
		}
		if len(r.secret) > 0 {
			say("  left out, because their settings hold a key: %s\n", join(r.secret))
		}
		return nil
	}
}

// add saves the repository and writes its config files. The report is not nil after an
// error when the renderer refused, so that the caller can show why.
func (r *newRepo) add(path string) (rendered *renderer.Report, err error) {
	err = manifest.WithLock(path, func() error {
		if err := checkOldHome(path); err != nil {
			return err
		}
		m, err := loadOrNew(path)
		if err != nil {
			return err
		}
		if err := r.apply(m); err != nil {
			return err
		}
		if r.render {
			pre, err := renderer.Render(m, renderer.Options{RepoFilter: r.slug, DryRun: true})
			if err != nil {
				return err
			}
			if pre.Refused {
				rendered = pre
				return refusal(nothingChanged, m, pre.Actions)
			}
		}
		if err := manifest.Save(path, m); err != nil {
			return err
		}
		if r.render {
			rendered, err = renderer.Render(m, renderer.Options{RepoFilter: r.slug, EnsureExclude: true})
		}
		return err
	})
	if err == nil {
		tellService(path, manifest.DefaultStateDir())
	}
	return rendered, err
}

// apply changes only what a flag names when the repository is connected already.
func (r *newRepo) apply(m *manifest.Manifest) (err error) {
	if r.folder, err = checkFolder(m, r.dir, r.slug, false); err != nil {
		return err
	}
	if r.folder.main != "" && !slices.Contains(r.confirm, "worktree") {
		return r.folder.worktreeError(m)
	}
	r.slug = r.folder.name
	repo := m.Repos[r.slug]
	if r.folder.known && len(repo.Vendors) == 0 {
		return fmt.Errorf("%s is connected read only. To let MCPScope write its config files, with a backup of the old ones: mcpscope adopt %s", r.slug, shellPath(r.dir))
	}
	if repo.Vendors, err = chosenAgents(r.agents, repo.Vendors); err != nil {
		return err
	}
	if !r.folder.known {
		repo.Path = manifest.ContractHome(r.dir)
	}
	if r.folder.main != "" { // it is on its own, so nothing outside of it changes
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
	m.Repos[r.slug] = repo
	return nil
}

// turnOn keeps how the agents of a repository get a server.
func turnOn(repo manifest.RepoConfig, server string) {
	toggle := repo.Servers[server]
	toggle.Enabled = true
	repo.Servers[server] = toggle
}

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
	for _, s := range cfg.Servers {
		if s.Disabled || s.AlreadyBrokered {
			continue
		}
		if s.HasInlineSecrets {
			r.secret = append(r.secret, s.Name)
			continue
		}
		if _, exists := m.Servers[s.Name]; !exists {
			m.Servers[s.Name] = catalogEntry(s)
			r.imported = append(r.imported, s.Name)
		}
		turnOn(repo, s.Name)
	}
	return nil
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
	case base == "config.toml":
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
