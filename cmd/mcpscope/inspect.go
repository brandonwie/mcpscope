package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"slices"
	"strings"
	"syscall"
	"time"

	"github.com/brandonwie/mcpscope/internal/audit"
	"github.com/brandonwie/mcpscope/internal/doctor"
	"github.com/brandonwie/mcpscope/internal/manifest"
	"github.com/brandonwie/mcpscope/internal/migrate"
	"github.com/brandonwie/mcpscope/internal/renderer"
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
		p := term.New(os.Stdout)
		p.Printf("Found %s in %s.\n", count(len(rep.Configs), "config file", "config files"), count(len(rep.RootsScanned), "folder", "folders"))
		rows := make([][]string, len(rep.Configs))
		for i, c := range rep.Configs {
			rows[i] = scanRow(p, c)
		}
		p.Table("  ", rows)
		if len(rows) > 0 {
			p.Printf("Connect a repository with: mcpscope adopt <folder>\n")
		}
		return nil
	}
}

func scanRow(p *term.Printer, c scanner.DiscoveredConfig) []string {
	var servers, notes []string
	for _, s := range c.Servers {
		servers = append(servers, s.Name)
	}
	if c.ForeignManager != "" {
		notes = append(notes, "written by "+c.ForeignManager)
	}
	if c.GitTracked {
		notes = append(notes, "tracked by Git")
	}
	if c.ContainsSecrets {
		notes = append(notes, "holds a key")
	}
	return []string{tilde(c.ConfigPath), agentName(c.Format), join(servers), p.Yellow(join(notes))}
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
		if err := addBlockedFiles(rep, m); err != nil {
			return err
		}
		if *asJSON {
			return printJSON(rep)
		}
		p := term.New(os.Stdout)
		if len(rep.Repos) == 0 {
			p.Printf("No repository is connected. Check one before you connect it: mcpscope audit <folder>\n")
			return nil
		}
		for _, r := range rep.Repos {
			p.Printf("%s  %s\n", p.Bold(r.Slug), p.Dim(tilde(r.RepoPath)))
			p.Printf("  %s\n", auditState(r, m.Repos[r.Slug]))
			var rows [][]string
			for _, c := range r.Conflicts {
				text := c.Message
				if c.Code == blockedFile {
					text += " " + c.Remediation
				}
				rows = append(rows, []string{mark(p, map[string]string{"critical": "fail", "warning": "warn"}[c.Severity]), agentName(c.Vendor), text})
			}
			p.Table("  ", rows)
		}
		p.Printf("%s, %s.\n", count(rep.Summary.CriticalCount, "problem", "problems"), count(rep.Summary.WarningCount, "warning", "warnings"))
		return nil
	}
}

const blockedFile = "blocked_file"

// addBlockedFiles adds the config files of connected repositories that MCPScope may not write any
// more, for example after a change by hand. They stop each switch that has to change them.
func addBlockedFiles(rep *audit.Report, m *manifest.Manifest) error {
	for i := range rep.Repos {
		r := &rep.Repos[i]
		if !r.InManifest || r.WorktreeOf != "" {
			continue
		}
		plan, err := renderer.Render(m, renderer.Options{RepoFilter: r.Slug, DryRun: true})
		if err != nil {
			return err
		}
		for _, a := range plan.Actions {
			if refused(a) {
				reason, repair := explain(m, a)
				r.Conflicts = append(r.Conflicts, audit.ShadowConflict{
					Severity: "critical", Code: blockedFile, Vendor: a.Vendor, RepoPath: r.RepoPath, RepoConfigPath: a.Path,
					Message: fmt.Sprintf("%s: %s.", tilde(a.Path), reason), Remediation: repair,
				})
				rep.Summary.CriticalCount++
			}
		}
	}
	return nil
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

// connectedState is for a repository that nobody has to connect any more.
func connectedState(r audit.RepoAudit, repo manifest.RepoConfig) string {
	if len(repo.Vendors) == 0 {
		return "Connected read only. MCPScope shows its servers and never writes to it."
	}
	switch r.MigrationState {
	case "proxied":
		return "Connected. Its servers go through MCPScope."
	case "shadowed":
		return "Connected, but the settings of an agent hold the same servers, so a server can load twice."
	case "clean":
		return "Connected, but its config files do not have its servers. Write them with: mcpscope render --repo " + r.Slug
	case "tracked_only":
		return "Connected, but Git tracks its config files, so MCPScope does not change them."
	}
	return "Connected. Its agents also have servers that do not go through MCPScope."
}

// auditState says what the state means and what to do next.
func auditState(r audit.RepoAudit, repo manifest.RepoConfig) string {
	if r.WorktreeOf != "" {
		return fmt.Sprintf("This is a worktree of %s. MCPScope already keeps its config files up to date.", r.WorktreeOf)
	}
	if r.InManifest {
		return connectedState(r, repo)
	}
	connect := "mcpscope adopt " + shellPath(r.RepoPath)
	switch r.MigrationState {
	case "proxied":
		return "Its servers go through MCPScope, but MCPScope does not know it. Connect it: " + connect
	case "shadowed":
		return "The global settings of an agent hold the same servers, so a server can load twice. Connect it with a backup: " + connect
	case "foreign_managed":
		return "Another tool writes its config files. Connect it read only: " + connect + " --shadow"
	case "tracked_only":
		return "Git tracks its config files, so MCPScope does not change them. Connect it read only: " + connect + " --shadow"
	case "unmanaged_direct":
		return "Its agents call the servers directly. Connect it with a backup: " + connect + " --takeover-foreign"
	}
	if slices.ContainsFunc(r.Sources, func(s audit.ScopeSource) bool { return s.Scope == "repo" && len(s.Servers) > 0 }) {
		return "It has only servers that MCPScope leaves as they are. Connect it with a backup: " + connect + " --takeover-foreign"
	}
	return "It has no MCP settings yet. Connect it: " + connect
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
		m, err := loadManifest(*path)
		if err != nil {
			return err
		}
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		rep := doctor.Run(ctx, m)
		for i := range rep.Checks { // without the service, no agent reaches a server
			if c := &rep.Checks[i]; c.Name == "broker.health" && c.Status != "ok" {
				c.Status, rep.OK = "fail", false
			}
		}
		if *asJSON {
			err = printJSON(rep)
		} else {
			printHealth(term.New(os.Stdout), rep)
		}
		if err == nil && !rep.OK {
			err = errors.New("the health check found a problem")
		}
		return err
	}
}

var checkNames = map[string]string{
	"manifest.validate": "manifest", "broker.config": "service", "broker.health": "service", "broker.servers": "servers",
	"render.drift": "config files", "codex.trust": "Codex", "claude.needs_auth_cache": "Claude Code",
}

func printHealth(p *term.Printer, rep *doctor.Report) {
	rows, counts := make([][]string, len(rep.Checks)), map[string]int{}
	for i, c := range rep.Checks {
		name := checkNames[c.Name]
		if name == "" {
			name = strings.TrimPrefix(c.Name, "broker.server.")
		}
		rows[i] = []string{mark(p, c.Status), name, c.Detail}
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
			rows[i] = []string{b.ID, localTime(b.CreatedAt), aboutRepo(*stateDir, b), p.Dim(note)}
		}
		p.Table("", rows)
		p.Printf("Put the files of one back with: mcpscope restore <backup-id>\n")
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
