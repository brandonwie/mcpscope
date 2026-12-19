package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"syscall"
	"time"

	"github.com/brandonwie/mcpscope/internal/audit"
	"github.com/brandonwie/mcpscope/internal/broker"
	"github.com/brandonwie/mcpscope/internal/cache"
	"github.com/brandonwie/mcpscope/internal/daemon"
	"github.com/brandonwie/mcpscope/internal/doctor"
	"github.com/brandonwie/mcpscope/internal/manifest"
	"github.com/brandonwie/mcpscope/internal/migrate"
	"github.com/brandonwie/mcpscope/internal/renderer"
	"github.com/brandonwie/mcpscope/internal/scanner"
)

const version = "0.2.0"

func main() {
	if err := run(os.Args[1:]); err != nil {
		fmt.Fprintf(os.Stderr, "mcpscope: %v\n", err)
		os.Exit(1)
	}
}

func run(args []string) error {
	if len(args) == 0 || args[0] == "-h" || args[0] == "--help" || args[0] == "help" {
		printUsage()
		return nil
	}
	if args[0] == "--version" || args[0] == "version" {
		fmt.Printf("mcpscope %s\n", version)
		return nil
	}

	sub := args[0]
	rest := args[1:]
	switch sub {
	case "serve":
		return cmdServe(rest)
	case "init":
		return cmdInit(rest)
	case "import-b3":
		return cmdImportB3(rest)
	case "scan":
		return cmdScan(rest)
	case "audit":
		return cmdAudit(rest)
	case "adopt":
		return cmdAdopt(rest)
	case "restore":
		return cmdRestore(rest)
	case "backups":
		return cmdBackups(rest)
	case "verify":
		return cmdVerify(rest)
	case "render":
		return cmdRender(rest)
	case "mount":
		return cmdMount(rest)
	case "toggle":
		return cmdToggle(rest)
	case "kill":
		return cmdKill(rest)
	case "add-repo":
		return cmdAddRepo(rest)
	case "remove-repo":
		return cmdRemoveRepo(rest)
	case "cache":
		return cmdCache(rest)
	case "broker":
		return cmdBroker(rest)
	case "doctor":
		return cmdDoctor(rest)
	case "status":
		return cmdStatus(rest)
	default:
		printUsage()
		return fmt.Errorf("unknown subcommand %q", sub)
	}
}

func printUsage() {
	fmt.Print(`mcpscope — Standalone vendor-neutral MCP proxy, OAuth coordinator, cache & per-repo manager

Usage:
  mcpscope serve [--manifest PATH] [--state-dir DIR] [--listen 127.0.0.1:8787] [--socket PATH]
  mcpscope init [--manifest PATH] [--force]
  mcpscope import-b3 <b3-manifest.json> [--manifest PATH] [--catalog-only] [--force] [--json]
  mcpscope scan [--depth N] [--allow-home] [--json] <root-dir>...
  mcpscope audit [--repo PATH] [--manifest PATH] [--json]
  mcpscope adopt [--manifest PATH] [--slug S] [--vendors claude,codex,agy] [--servers s1,s2] [--mount local_stub|central] [--from-config F] [--plan-sha SHA] [--takeover-foreign] [--prune-global] [--shadow] [--dry-run] [--json] <repo-path>
  mcpscope restore [--state-dir DIR] [--json] <backup-id>
  mcpscope backups [--state-dir DIR] [--json]
  mcpscope verify [--manifest PATH] [--kill-test] [--json] <repo-slug-or-path> <server>
  mcpscope render [--manifest PATH] [--repo SLUG] [--dry-run] [--check] [--no-exclude] [--json]
  mcpscope mount [--manifest PATH] [--repo SLUG] [--all] [--json] <local_stub|central|inherit>
  mcpscope toggle [--manifest PATH] [--no-render] [--json] <repo-slug> <server> <on|off>
  mcpscope kill [--manifest PATH] [--json] <server> <on|off>
  mcpscope add-repo [--manifest PATH] [--slug SLUG] [--vendors claude,codex,agy] [--servers s1,s2] [--mount local_stub|central] [--from-config PATH] [--no-render] [--json] <repo-path>
  mcpscope remove-repo [--manifest PATH] [--clean] [--json] <repo-slug>
  mcpscope cache <stats|clear|mode> [--manifest PATH] [--server ID] [--tier2 on|off] [--json]
  mcpscope broker <status|sync|login|logout|activity> [--manifest PATH] [--no-browser] [--json] [server]
  mcpscope doctor [--manifest PATH] [--json]
  mcpscope status [--manifest PATH] [--json]
`)
}

func printJSON(v any) error {
	enc := json.NewEncoder(os.Stdout)
	enc.SetIndent("", "  ")
	return enc.Encode(v)
}

func shortHash(h string) string {
	if len(h) > 12 {
		return h[:12]
	}
	if h == "" {
		return "none"
	}
	return h
}

func reorderFlags(args []string, valueFlags map[string]bool) []string {
	var flags, pos []string
	for i := 0; i < len(args); i++ {
		a := args[i]
		if a == "--" {
			pos = append(pos, args[i+1:]...)
			break
		}
		if strings.HasPrefix(a, "-") && a != "-" {
			flags = append(flags, a)
			name := strings.TrimLeft(a, "-")
			if !strings.Contains(name, "=") && valueFlags[name] && i+1 < len(args) {
				i++
				flags = append(flags, args[i])
			}
			continue
		}
		pos = append(pos, a)
	}
	return append(flags, pos...)
}

var nonSlugRe = regexp.MustCompile(`[^a-zA-Z0-9._-]+`)

func slugFromPath(p string) string {
	base := filepath.Base(filepath.Clean(p))
	slug := nonSlugRe.ReplaceAllString(base, "-")
	slug = strings.Trim(slug, "-._")
	if slug == "" {
		return "repo"
	}
	if len(slug) > 64 {
		slug = slug[:64]
	}
	return strings.ToLower(slug)
}

func cmdServe(args []string) error {
	fs := flag.NewFlagSet("serve", flag.ContinueOnError)
	mPath := fs.String("manifest", manifest.DefaultManifestPath(), "manifest path")
	stateDir := fs.String("state-dir", manifest.DefaultStateDir(), "state directory for socket, encrypted vault, and backups")
	listen := fs.String("listen", "", "loopback host:port override (default from manifest broker.base_url)")
	socket := fs.String("socket", "", "Unix domain socket override")
	if err := fs.Parse(reorderFlags(args, map[string]bool{"manifest": true, "state-dir": true, "listen": true, "socket": true})); err != nil {
		return err
	}

	d, err := daemon.New(daemon.Options{
		ManifestPath: *mPath,
		StateDir:     *stateDir,
		ListenAddr:   *listen,
		SocketPath:   *socket,
	})
	if err != nil {
		return err
	}
	if err := d.Start(); err != nil {
		return err
	}

	fmt.Fprintf(os.Stderr, "mcpscope daemon %s listening on %s and unix://%s (instance=%s)\n",
		version, d.ListenURL(), d.SocketPath(), d.InstanceID())

	sigCh := make(chan os.Signal, 2)
	signal.Notify(sigCh, syscall.SIGINT, syscall.SIGTERM)
	<-sigCh

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	return d.Shutdown(ctx)
}

