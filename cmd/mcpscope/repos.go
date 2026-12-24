package main

import (
	"errors"
	"flag"
	"fmt"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"github.com/brandonwie/mcpscope/internal/audit"
	"github.com/brandonwie/mcpscope/internal/manifest"
	"github.com/brandonwie/mcpscope/internal/migrate"
	"github.com/brandonwie/mcpscope/internal/renderer"
	"github.com/brandonwie/mcpscope/internal/reporef"
	"github.com/brandonwie/mcpscope/internal/scanner"
	"github.com/brandonwie/mcpscope/internal/term"
)

const allAgents = "claude,codex,agy,opencode"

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

func unknownRepo(m *manifest.Manifest, slug string) error {
	slugs := slices.Sorted(maps.Keys(m.Repos))
	if len(slugs) == 0 {
		return errors.New("no repository is connected yet. Connect one with: mcpscope adopt <folder>")
	}
	if near := didYouMean(slug, slugs); near != "" {
		return fmt.Errorf("no connected repository is named %q%s", slug, near)
	}
	return fmt.Errorf("no connected repository is named %q (connected: %s)", slug, join(slugs))
}

func repoFlag(fs *flag.FlagSet, usage string) *string {
	return fs.String("repo", "", usage+" `repo`, by name or path (default: the one around the current folder)")
}

// findRepo returns the name of the repository that ref names, by name or path. An empty ref
// means the repository around the current folder.
func findRepo(m *manifest.Manifest, ref string) (string, error) {
	if _, ok := m.Repos[ref]; ok {
		return ref, nil
	}
	here, err := os.Getwd()
	if err != nil {
		return "", err
	}
	slug, err := reporef.Resolve(m, ref, here)
	switch {
	case err == nil:
		return slug, nil
	case !errors.Is(err, reporef.ErrNotManaged):
		return "", unknownRepo(m, ref)
	}
	folder, orName := here, ""
	if ref != "" {
		if folder, err = repoFolder(ref); err != nil {
			return "", err
		}
	} else if len(m.Repos) > 0 {
		orName = fmt.Sprintf(", or name one with --repo (connected: %s)", join(slices.Sorted(maps.Keys(m.Repos))))
	}
	return "", fmt.Errorf("%s is %w. Connect it with: mcpscope adopt %s%s", tilde(folder), reporef.ErrNotManaged, shellPath(mainCheckout(folder)), orName)
}

// mainCheckout returns the folder to connect for a folder in a Git repository. MCPScope finds
// the linked worktrees by itself, so that is the main checkout, which git lists first.
func mainCheckout(dir string) string {
	out, err := exec.Command("git", "-C", dir, "worktree", "list", "--porcelain").Output()
	first, _, ok := strings.Cut(string(out), "\n")
	if err != nil || !ok {
		return dir
	}
	return strings.TrimPrefix(first, "worktree ")
}

func setupAdopt(fs *flag.FlagSet) action {
	var o migrate.AdoptOptions
	fs.StringVar(&o.ManifestPath, "manifest", manifest.DefaultManifestPath(), "manifest `file`")
	fs.StringVar(&o.StateDir, "state-dir", manifest.DefaultStateDir(), "state `folder`, which holds the backups")
	fs.StringVar(&o.Slug, "slug", "", "`name` of the repository in MCPScope (default: the folder name)")
	vendors := fs.String("vendors", allAgents, "`agents` to write config files for")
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
	return func(args []string) error {
		o.RepoPath = args[0]
		o.Vendors, o.Servers, o.Confirm = splitList(*vendors), splitList(*servers), splitList(*confirm)
		rep, err := migrate.Adopt(o)
		if err == nil && !o.DryRun {
			tellService(o.ManifestPath, o.StateDir)
		}
		if *asJSON && rep != nil {
			_ = printJSON(rep)
		}
		if err != nil || *asJSON {
			return err
		}
		printAdoption(term.New(os.Stdout), rep)
		return nil
	}
}

func printAdoption(p *term.Printer, rep *migrate.AdoptReport) {
	switch rep.Mode {
	case "dry_run":
		p.Printf("This is what connecting %s would do. Nothing was changed.\n", rep.Slug)
	case "track_only":
		p.Printf("Connected %s read only. MCPScope shows its servers and never writes to it.\n", rep.Slug)
	default:
		p.Printf("Connected %s.\n", rep.Slug)
	}
	for _, row := range []struct {
		label string
		names []string
	}{
		{"through MCPScope", rep.AdoptedServers},
		{"left as they are", rep.PreservedDirect},
		{"tracked by Git, so not changed", rep.TrackedSkipped},
		{"removed from global settings", rep.PrunedGlobal},
	} {
		if len(row.names) > 0 {
			p.Printf("  %s: %s\n", row.label, join(row.names))
		}
	}
	if rep.Mode == "dry_run" { // a real run needs every risk accepted before it starts
		for _, r := range rep.Risks {
			p.Printf("  %s %s Accept it with: --confirm %s\n", p.Yellow("careful:"), r.Message, r.Code)
		}
	}
	if rep.Mode != "adopted" {
		return
	}
	if len(rep.AdoptedServers) == 0 {
		p.Printf("No server goes through MCPScope yet. Turn one on with: mcpscope on <server> --repo %s\n", rep.Slug)
	}
	p.Printf("New agent sessions use it. Undo with: mcpscope restore %s\n", rep.BackupID)
}

