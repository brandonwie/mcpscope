package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"maps"
	"os"
	"os/signal"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"time"

	"github.com/brandonwie/mcpscope/internal/audit"
	"github.com/brandonwie/mcpscope/internal/doctor"
	"github.com/brandonwie/mcpscope/internal/manifest"
	"github.com/brandonwie/mcpscope/internal/migrate"
	"github.com/brandonwie/mcpscope/internal/scanner"
	"github.com/brandonwie/mcpscope/internal/term"
)

func setupScan(fs *flag.FlagSet) action {
	depth := fs.Int("depth", 4, "how many `levels` of folders to look into")
	allowHome := fs.Bool("allow-home", false, "allow a scan of the whole home folder; macOS then asks for permissions")
	asJSON := jsonFlag(fs)
	return func(args []string) error {
		rep, err := scanner.ScanRoots(args, scanner.Options{MaxDepth: *depth, AllowHome: *allowHome})
		if err != nil {
			return err
		}
		if *asJSON {
			return printJSON(rep)
		}
		printScan(term.New(os.Stdout), rep)
		return nil
	}
}

// printScan shows the files below the folder to connect: MCPScope connects only whole
// repositories, and their worktrees with them.
func printScan(p *term.Printer, rep *scanner.ScanReport) {
	p.Printf("Found %s in %s.\n", count(len(rep.Configs), "config file", "config files"), count(len(rep.RootsScanned), "folder", "folders"))
	files, repos := map[string][][]string{}, []string{}
	for _, c := range rep.Configs {
		folder := c.MainWorktree
		if folder == "" {
			folder = c.RepoRoot
		} else if files[folder] == nil {
			repos = append(repos, folder)
		}
		files[folder] = append(files[folder], scanRow(p, folder, c))
	}
	for _, folder := range slices.Sorted(maps.Keys(files)) {
		note := ""
		if !slices.Contains(repos, folder) {
			note = "  not in Git"
		}
		p.Printf("%s%s\n", p.Bold(tilde(folder)), p.Yellow(note))
		p.Table("  ", files[folder])
	}
	for _, w := range rep.Warnings {
		p.Printf("%s\n", w)
	}
	switch {
	case len(repos) == 1:
		p.Printf("Connect it with: mcpscope adopt %s\n", shellPath(repos[0]))
	case len(repos) > 1:
		p.Printf("Connect one of these repositories with: mcpscope adopt <folder>\n")
	case len(files) > 0:
		p.Printf("MCPScope connects Git repositories. Look at any other folder with: mcpscope adopt <folder> --shadow\n")
	}
}

func scanRow(p *term.Printer, folder string, c scanner.DiscoveredConfig) []string {
	file := tilde(c.ConfigPath) // a worktree can be outside of the main folder
	if rel, below := strings.CutPrefix(c.ConfigPath, folder+string(filepath.Separator)); below {
		file = rel
	}
	var servers, notes []string
	for _, s := range c.Servers {
		servers = append(servers, s.Name)
	}
	if c.ParseError != "" {
		notes = append(notes, "has a mistake: "+c.ParseError)
	}
	if c.ForeignManager != "" {
		notes = append(notes, "written by "+map[string]string{"b3": "B3", "mcpscope": "MCPScope"}[c.ForeignManager])
	}
	if c.GitTracked {
		notes = append(notes, "shared in Git")
	}
	if c.ContainsSecrets {
		notes = append(notes, "holds a key")
	}
	return []string{file, agentName(c.Format), join(servers), p.Yellow(join(notes))}
}

func setupAudit(fs *flag.FlagSet) action {
	path := manifestFlag(fs)
	repo := fs.String("repo", "", "the `repo`, by name or path; the same as the argument")
	asJSON := jsonFlag(fs)
	return func(args []string) error {
		target := *repo
		if target == "" && len(args) > 0 {
			target = args[0]
		}
		m, err := loadOrNew(*path) // an audit also works before there is a manifest
		if err != nil {
			return err
		}
		if target != "" {
			if target, err = auditFolder(m, target); err != nil {
				return err
			}
		}
		rep, err := audit.Run(audit.Options{RepoPath: target, Manifest: m})
		if err != nil {
			return err
		}
		audit.AddBlockedFiles(rep, m)
		if *asJSON {
			return printJSON(rep)
		}
		p := term.New(os.Stdout)
		if len(rep.Repos) == 0 {
			p.Printf("No repository is connected. Check one before you connect it: mcpscope audit <folder>\n")
			return nil
		}
		for _, r := range rep.Repos {
			p.Printf("%s  %s\n  %s\n", p.Bold(r.Slug), p.Dim(tilde(r.RepoPath)), r.Explanation)
			if next := nextStep(m, r); next != "" {
				p.Printf("  Next: %s\n", next)
			}
			var rows [][]string
			for _, c := range r.Conflicts {
				rows = append(rows, []string{mark(p, map[string]string{"critical": "fail", "warning": "warn"}[c.Severity]), agentName(c.Vendor), c.Message})
				if c.Remediation != "" {
					rows = append(rows, []string{"", "", c.Remediation})
				}
			}
			p.Table("  ", rows)
		}
		p.Printf("%s, %s.\n", count(rep.Summary.CriticalCount, "problem", "problems"), count(rep.Summary.WarningCount, "warning", "warnings"))
		return nil
	}
}