func cmdInit(args []string) error {
	fs := flag.NewFlagSet("init", flag.ContinueOnError)
	mPath := fs.String("manifest", manifest.DefaultManifestPath(), "manifest path")
	force := fs.Bool("force", false, "overwrite existing manifest")
	if err := fs.Parse(reorderFlags(args, map[string]bool{"manifest": true})); err != nil {
		return err
	}
	if !*force {
		if _, err := os.Stat(*mPath); err == nil {
			return fmt.Errorf("manifest already exists at %s (pass --force to overwrite)", *mPath)
		}
	}
	m := &manifest.Manifest{
		SchemaVersion: manifest.SchemaVersion,
		Broker:        manifest.DefaultBroker(),
		Cache: manifest.CacheConfig{
			Tier1TTLSec:   300,
			Tier2ReadOnly: false,
			Tier2TTLSec:   60,
			MaxEntries:    512,
		},
		Servers: map[string]manifest.ServerConfig{
			"notion": {
				Transport:      "http",
				URL:            "https://mcp.notion.com/mcp",
				BrokerID:       "notion",
				AuthTier:       "broker",
				AccessContract: "read_write",
			},
		},
		Repos: map[string]manifest.RepoConfig{},
	}
	if err := manifest.Save(*mPath, m); err != nil {
		return err
	}
	fmt.Printf("Initialized manifest at %s\n", *mPath)
	return nil
}

func cmdImportB3(args []string) error {
	fs := flag.NewFlagSet("import-b3", flag.ContinueOnError)
	mPath := fs.String("manifest", manifest.DefaultManifestPath(), "output mcpscope manifest path")
	catalogOnly := fs.Bool("catalog-only", false, "import server catalog only (leave repos empty to avoid touching B3-managed repos)")
	force := fs.Bool("force", false, "overwrite existing manifest")
	asJSON := fs.Bool("json", false, "output JSON")
	if err := fs.Parse(reorderFlags(args, map[string]bool{"manifest": true})); err != nil {
		return err
	}
	if fs.NArg() != 1 {
		return errors.New("usage: mcpscope import-b3 <path/to/repo-capability-manifest.json> [--manifest PATH] [--catalog-only] [--force]")
	}
	if !*force {
		if _, err := os.Stat(*mPath); err == nil {
			return fmt.Errorf("manifest already exists at %s (pass --force to overwrite)", *mPath)
		}
	}
	m, err := manifest.ImportB3(fs.Arg(0))
	if err != nil {
		return err
	}
	if *catalogOnly {
		m.Repos = map[string]manifest.RepoConfig{}
	}
	if err := manifest.Save(*mPath, m); err != nil {
		return err
	}
	if *asJSON {
		return printJSON(map[string]any{
			"manifest": *mPath,
			"servers":  len(m.Servers),
			"repos":    len(m.Repos),
		})
	}
	fmt.Printf("Imported %d servers and %d repos from B3 (read-only) -> %s\n", len(m.Servers), len(m.Repos), *mPath)
	return nil
}

func cmdScan(args []string) error {
	fs := flag.NewFlagSet("scan", flag.ContinueOnError)
	depth := fs.Int("depth", 4, "maximum directory recursion depth")
	allowHome := fs.Bool("allow-home", false, "allow scanning $HOME directly")
	asJSON := fs.Bool("json", false, "output JSON")
	if err := fs.Parse(reorderFlags(args, map[string]bool{"depth": true})); err != nil {
		return err
	}
	rep, err := scanner.ScanRoots(fs.Args(), scanner.Options{
		MaxDepth:  *depth,
		AllowHome: *allowHome,
	})
	if err != nil {
		return err
	}
	if *asJSON {
		return printJSON(rep)
	}
	fmt.Printf("Scanned %d root(s), found %d MCP config(s) (skipped %d protected/build dirs)\n",
		len(rep.RootsScanned), len(rep.Configs), rep.SkippedDirs)
	for _, c := range rep.Configs {
		flags := []string{c.Format}
		if c.ForeignManager != "" {
			flags = append(flags, "owner="+c.ForeignManager)
		}
		if c.GitTracked {
			flags = append(flags, "git-tracked")
		}
		if c.HasSecretRefs {
			flags = append(flags, "secret-ref")
		}
		if c.ContainsSecrets {
			flags = append(flags, "SECRETS_DETECTED")
		}
		fmt.Printf("- %s [%s] (%d server(s), sha256=%s)\n", c.ConfigPath, strings.Join(flags, ", "), len(c.Servers), shortHash(c.SHA256))
		for _, s := range c.Servers {
			fmt.Printf("    * %s (%s, tier=%s)\n", s.Name, s.Transport, s.SuggestedAuthTier)
		}
	}
	return nil
}

func cmdAudit(args []string) error {
	fs := flag.NewFlagSet("audit", flag.ContinueOnError)
	mPath := fs.String("manifest", manifest.DefaultManifestPath(), "manifest path")
	repoPath := fs.String("repo", "", "optional repository path to audit")
	asJSON := fs.Bool("json", false, "output JSON")
	if err := fs.Parse(reorderFlags(args, map[string]bool{"manifest": true, "repo": true})); err != nil {
		return err
	}
	targetRepo := *repoPath
	if targetRepo == "" && fs.NArg() > 0 {
		targetRepo = fs.Arg(0)
	}
	m, _ := manifest.Load(*mPath)
	rep, err := audit.Run(audit.Options{
		RepoPath: targetRepo,
		Manifest: m,
	})
	if err != nil {
		return err
	}
	if *asJSON {
		return printJSON(rep)
	}
	fmt.Printf("Audit: %d global source(s), %d repo(s), %d critical, %d warning(s)\n",
		rep.Summary.GlobalSources, rep.Summary.ReposAudited, rep.Summary.CriticalCount, rep.Summary.WarningCount)
	for _, r := range rep.Repos {
		fmt.Printf("\n[%s] %s (%s) plan=%s\n  %s\n", r.MigrationState, r.Slug, r.RepoPath, r.PlanSHA256, r.Explanation)
		for _, c := range r.Conflicts {
			fmt.Printf("  - [%s] %s: %s\n", strings.ToUpper(c.Severity), c.Code, c.Message)
		}
	}
	return nil
}