// newRepo is what add-repo learned from its flags before it takes the manifest lock.
type newRepo struct {
	dir, slug, fromConfig     string
	vendors, servers, confirm []string
	render                    bool

	imported, secret []string
}

func setupAddRepo(fs *flag.FlagSet) action {
	path := manifestFlag(fs)
	slug := fs.String("slug", "", "`name` of the repository in MCPScope (default: the folder name)")
	vendors := fs.String("vendors", allAgents, "`agents` to write config files for")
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
			dir: dir, slug: strings.TrimSpace(*slug), fromConfig: strings.TrimSpace(*fromConfig),
			vendors: splitList(*vendors), servers: splitList(*servers), confirm: splitList(*confirm),
			render: !*noRender, imported: []string{}, secret: []string{},
		}
		if r.slug == "" {
			r.slug = slugFromPath(dir)
		}
		slices.Sort(r.vendors)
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
		fmt.Printf("Connected %s (%s). New agent sessions use it.\n", r.slug, tilde(dir))
		if len(r.imported) > 0 {
			fmt.Printf("  new servers in MCPScope: %s\n", join(r.imported))
		}
		if len(r.secret) > 0 {
			fmt.Printf("  left out, because their settings hold a key: %s\n", join(r.secret))
		}
		return nil
	}
}

func repoFolder(arg string) (string, error) {
	dir, err := manifest.ExpandHome(arg)
	if err != nil {
		return "", err
	}
	if dir, err = filepath.Abs(dir); err != nil {
		return "", err
	}
	if real, err := filepath.EvalSymlinks(dir); err == nil {
		dir = real
	}
	if fi, err := os.Stat(dir); err != nil || !fi.IsDir() {
		return "", fmt.Errorf("%s is not a folder that MCPScope can read", tilde(dir))
	}
	return dir, nil
}

// add saves the repository and writes its config files. The report is not nil after an
// error when the renderer refused, so that the caller can show why.
func (r *newRepo) add(path string) (rendered *renderer.Report, err error) {
	err = manifest.WithLock(path, func() error {
		m, err := manifest.Load(path)
		if errors.Is(err, os.ErrNotExist) {
			m, err = newManifest(), nil
		}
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
				return errors.New("the repository has config files that MCPScope did not write. Use `mcpscope adopt --takeover-foreign`, which keeps a backup, or `mcpscope adopt --shadow` to connect it read only")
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

func (r *newRepo) apply(m *manifest.Manifest) error {
	if owner := audit.WorktreeOwner(m, r.dir); owner != "" && !slices.Contains(r.confirm, "worktree") {
		return fmt.Errorf("%s is a worktree of %q, and MCPScope already keeps its config files up to date. To connect it as a separate repository, add --confirm worktree", filepath.Base(r.dir), owner)
	}
	repo := m.Repos[r.slug]
	repo.Path = manifest.ContractHome(r.dir)
	repo.Vendors = r.vendors
	if repo.Worktrees == "" {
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
		repo.Servers[name] = manifest.ServerToggle{Enabled: true}
	}
	m.Repos[r.slug] = repo
	return nil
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
		repo.Servers[s.Name] = manifest.ServerToggle{Enabled: true}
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

var nonSlugRe = regexp.MustCompile(`[^a-zA-Z0-9._-]+`)

func slugFromPath(p string) string {
	slug := strings.Trim(nonSlugRe.ReplaceAllString(filepath.Base(filepath.Clean(p)), "-"), "-._")
	if slug == "" {
		return "repo"
	}
	return strings.ToLower(slug[:min(len(slug), 64)])
}

func setupRemoveRepo(fs *flag.FlagSet) action {
	path := manifestFlag(fs)
	clean := fs.Bool("clean", false, "also remove what MCPScope wrote into the repository")
	asJSON := jsonFlag(fs)
	return func(args []string) error {
		slug := args[0]
		var cleaned *renderer.Report
		err := updateManifest(*path, func(m *manifest.Manifest) (err error) {
			if _, ok := m.Repos[slug]; !ok {
				return unknownRepo(m, slug)
			}
			if *clean {
				if cleaned, err = renderer.CleanRepo(m, slug); err != nil {
					return err
				}
			}
			delete(m.Repos, slug)
			return manifest.Save(*path, m)
		})
		if err != nil {
			return err
		}
		if *asJSON {
			return printJSON(map[string]any{"removed": slug, "cleaned": *clean, "clean": cleaned})
		}
		if *clean {
			fmt.Printf("Disconnected %s and removed what MCPScope wrote into it.\n", slug)
			return nil
		}
		fmt.Printf("Disconnected %s. What MCPScope wrote into it is still there.\n", slug)
		fmt.Println("To put back the files from before, pick a backup from: mcpscope backups")
		return nil
	}
}