// auditFolder returns the folder of a repository that a person named. It does not have to be
// connected yet.
func auditFolder(m *manifest.Manifest, ref string) (string, error) {
	repo, connected := m.Repos[ref]
	if connected {
		ref = repo.Path
	}
	dir, err := repoFolder(ref)
	if err != nil && !connected && len(m.Repos) > 0 && !strings.ContainsAny(ref, "/.~") {
		return "", unknownRepo(m, ref) // a mistyped name
	}
	return dir, err
}

// nextStep is the command that a review leads to, or "" when the text says enough.
func nextStep(m *manifest.Manifest, r audit.RepoAudit) string {
	connect := "mcpscope adopt " + shellPath(r.RepoPath)
	main := r.MainWorktree
	home, _ := os.UserHomeDir()
	switch r.RecommendedAction {
	case "adopt", "adopt_with_backup":
		if r.RequiresTakeover {
			connect += " --takeover-foreign"
		}
		return connect
	case "track_only":
		return connect + " --shadow"
	case "verify":
		if r.MigrationState != "proxied" || len(r.Conflicts) > 0 { // the text or the conflict names another step
			return ""
		}
		for _, server := range slices.Sorted(maps.Keys(m.Repos[r.Slug].Servers)) {
			if notOn(m, r.Slug, server) == nil {
				return "mcpscope verify " + r.Slug + " " + server
			}
		}
		return ""
	}
	// It is a part of a repository or one of its worktrees.
	if r.InManifest || r.WorktreeOf != "" || main == "" || main == r.RepoPath || sameFolder(main, home) {
		return ""
	}
	switch owner := connectedAt(m, main); {
	case owner == "":
		return "mcpscope adopt " + shellPath(main)
	case r.GitRoot == r.RepoPath && len(m.Repos[owner].Vendors) > 0:
		return connect + " --confirm worktree"
	}
	return ""
}

func setupVerify(fs *flag.FlagSet) action {
	path := manifestFlag(fs)
	killTest := fs.Bool("kill-test", false, "also pause the server for a moment, to prove that a pause works")
	asJSON := jsonFlag(fs)
	return func(args []string) error {
		m, err := loadServer(*path, args[1])
		if err != nil {
			return err
		}
		slug, err := findRepo(m, args[0])
		if err != nil {
			return err
		}
		if err := notOn(m, slug, args[1]); err != nil {
			if *asJSON { // like every other check that fails
				err = errors.Join(printJSON(failedVerify(m, slug, args[1], err)), err)
			}
			return err
		}
		// The pause test allows the server again before it returns, so a signal must not end the
		// command at once. A second one does.
		stopped, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
		defer stop()
		defer context.AfterFunc(stopped, func() {
			stop()
			warn("Stopping. This can take a few seconds.\n")
		})()
		ctx, cancel := context.WithTimeout(stopped, 30*time.Second)
		defer cancel()
		rep, err := migrate.Verify(ctx, migrate.VerifyOptions{ManifestPath: *path, RepoRef: slug, Server: args[1], KillTest: *killTest})
		if stopped.Err() != nil {
			return stoppedVerify(rep, args[1])
		}
		if err != nil {
			return err
		}
		if *asJSON {
			err = printJSON(rep)
		} else {
			printVerdict(term.New(os.Stdout), rep)
		}
		if err == nil && !rep.OK {
			err = fmt.Errorf("%s does not reach %s", rep.RepoSlug, rep.Server)
		}
		return err
	}
}

// notOn says why the agents of a repository do not have a server, or returns nil when they do.
func notOn(m *manifest.Manifest, slug, server string) error {
	if err := notServed(m, slug, server); err != nil {
		return err
	}
	if !m.Repos[slug].Servers[server].Enabled {
		return fmt.Errorf("%s is off in %s. Turn it on with: mcpscope on %s --repo %s", server, slug, server, slug)
	}
	return nil
}

// failedVerify is the report of a check that did not have to start.
func failedVerify(m *manifest.Manifest, slug, server string, reason error) migrate.VerifyReport {
	path, _ := manifest.ExpandHome(m.Repos[slug].Path)
	return migrate.VerifyReport{
		Verdict: "FAILED", RepoSlug: slug, RepoPath: path, Server: server, BrokerID: m.Servers[server].EffectiveBrokerID(server),
		VendorChecks: []migrate.VendorConfigCheck{}, Failures: []string{reason.Error()}, Warnings: []string{},
	}
}