func cmdAdopt(args []string) error {
	fs := flag.NewFlagSet("adopt", flag.ContinueOnError)
	mPath := fs.String("manifest", manifest.DefaultManifestPath(), "manifest path")
	stateDir := fs.String("state-dir", manifest.DefaultStateDir(), "backup state directory")
	slug := fs.String("slug", "", "repository slug")
	vendors := fs.String("vendors", "claude,codex,agy", "comma-separated vendors")
	servers := fs.String("servers", "", "comma-separated catalog servers to enable")
	mountMode := fs.String("mount", "", "payload storage mode: local_stub (<repo>/.local/mcpscope) or central (~/.local/state/mcpscope/rendered/<slug>)")
	fromConfig := fs.String("from-config", "", "specific reviewed config file to adopt from")
	planSHA := fs.String("plan-sha", "", "expected audit plan SHA-256")
	takeover := fs.Bool("takeover-foreign", false, "back up and replace untracked existing/B3 stubs")
	pruneGlobal := fs.Bool("prune-global", false, "back up and prune conflicting global entries for adopted servers")
	shadow := fs.Bool("shadow", false, "track read-only without writing repo stubs")
	dryRun := fs.Bool("dry-run", false, "preview adoption plan without writing")
	asJSON := fs.Bool("json", false, "output JSON")
	valFlags := map[string]bool{
		"manifest": true, "state-dir": true, "slug": true, "vendors": true,
		"servers": true, "mount": true, "from-config": true, "plan-sha": true,
	}
	if err := fs.Parse(reorderFlags(args, valFlags)); err != nil {
		return err
	}
	if fs.NArg() != 1 {
		return errors.New("usage: mcpscope adopt [flags] <repo-path>")
	}
	var vList, sList []string
	for _, v := range strings.Split(*vendors, ",") {
		if v = strings.TrimSpace(v); v != "" {
			vList = append(vList, v)
		}
	}
	for _, s := range strings.Split(*servers, ",") {
		if s = strings.TrimSpace(s); s != "" {
			sList = append(sList, s)
		}
	}

	rep, err := migrate.Adopt(migrate.AdoptOptions{
		ManifestPath:    *mPath,
		StateDir:        *stateDir,
		RepoPath:        fs.Arg(0),
		Slug:            *slug,
		Vendors:         vList,
		Servers:         sList,
		Mount:           strings.TrimSpace(*mountMode),
		FromConfig:      *fromConfig,
		PlanSHA256:      *planSHA,
		TakeoverForeign: *takeover,
		PruneGlobal:     *pruneGlobal,
		ShadowOnly:      *shadow,
		DryRun:          *dryRun,
	})
	if *asJSON && rep != nil {
		_ = printJSON(rep)
	}
	if err != nil {
		return err
	}
	if !*asJSON {
		fmt.Printf("Adopt (%s) %s: adopted=%v preserved=%v backup=%s\n",
			rep.Mode, rep.Slug, rep.AdoptedServers, rep.PreservedDirect, rep.BackupID)
	}
	return nil
}

func cmdRestore(args []string) error {
	fs := flag.NewFlagSet("restore", flag.ContinueOnError)
	stateDir := fs.String("state-dir", manifest.DefaultStateDir(), "backup state directory")
	asJSON := fs.Bool("json", false, "output JSON")
	if err := fs.Parse(reorderFlags(args, map[string]bool{"state-dir": true})); err != nil {
		return err
	}
	if fs.NArg() != 1 {
		return errors.New("usage: mcpscope restore <backup-id>")
	}
	rep, err := migrate.Restore(*stateDir, fs.Arg(0))
	if *asJSON && rep != nil {
		_ = printJSON(rep)
	}
	if err != nil {
		return err
	}
	if !*asJSON {
		fmt.Printf("Restored backup %s (%d restored, %d removed)\n", rep.BackupID, len(rep.RestoredItems), len(rep.RemovedPaths))
	}
	return nil
}

func cmdBackups(args []string) error {
	fs := flag.NewFlagSet("backups", flag.ContinueOnError)
	stateDir := fs.String("state-dir", manifest.DefaultStateDir(), "backup state directory")
	asJSON := fs.Bool("json", false, "output JSON")
	if err := fs.Parse(reorderFlags(args, map[string]bool{"state-dir": true})); err != nil {
		return err
	}
	list, err := migrate.ListBackups(*stateDir)
	if err != nil {
		return err
	}
	if *asJSON {
		return printJSON(list)
	}
	for _, b := range list {
		fmt.Printf("- %s  repo=%s  created=%s  restored=%s\n", b.ID, b.RepoSlug, b.CreatedAt, b.RestoredAt)
	}
	return nil
}

func cmdVerify(args []string) error {
	fs := flag.NewFlagSet("verify", flag.ContinueOnError)
	mPath := fs.String("manifest", manifest.DefaultManifestPath(), "manifest path")
	killTest := fs.Bool("kill-test", false, "run opt-in self-restoring kill-switch falsification test")
	asJSON := fs.Bool("json", false, "output JSON")
	if err := fs.Parse(reorderFlags(args, map[string]bool{"manifest": true})); err != nil {
		return err
	}
	if fs.NArg() != 2 {
		return errors.New("usage: mcpscope verify [--kill-test] <repo-slug-or-path> <server>")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	rep, err := migrate.Verify(ctx, migrate.VerifyOptions{
		ManifestPath: *mPath,
		RepoRef:      fs.Arg(0),
		Server:       fs.Arg(1),
		KillTest:     *killTest,
	})
	if err != nil {
		return err
	}
	if *asJSON {
		if err := printJSON(rep); err != nil {
			return err
		}
	} else {
		fmt.Printf("Verify %s/%s -> %s (endpoint=%s)\n", rep.RepoSlug, rep.Server, rep.Verdict, rep.ExpectedEndpoint)
		for _, v := range rep.VendorChecks {
			fmt.Printf("  [%v] %-8s %s\n", v.OK, v.Vendor, v.Detail)
		}
		if rep.LiveProbe != nil {
			fmt.Printf("  [probe] serverInfo=%s instance=%s tools=%d cache=%s (%dms)\n",
				rep.LiveProbe.ServerInfoName, rep.LiveProbe.InstanceHeader, rep.LiveProbe.UpstreamToolCount, rep.LiveProbe.CacheHeader, rep.LiveProbe.LatencyMS)
		}
		if rep.KillTest != nil {
			fmt.Printf("  [kill-test] passed=%v %s\n", rep.KillTest.Passed, rep.KillTest.Detail)
		}
		for _, f := range rep.Failures {
			fmt.Printf("  FAIL: %s\n", f)
		}
	}
	if !rep.OK {
		return errors.New("verify failed")
	}
	return nil
}

func cmdRender(args []string) error {
	fs := flag.NewFlagSet("render", flag.ContinueOnError)
	mPath := fs.String("manifest", manifest.DefaultManifestPath(), "manifest path")
	repo := fs.String("repo", "", "render only one repo slug")
	dryRun := fs.Bool("dry-run", false, "preview changes without writing")
	checkOnly := fs.Bool("check", false, "check for drift without writing (exit 1 on drift)")
	noExclude := fs.Bool("no-exclude", false, "do not update .git/info/exclude")
	asJSON := fs.Bool("json", false, "output JSON")
	if err := fs.Parse(reorderFlags(args, map[string]bool{"manifest": true, "repo": true})); err != nil {
		return err
	}
	m, err := manifest.Load(*mPath)
	if err != nil {
		return err
	}
	rep, err := renderer.Render(m, renderer.Options{
		DryRun:        *dryRun,
		CheckOnly:     *checkOnly,
		RepoFilter:    *repo,
		EnsureExclude: !*noExclude,
	})
	if err != nil {
		return err
	}
	if *asJSON {
		if err := printJSON(rep); err != nil {
			return err
		}
	} else {
		for _, a := range rep.Actions {
			line := fmt.Sprintf("[%s] %s/%s %s", a.Status, a.Repo, a.Vendor, a.Path)
			if a.Detail != "" {
				line += " — " + a.Detail
			}
			fmt.Println(line)
		}
	}
	if *checkOnly && rep.Drifted {
		return renderer.ErrDrift
	}
	if rep.Refused {
		return errors.New("one or more render actions were refused (foreign-managed or tracked files)")
	}
	return nil
}

func cmdMount(args []string) error {
	fs := flag.NewFlagSet("mount", flag.ContinueOnError)
	mPath := fs.String("manifest", manifest.DefaultManifestPath(), "manifest path")
	repoSlug := fs.String("repo", "", "set storage mode for one repo slug only (otherwise sets global default_mount)")
	applyAll := fs.Bool("all", false, "with global default_mount change, also clear per-repo mount overrides so all repos follow the new default")
	asJSON := fs.Bool("json", false, "output JSON")
	if err := fs.Parse(reorderFlags(args, map[string]bool{"manifest": true, "repo": true})); err != nil {
		return err
	}
	if fs.NArg() != 1 {
		return errors.New("usage: mcpscope mount [--repo SLUG] [--all] <local_stub|central|inherit>")
	}
	mode := strings.ToLower(strings.TrimSpace(fs.Arg(0)))
	slugFilter := strings.TrimSpace(*repoSlug)
	if slugFilter == "" {
		if mode != "local_stub" && mode != "central" {
			return fmt.Errorf("global default mount mode must be local_stub or central, got %q", mode)
		}
	} else {
		if mode != "local_stub" && mode != "central" && mode != "inherit" {
			return fmt.Errorf("repo mount mode must be local_stub, central, or inherit, got %q", mode)
		}
	}

	m, err := manifest.Load(*mPath)
	if err != nil {
		return err
	}

	type migrationPlan struct {
		slug    string
		repoAbs string
		oldDir  string
		newDir  string
		active  bool
	}
	var plans []migrationPlan

	targetSlugs := []string{}
	if slugFilter != "" {
		if _, ok := m.Repos[slugFilter]; !ok {
			return fmt.Errorf("unknown repo %q in manifest", slugFilter)
		}
		targetSlugs = append(targetSlugs, slugFilter)
	} else {
		for s := range m.Repos {
			targetSlugs = append(targetSlugs, s)
		}
		sort.Strings(targetSlugs)
	}

	// Capture old payload locations before updating manifest fields.
	oldDirs := map[string]string{}
	repoAbsBySlug := map[string]string{}
	for _, slug := range targetSlugs {
		rc := m.Repos[slug]
		if len(rc.Vendors) == 0 {
			continue
		}
		exp, err := manifest.ExpandHome(rc.Path)
		if err != nil {
			continue
		}
		if fi, err := os.Stat(exp); err != nil || !fi.IsDir() {
			continue
		}
		if realP, err := filepath.EvalSymlinks(exp); err == nil {
			exp = realP
		}
		repoAbsBySlug[slug] = exp
		oldDir, _ := renderer.PayloadRoot(m, slug, rc, exp)
		oldDirs[slug] = oldDir
	}

	// Apply requested mount change to in-memory manifest.
	if slugFilter != "" {
		rc := m.Repos[slugFilter]
		if mode == "inherit" {
			rc.Mount = ""
		} else {
			rc.Mount = mode
		}
		m.Repos[slugFilter] = rc
	} else {
		m.DefaultMount = mode
		if *applyAll {
			for _, slug := range targetSlugs {
				rc := m.Repos[slug]
				rc.Mount = ""
				m.Repos[slug] = rc
			}
		}
	}

	// Build migration plan and preflight every affected active repo fail-closed before writing anything.
	for _, slug := range targetSlugs {
		rc := m.Repos[slug]
		repoAbs, exists := repoAbsBySlug[slug]
		if !exists || len(rc.Vendors) == 0 {
			continue
		}
		newDir, _ := renderer.PayloadRoot(m, slug, rc, repoAbs)
		oldDir := oldDirs[slug]
		if newDir == oldDir {
			continue
		}
		pre, err := renderer.Render(m, renderer.Options{RepoFilter: slug, DryRun: true})
		if err != nil {
			return err
		}
		if pre.Refused {
			return fmt.Errorf("mount switch refused for %s: target stubs are foreign-managed or git-tracked", slug)
		}
		plans = append(plans, migrationPlan{
			slug:    slug,
			repoAbs: repoAbs,
			oldDir:  oldDir,
			newDir:  newDir,
			active:  true,
		})
	}

	// Persist manifest and migrate + re-render each affected repo.
	if err := manifest.Save(*mPath, m); err != nil {
		return err
	}

	migrated := []string{}
	cleanedOld := []string{}
	for _, p := range plans {
		renderer.MigratePayloadDir(p.oldDir, p.newDir)
		rep, err := renderer.Render(m, renderer.Options{RepoFilter: p.slug, EnsureExclude: true})
		if err != nil {
			return fmt.Errorf("render %s after mount switch: %w", p.slug, err)
		}
		if rep.Refused {
			return fmt.Errorf("render refused for %s after mount switch", p.slug)
		}
		migrated = append(migrated, p.slug)
		if p.oldDir != "" && p.oldDir != p.newDir {
			if _, err := os.Stat(p.oldDir); err == nil {
				if err := os.RemoveAll(p.oldDir); err == nil {
					cleanedOld = append(cleanedOld, p.oldDir)
				}
			}
			// Remove empty <repo>/.local directory if switching away from local_stub left it empty.
			if p.oldDir == filepath.Join(p.repoAbs, ".local", "mcpscope") {
				_ = os.Remove(filepath.Join(p.repoAbs, ".local"))
			}
		}
	}

	effectiveDefault := m.DefaultMount
	if effectiveDefault == "" {
		effectiveDefault = "local_stub"
	}
	res := map[string]any{
		"scope":         "global",
		"mode":          mode,
		"default_mount": effectiveDefault,
		"central_dir":   filepath.Join(manifest.DefaultStateDir(), "rendered"),
		"migrated":      migrated,
		"cleaned_old":   cleanedOld,
	}
	if slugFilter != "" {
		res["scope"] = "repo"
		res["repo"] = slugFilter
		res["effective_mount"] = m.EffectiveMount(m.Repos[slugFilter])
	}
	if *asJSON {
		return printJSON(res)
	}
	if slugFilter != "" {
		fmt.Printf("Repo %s storage mode -> %s (migrated=%d, cleaned=%d)\n",
			slugFilter, m.EffectiveMount(m.Repos[slugFilter]), len(migrated), len(cleanedOld))
	} else {
		fmt.Printf("Default storage mode -> %s (migrated=%d repo(s), cleaned=%d old dir(s))\n",
			effectiveDefault, len(migrated), len(cleanedOld))
	}
	return nil
}

func cmdToggle(args []string) error {
	fs := flag.NewFlagSet("toggle", flag.ContinueOnError)
	mPath := fs.String("manifest", manifest.DefaultManifestPath(), "manifest path")
	noRender := fs.Bool("no-render", false, "update manifest only without re-rendering repo files")
	asJSON := fs.Bool("json", false, "output JSON")
	if err := fs.Parse(reorderFlags(args, map[string]bool{"manifest": true})); err != nil {
		return err
	}
	if fs.NArg() != 3 {
		return errors.New("usage: mcpscope toggle <repo-slug> <server> <on|off>")
	}
	slug, srvName, state := fs.Arg(0), fs.Arg(1), strings.ToLower(fs.Arg(2))
	var enabled bool
	switch state {
	case "on", "true", "1", "enable":
		enabled = true
	case "off", "false", "0", "disable":
		enabled = false
	default:
		return fmt.Errorf("state must be on or off, got %q", state)
	}

	m, err := manifest.Load(*mPath)
	if err != nil {
		return err
	}
	repo, ok := m.Repos[slug]
	if !ok {
		return fmt.Errorf("unknown repo %q in manifest", slug)
	}
	if _, ok := m.Servers[srvName]; !ok {
		return fmt.Errorf("unknown server %q in manifest catalog", srvName)
	}
	if repo.Servers == nil {
		repo.Servers = map[string]manifest.ServerToggle{}
	}
	repo.Servers[srvName] = manifest.ServerToggle{Enabled: enabled}
	m.Repos[slug] = repo

	var renderRep *renderer.Report
	if !*noRender {
		// Dry-run preflight before mutating manifest so refused repos don't drift silently.
		pre, err := renderer.Render(m, renderer.Options{RepoFilter: slug, DryRun: true})
		if err != nil {
			return err
		}
		if pre.Refused {
			if *asJSON {
				_ = printJSON(map[string]any{"repo": slug, "server": srvName, "enabled": enabled, "render": pre})
			}
			return errors.New("toggle refused: target repo stubs are foreign-managed or git-tracked")
		}
	}

	if err := manifest.Save(*mPath, m); err != nil {
		return err
	}
	if !*noRender {
		renderRep, err = renderer.Render(m, renderer.Options{RepoFilter: slug, EnsureExclude: true})
		if err != nil {
			return err
		}
	}
	if *asJSON {
		return printJSON(map[string]any{
			"repo":       slug,
			"server":     srvName,
			"enabled":    enabled,
			"applies_to": "new_sessions",
			"render":     renderRep,
		})
	}
	fmt.Printf("Toggled %s/%s -> %v (applies to new sessions; use `mcpscope kill %s on` for immediate revocation)\n",
		slug, srvName, enabled, srvName)
	return nil
}

func cmdKill(args []string) error {
	fs := flag.NewFlagSet("kill", flag.ContinueOnError)
	mPath := fs.String("manifest", manifest.DefaultManifestPath(), "manifest path")
	asJSON := fs.Bool("json", false, "output JSON")
	if err := fs.Parse(reorderFlags(args, map[string]bool{"manifest": true})); err != nil {
		return err
	}
	if fs.NArg() != 2 {
		return errors.New("usage: mcpscope kill <server> <on|off>")
	}
	srvName, mode := fs.Arg(0), strings.ToLower(fs.Arg(1))
	m, err := manifest.Load(*mPath)
	if err != nil {
		return err
	}
	brokerID := srvName
	if srv, ok := m.Servers[srvName]; ok {
		brokerID = srv.EffectiveBrokerID(srvName)
	}
	bc, err := broker.NewClient(m.Broker)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	var killed bool
	switch mode {
	case "on", "true", "1":
		killed = true
		err = bc.DisableServer(ctx, brokerID)
	case "off", "false", "0":
		killed = false
		err = bc.EnableServer(ctx, brokerID)
	default:
		return fmt.Errorf("kill state must be on or off, got %q", mode)
	}
	if err != nil {
		return err
	}
	if *asJSON {
		return printJSON(map[string]any{"server": brokerID, "killed": killed, "transport": bc.Transport})
	}
	if killed {
		fmt.Printf("Kill switch ON: disabled %s immediately in MCPScope daemon (0 tools, no git diff)\n", brokerID)
	} else {
		fmt.Printf("Kill switch OFF: re-enabled %s in MCPScope daemon\n", brokerID)
	}
	return nil
}

func cmdAddRepo(args []string) error {
	fs := flag.NewFlagSet("add-repo", flag.ContinueOnError)
	mPath := fs.String("manifest", manifest.DefaultManifestPath(), "manifest path")
	slugFlag := fs.String("slug", "", "repository slug (defaults to directory basename)")
	vendorsFlag := fs.String("vendors", "claude,codex,agy", "comma-separated vendors (claude,codex,agy)")
	serversFlag := fs.String("servers", "", "comma-separated catalog server names to enable")
	mountFlag := fs.String("mount", "", "payload storage mode: local_stub or central (defaults to manifest default_mount)")
	fromConfig := fs.String("from-config", "", "optional reviewed MCP config file to import servers from")
	noRender := fs.Bool("no-render", false, "update manifest only without rendering")
	asJSON := fs.Bool("json", false, "output JSON")
	valFlags := map[string]bool{
		"manifest": true, "slug": true, "vendors": true, "servers": true, "mount": true, "from-config": true,
	}
	if err := fs.Parse(reorderFlags(args, valFlags)); err != nil {
		return err
	}
	if fs.NArg() != 1 {
		return errors.New("usage: mcpscope add-repo [--slug SLUG] [--vendors claude,codex,agy] [--servers s1,s2] [--from-config PATH] <repo-path>")
	}

	rawPath, err := manifest.ExpandHome(fs.Arg(0))
	if err != nil {
		return err
	}
	absPath, err := filepath.Abs(rawPath)
	if err != nil {
		return err
	}
	if realP, err := filepath.EvalSymlinks(absPath); err == nil {
		absPath = realP
	}
	if fi, err := os.Stat(absPath); err != nil || !fi.IsDir() {
		return fmt.Errorf("repo path %s is not a readable directory", absPath)
	}

	m, err := manifest.Load(*mPath)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			m = &manifest.Manifest{
				SchemaVersion: manifest.SchemaVersion,
				Broker:        manifest.DefaultBroker(),
				Servers:       map[string]manifest.ServerConfig{},
				Repos:         map[string]manifest.RepoConfig{},
			}
		} else {
			return err
		}
	}

	slug := strings.TrimSpace(*slugFlag)
	if slug == "" {
		slug = slugFromPath(absPath)
	}
	var vendors []string
	for _, v := range strings.Split(*vendorsFlag, ",") {
		v = strings.TrimSpace(v)
		if v != "" {
			vendors = append(vendors, v)
		}
	}
	sort.Strings(vendors)

	repoCfg := m.Repos[slug]
	repoCfg.Path = manifest.ContractHome(absPath)
	if mv := strings.TrimSpace(*mountFlag); mv != "" {
		if mv != "local_stub" && mv != "central" {
			return fmt.Errorf("invalid --mount %q (expected local_stub or central)", mv)
		}
		repoCfg.Mount = mv
	}
	if repoCfg.Worktrees == "" {
		repoCfg.Worktrees = "auto"
	}
	repoCfg.Vendors = vendors
	if repoCfg.Servers == nil {
		repoCfg.Servers = map[string]manifest.ServerToggle{}
	}

	importedServers := []string{}
	skippedSecretServers := []string{}
	if strings.TrimSpace(*fromConfig) != "" {
		cfgAbs, err := manifest.ExpandHome(*fromConfig)
		if err != nil {
			return err
		}
		cfgAbs, _ = filepath.Abs(cfgAbs)
		format := detectFormatFromPath(cfgAbs)
		cfg, err := scanner.InspectConfigFile(absPath, cfgAbs, format)
		if err != nil {
			return fmt.Errorf("inspect config %s: %w", cfgAbs, err)
		}
		for _, s := range cfg.Servers {
			if s.Disabled || s.AlreadyBrokered {
				continue
			}
			if s.HasInlineSecrets {
				skippedSecretServers = append(skippedSecretServers, s.Name)
				continue
			}
			if _, exists := m.Servers[s.Name]; !exists {
				sc := manifest.ServerConfig{
					Transport: s.Transport,
					AuthTier:  s.SuggestedAuthTier,
				}
				if s.Transport == "http" {
					sc.URL = s.URL
					if sc.AuthTier == "broker" {
						sc.BrokerID = s.Name
					}
				} else {
					sc.Command = manifest.ContractHome(s.Command)
					for _, a := range s.Args {
						sc.Args = append(sc.Args, manifest.ContractHome(a))
					}
				}
				m.Servers[s.Name] = sc
				importedServers = append(importedServers, s.Name)
			}
			repoCfg.Servers[s.Name] = manifest.ServerToggle{Enabled: true}
		}
	}

	if strings.TrimSpace(*serversFlag) != "" {
		for _, sn := range strings.Split(*serversFlag, ",") {
			sn = strings.TrimSpace(sn)
			if sn == "" {
				continue
			}
			if _, ok := m.Servers[sn]; !ok {
				return fmt.Errorf("unknown server %q in manifest catalog", sn)
			}
			repoCfg.Servers[sn] = manifest.ServerToggle{Enabled: true}
		}
	}

	m.Repos[slug] = repoCfg
	var renderRep *renderer.Report
	if !*noRender {
		pre, err := renderer.Render(m, renderer.Options{RepoFilter: slug, DryRun: true})
		if err != nil {
			return err
		}
		if pre.Refused {
			if *asJSON {
				_ = printJSON(map[string]any{
					"slug":                   slug,
					"path":                   repoCfg.Path,
					"imported_servers":       importedServers,
					"skipped_secret_servers": skippedSecretServers,
					"render":                 pre,
				})
			}
			return errors.New("add-repo refused: existing stubs are foreign-managed or git-tracked (use `mcpscope adopt --takeover-foreign` or `--shadow`)")
		}
	}

	if err := manifest.Save(*mPath, m); err != nil {
		return err
	}
	if !*noRender {
		renderRep, err = renderer.Render(m, renderer.Options{RepoFilter: slug, EnsureExclude: true})
		if err != nil {
			return err
		}
	}
	if *asJSON {
		return printJSON(map[string]any{
			"slug":                   slug,
			"path":                   repoCfg.Path,
			"mount":                  m.EffectiveMount(repoCfg),
			"imported_servers":       importedServers,
			"skipped_secret_servers": skippedSecretServers,
			"render":                 renderRep,
		})
	}
	fmt.Printf("Added repo %s (%s) [imported=%d, skipped_secrets=%d]\n", slug, repoCfg.Path, len(importedServers), len(skippedSecretServers))
	return nil
}