// stoppedVerify says how an interrupted check left the server.
func stoppedVerify(rep *migrate.VerifyReport, server string) error {
	if rep == nil || rep.KillTest == nil {
		return errors.New("stopped before the end")
	}
	if !rep.KillTest.RestoredEnabled {
		return fmt.Errorf("stopped, and %s is still paused. Allow it again with: mcpscope resume %s", server, server)
	}
	return fmt.Errorf("stopped before the end. The pause test allowed %s again", server)
}

func printVerdict(p *term.Printer, rep *migrate.VerifyReport) {
	if rep.OK {
		p.Printf("%s reaches %s.\n", rep.RepoSlug, rep.Server)
	}
	var rows [][]string
	var failed []string // the details in the rows, which rep.Failures repeats
	add := func(ok bool, what, detail string) {
		status := "ok"
		if !ok {
			status = "fail"
			failed = append(failed, detail)
		}
		rows = append(rows, []string{mark(p, status), what, detail})
	}
	for _, v := range rep.VendorChecks {
		add(v.OK, agentName(v.Vendor), v.Detail)
	}
	if probe := rep.LiveProbe; probe != nil {
		detail := fmt.Sprintf("%s in %d ms", count(probe.UpstreamToolCount, "tool", "tools"), probe.LatencyMS)
		if probe.Error != "" {
			detail = probe.Error
		}
		add(probe.Error == "", "test call", detail)
	}
	if kt := rep.KillTest; kt != nil {
		add(kt.Passed, "pause test", kt.Detail)
	}
	p.Table("  ", rows)
	for _, w := range rep.Warnings {
		p.Printf("  %s  %s\n", mark(p, "warn"), w)
	}
	for _, f := range rep.Failures {
		if !slices.ContainsFunc(failed, func(detail string) bool { return strings.Contains(f, detail) }) {
			p.Printf("  %s  %s\n", mark(p, "fail"), f)
		}
	}
}

func setupDoctor(fs *flag.FlagSet) action {
	path := manifestFlag(fs)
	asJSON := jsonFlag(fs)
	return func([]string) error {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		rep := doctor.RunFile(ctx, *path)
		for i := range rep.Checks { // without the service, no agent reaches a server
			if c := &rep.Checks[i]; c.Name == "broker.health" && c.Status != "ok" {
				c.Status, rep.OK = "fail", false
			}
		}
		if *asJSON {
			if err := printJSON(rep); err != nil {
				return err
			}
		} else {
			printHealth(term.New(os.Stdout), rep)
		}
		if !rep.OK {
			return errors.New("the health check found a problem")
		}
		return nil
	}
}

var checkNames = map[string]string{
	"manifest.validate": "settings", "broker.config": "service", "broker.health": "service", "broker.servers": "servers",
	"render.drift": "config files", "codex.trust": "Codex", "claude.needs_auth_cache": "Claude Code",
}

func printHealth(p *term.Printer, rep *doctor.Report) {
	rows, counts := [][]string{}, map[string]int{}
	for _, c := range rep.Checks {
		name := checkNames[c.Name]
		if name == "" {
			name = strings.TrimPrefix(c.Name, "broker.server.")
		}
		rows = append(rows, []string{mark(p, c.Status), name, c.Message})
		if c.Remediation != "" {
			rows = append(rows, []string{"", "", c.Remediation})
		}
		counts[c.Status]++
	}
	p.Table("", rows)
	if counts["fail"]+counts["warn"] == 0 {
		p.Printf("Everything is healthy.\n")
		return
	}
	p.Printf("%s, %s.\n", count(counts["fail"], "problem", "problems"), count(counts["warn"], "warning", "warnings"))
}

func setupBackups(fs *flag.FlagSet) action {
	stateDir := stateDirFlag(fs)
	asJSON := jsonFlag(fs)
	return func([]string) error {
		list, err := migrate.ListBackups(*stateDir)
		if err != nil {
			return err
		}
		if *asJSON {
			return printJSON(list)
		}
		p := term.New(os.Stdout)
		if len(list) == 0 {
			p.Printf("There are no backups. MCPScope makes one before it changes a config file.\n")
			return nil
		}
		rows := make([][]string, len(list))
		for i, b := range list {
			note := ""
			if b.RestoredAt != "" {
				note = "restored " + localTime(b.RestoredAt)
			}
			rows[i] = []string{b.ID, localTime(b.CreatedAt), changeOf(b), p.Dim(note)}
		}
		p.Table("", rows)
		p.Printf("Take one of these changes back with: mcpscope restore <backup-id>\n")
		return nil
	}
}

// localTime shows a stored UTC time as the clock on the wall shows it.
func localTime(stamp string) string {
	t, err := time.Parse(time.RFC3339, stamp)
	if err != nil {
		return stamp
	}
	return t.Local().Format("2006-01-02 15:04")
}