func detectFormatFromPath(p string) string {
	base := filepath.Base(p)
	switch {
	case base == "config.toml":
		return "codex"
	case base == "opencode.json":
		return "opencode"
	case base == "mcp_config.json":
		return "agy"
	case strings.Contains(p, ".cursor"):
		return "cursor"
	case strings.Contains(p, ".vscode"):
		return "vscode"
	default:
		return "claude"
	}
}

func cmdRemoveRepo(args []string) error {
	fs := flag.NewFlagSet("remove-repo", flag.ContinueOnError)
	mPath := fs.String("manifest", manifest.DefaultManifestPath(), "manifest path")
	clean := fs.Bool("clean", false, "also remove mcpscope-owned stubs and .local/mcpscope from the repo")
	asJSON := fs.Bool("json", false, "output JSON")
	if err := fs.Parse(reorderFlags(args, map[string]bool{"manifest": true})); err != nil {
		return err
	}
	if fs.NArg() != 1 {
		return errors.New("usage: mcpscope remove-repo [--clean] <repo-slug>")
	}
	slug := fs.Arg(0)
	m, err := manifest.Load(*mPath)
	if err != nil {
		return err
	}
	if _, ok := m.Repos[slug]; !ok {
		return fmt.Errorf("unknown repo %q in manifest", slug)
	}
	var cleanRep *renderer.Report
	if *clean {
		cleanRep, err = renderer.CleanRepo(m, slug)
		if err != nil {
			return err
		}
	}
	delete(m.Repos, slug)
	if err := manifest.Save(*mPath, m); err != nil {
		return err
	}
	if *asJSON {
		return printJSON(map[string]any{
			"removed": slug,
			"cleaned": *clean,
			"clean":   cleanRep,
		})
	}
	fmt.Printf("Removed repo %s from manifest (cleaned=%v)\n", slug, *clean)
	return nil
}

func cmdCache(args []string) error {
	if len(args) == 0 {
		return errors.New("usage: mcpscope cache <stats|clear|mode> [flags]")
	}
	action := args[0]
	fs := flag.NewFlagSet("cache "+action, flag.ContinueOnError)
	mPath := fs.String("manifest", manifest.DefaultManifestPath(), "manifest path")
	serverID := fs.String("server", "", "clear cache for one server only")
	tier2 := fs.String("tier2", "", "set Tier 2 read-only tools/call cache: on|off")
	asJSON := fs.Bool("json", false, "output JSON")
	if err := fs.Parse(reorderFlags(args[1:], map[string]bool{"manifest": true, "server": true, "tier2": true})); err != nil {
		return err
	}
	m, err := manifest.Load(*mPath)
	if err != nil {
		return err
	}
	bc, err := broker.NewClient(m.Broker)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	switch action {
	case "stats":
		st, err := bc.CacheStats(ctx)
		if err != nil {
			return err
		}
		if *asJSON {
			return printJSON(st)
		}
		fmt.Printf("Cache: entries=%d/%d hits=%d misses=%d coalesced=%d shadow_hits=%d saved=%dB tier2=%v\n",
			st.Entries, st.MaxEntries, st.Hits, st.Misses, st.Coalesced, st.ShadowHits, st.BytesSaved, st.Tier2Enabled)
		return nil
	case "clear":
		n, err := bc.ClearCache(ctx, *serverID)
		if err != nil {
			return err
		}
		if *asJSON {
			return printJSON(map[string]any{"cleared": n, "server": *serverID})
		}
		fmt.Printf("Cleared %d cached entry(ies)\n", n)
		return nil
	case "mode":
		val := strings.ToLower(strings.TrimSpace(*tier2))
		if val == "" && fs.NArg() == 1 {
			val = strings.ToLower(strings.TrimSpace(fs.Arg(0)))
		}
		var enable bool
		switch val {
		case "on", "true", "1":
			enable = true
		case "off", "false", "0":
			enable = false
		default:
			return errors.New("usage: mcpscope cache mode --tier2 on|off")
		}
		st, err := bc.SetCacheMode(ctx, enable)
		if err != nil {
			return err
		}
		if *asJSON {
			return printJSON(st)
		}
		fmt.Printf("Tier 2 read-only tools/call cache -> %v\n", st.Tier2Enabled)
		return nil
	default:
		return fmt.Errorf("unknown cache action %q", action)
	}
}

func cmdBroker(args []string) error {
	if len(args) == 0 {
		return errors.New("usage: mcpscope broker <status|sync|login|logout|activity> [flags] [server]")
	}
	action := args[0]
	fs := flag.NewFlagSet("broker "+action, flag.ContinueOnError)
	mPath := fs.String("manifest", manifest.DefaultManifestPath(), "manifest path")
	noBrowser := fs.Bool("no-browser", false, "do not open browser automatically during login")
	asJSON := fs.Bool("json", false, "output JSON")
	if err := fs.Parse(reorderFlags(args[1:], map[string]bool{"manifest": true})); err != nil {
		return err
	}
	m, err := manifest.Load(*mPath)
	if err != nil {
		return err
	}
	bc, err := broker.NewClient(m.Broker)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	switch action {
	case "status":
		healthErr := bc.Health(ctx)
		servers := []broker.ServerStatus{}
		if healthErr == nil {
			if list, lerr := bc.ListServers(ctx); lerr != nil {
				err = lerr
			} else if list != nil {
				servers = list
			}
		}
		out := map[string]any{
			"reachable": healthErr == nil,
			"transport": bc.Transport,
			"endpoint":  bc.BaseURL,
			"socket":    bc.SocketPath,
			"servers":   servers,
		}
		if healthErr != nil {
			out["error"] = healthErr.Error()
		}
		if *asJSON {
			return printJSON(out)
		}
		if healthErr != nil {
			fmt.Printf("Daemon unreachable (%s): %v\n", bc.Transport, healthErr)
			return nil
		}
		fmt.Printf("Daemon reachable via %s (%d server(s))\n", bc.Transport, len(servers))
		for _, s := range servers {
			fmt.Printf("- %s: enabled=%v connected=%v oauth=%s tools=%d (ro=%d)\n",
				s.Name, s.Enabled, s.Connected, s.EffectiveOAuthStatus(), s.ToolCount, s.ReadOnlyToolCount)
		}
		return err
	case "sync":
		res, err := bc.SyncCatalog(ctx, m)
		if err != nil {
			return err
		}
		if *asJSON {
			return printJSON(res)
		}
		fmt.Printf("Daemon synced: created=%d existing=%d errors=%d\n", len(res.Created), len(res.Skipped), len(res.Errors))
		for _, e := range res.Errors {
			fmt.Fprintf(os.Stderr, "  error: %s\n", e)
		}
		return nil
	case "login":
		if fs.NArg() != 1 {
			return errors.New("usage: mcpscope broker login <server>")
		}
		res, err := bc.LoginServer(ctx, fs.Arg(0), *noBrowser)
		if err != nil {
			return err
		}
		if *asJSON {
			return printJSON(res)
		}
		fmt.Printf("Started browser OAuth login for %s\n", fs.Arg(0))
		return nil
	case "logout":
		if fs.NArg() != 1 {
			return errors.New("usage: mcpscope broker logout <server>")
		}
		if err := bc.LogoutServer(ctx, fs.Arg(0)); err != nil {
			return err
		}
		if *asJSON {
			return printJSON(map[string]any{"server": fs.Arg(0), "logged_out": true})
		}
		fmt.Printf("Cleared encrypted OAuth tokens for %s\n", fs.Arg(0))
		return nil
	case "activity":
		acts, err := bc.Activity(ctx)
		if err != nil {
			return err
		}
		if *asJSON {
			return printJSON(acts)
		}
		for _, a := range acts {
			fmt.Printf("%s %-12s %-14s tool=%-20s cache=%-9s %dms\n",
				a.Timestamp.Format(time.Kitchen), a.Server, a.Method, a.Tool, a.CacheStatus, a.LatencyMS)
		}
		return nil
	default:
		return fmt.Errorf("unknown broker action %q", action)
	}
}

func cmdDoctor(args []string) error {
	fs := flag.NewFlagSet("doctor", flag.ContinueOnError)
	mPath := fs.String("manifest", manifest.DefaultManifestPath(), "manifest path")
	asJSON := fs.Bool("json", false, "output JSON")
	if err := fs.Parse(reorderFlags(args, map[string]bool{"manifest": true})); err != nil {
		return err
	}
	m, err := manifest.Load(*mPath)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	rep := doctor.Run(ctx, m)
	if *asJSON {
		if err := printJSON(rep); err != nil {
			return err
		}
	} else {
		for _, c := range rep.Checks {
			fmt.Printf("[%s] %-28s %s\n", strings.ToUpper(c.Status), c.Name, c.Detail)
		}
	}
	if !rep.OK {
		return errors.New("doctor reported one or more failures")
	}
	return nil
}

func cmdStatus(args []string) error {
	fs := flag.NewFlagSet("status", flag.ContinueOnError)
	mPath := fs.String("manifest", manifest.DefaultManifestPath(), "manifest path")
	asJSON := fs.Bool("json", false, "output JSON")
	if err := fs.Parse(reorderFlags(args, map[string]bool{"manifest": true})); err != nil {
		return err
	}
	m, err := manifest.Load(*mPath)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	brokerReachable := false
	brokerTransport := ""
	brokerByID := map[string]broker.ServerStatus{}
	var cacheStats *cache.Stats
	if bc, err := broker.NewClient(m.Broker); err == nil {
		brokerTransport = bc.Transport
		if bc.Health(ctx) == nil {
			brokerReachable = true
			if list, err := bc.ListServers(ctx); err == nil {
				for _, s := range list {
					brokerByID[s.Name] = s
				}
			}
			if cs, err := bc.CacheStats(ctx); err == nil {
				cacheStats = cs
			}
		}
	}

	type catalogRow struct {
		Name              string `json:"name"`
		Transport         string `json:"transport"`
		URL               string `json:"url,omitempty"`
		AuthTier          string `json:"auth_tier"`
		Account           string `json:"account,omitempty"`
		BrokerID          string `json:"broker_id,omitempty"`
		BrokerAlive       bool   `json:"broker_alive"`
		Killed            bool   `json:"killed"`
		OAuthStatus       string `json:"oauth_status,omitempty"`
		ToolCount         int    `json:"tool_count"`
		ReadOnlyToolCount int    `json:"readonly_tool_count"`
	}
	type repoServerRow struct {
		Name        string `json:"name"`
		Transport   string `json:"transport"`
		AuthTier    string `json:"auth_tier"`
		Account     string `json:"account,omitempty"`
		Enabled     bool   `json:"enabled"`
		BrokerID    string `json:"broker_id,omitempty"`
		BrokerAlive bool   `json:"broker_alive"`
		Killed      bool   `json:"killed"`
		OAuthStatus string `json:"oauth_status,omitempty"`
	}
	type repoRow struct {
		Slug          string          `json:"slug"`
		Path          string          `json:"path"`
		Mount         string          `json:"mount"`
		MountOverride string          `json:"mount_override,omitempty"`
		TrackOnly     bool            `json:"track_only"`
		Vendors       []string        `json:"vendors"`
		Servers       []repoServerRow `json:"servers"`
	}

	catNames := make([]string, 0, len(m.Servers))
	for sn := range m.Servers {
		catNames = append(catNames, sn)
	}
	sort.Strings(catNames)
	catalog := make([]catalogRow, 0, len(catNames))
	for _, sn := range catNames {
		sc := m.Servers[sn]
		bid := sc.EffectiveBrokerID(sn)
		row := catalogRow{
			Name:      sn,
			Transport: sc.Transport,
			URL:       sc.URL,
			AuthTier:  sc.EffectiveAuthTier(),
			Account:   sc.Account,
		}
		if sc.Transport == "http" && row.AuthTier == "broker" {
			row.BrokerID = bid
			if bs, ok := brokerByID[bid]; ok {
				row.BrokerAlive = bs.Connected
				row.Killed = !bs.Enabled
				row.OAuthStatus = bs.EffectiveOAuthStatus()
				row.ToolCount = bs.ToolCount
				row.ReadOnlyToolCount = bs.ReadOnlyToolCount
			} else if brokerReachable {
				row.OAuthStatus = "unregistered"
			} else {
				row.OAuthStatus = "daemon_offline"
			}
		}
		catalog = append(catalog, row)
	}

	slugs := make([]string, 0, len(m.Repos))
	for k := range m.Repos {
		slugs = append(slugs, k)
	}
	sort.Strings(slugs)

	repos := make([]repoRow, 0, len(slugs))
	for _, slug := range slugs {
		r := m.Repos[slug]
		srvNames := make([]string, 0, len(r.Servers))
		for sn := range r.Servers {
			srvNames = append(srvNames, sn)
		}
		sort.Strings(srvNames)
		rows := make([]repoServerRow, 0, len(srvNames))
		for _, sn := range srvNames {
			sc := m.Servers[sn]
			bid := sc.EffectiveBrokerID(sn)
			row := repoServerRow{
				Name:      sn,
				Transport: sc.Transport,
				AuthTier:  sc.EffectiveAuthTier(),
				Account:   sc.Account,
				Enabled:   r.Servers[sn].Enabled,
			}
			if sc.Transport == "http" && row.AuthTier == "broker" {
				row.BrokerID = bid
				if bs, ok := brokerByID[bid]; ok {
					row.BrokerAlive = bs.Connected
					row.Killed = !bs.Enabled
					row.OAuthStatus = bs.EffectiveOAuthStatus()
				} else if brokerReachable {
					row.OAuthStatus = "unregistered"
				} else {
					row.OAuthStatus = "daemon_offline"
				}
			}
			rows = append(rows, row)
		}
		vendors := r.Vendors
		if vendors == nil {
			vendors = []string{}
		}
		repos = append(repos, repoRow{
			Slug:          slug,
			Path:          r.Path,
			Mount:         m.EffectiveMount(r),
			MountOverride: r.Mount,
			TrackOnly:     len(vendors) == 0,
			Vendors:       vendors,
			Servers:       rows,
		})
	}

	effectiveDefaultMount := m.DefaultMount
	if effectiveDefaultMount == "" {
		effectiveDefaultMount = "local_stub"
	}
	payload := map[string]any{
		"version":          version,
		"manifest_path":    *mPath,
		"default_mount":    effectiveDefaultMount,
		"central_dir":      filepath.Join(manifest.DefaultStateDir(), "rendered"),
		"broker_reachable": brokerReachable,
		"broker_transport": brokerTransport,
		"broker_url":       m.Broker.BaseURL,
		"cache":            cacheStats,
		"catalog":          catalog,
		"repos":            repos,
	}
	if *asJSON {
		return printJSON(payload)
	}
	fmt.Printf("mcpscope %s | daemon=%v (%s) | %d server(s) | %d repo(s)\n", version, brokerReachable, brokerTransport, len(catalog), len(repos))
	if cacheStats != nil {
		fmt.Printf("cache: entries=%d/%d hits=%d misses=%d coalesced=%d shadow=%d saved=%dB tier2=%v\n",
			cacheStats.Entries, cacheStats.MaxEntries, cacheStats.Hits, cacheStats.Misses, cacheStats.Coalesced, cacheStats.ShadowHits, cacheStats.BytesSaved, cacheStats.Tier2Enabled)
	}
	for _, r := range repos {
		fmt.Printf("\n%s (%s) [%s]\n", r.Slug, r.Path, strings.Join(r.Vendors, ","))
		for _, s := range r.Servers {
			state := "OFF"
			if s.Enabled {
				state = "ON"
			}
			if s.Killed {
				state += "/KILLED"
			}
			fmt.Printf("  - %-20s %-9s tier=%-14s oauth=%s\n", s.Name, state, s.AuthTier, s.OAuthStatus)
		}
	}
	return nil
}
