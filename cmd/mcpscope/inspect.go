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
	"github.com/brandonwie/mcpscope/internal/failure"
	"github.com/brandonwie/mcpscope/internal/manifest"
	"github.com/brandonwie/mcpscope/internal/migrate"
	"github.com/brandonwie/mcpscope/internal/scanner"
	"github.com/brandonwie/mcpscope/internal/term"
)

func setupScan(fs *flag.FlagSet) action {
	depth := fs.Int("depth", 4, "how many `levels` of folders to look into")
	allow := "allow a scan of the whole home folder"
	if goos == "darwin" {
		allow += "; macOS then asks for permissions"
	}
	allowHome := fs.Bool("allow-home", false, allow)
	asJSON := jsonFlag(fs)
	return func(args []string) error {
		if *depth < 1 {
			return usagef("--depth starts at 1, which is the folder and those directly in it")
		}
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
	manager := c.ForeignManager
	if manager == "" && slices.ContainsFunc(c.Servers, func(s scanner.DiscoveredServer) bool { return s.AlreadyBrokered }) {
		manager = "mcpscope" // there is no mark of MCPScope in the file of OpenCode
	}
	if manager != "" {
		notes = append(notes, "written by "+map[string]string{"b3": "B3", "mcpscope": "MCPScope"}[manager])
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
		target, err := oneOf(args, "repo", *repo)
		if err != nil {
			return err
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
		gone := migrate.AddLost(rep, m, target == "", migrate.UnfinishedChanges("", *path)...)
		if *asJSON {
			return printJSON(rep)
		}
		p := term.New(os.Stdout)
		if len(rep.Repos)+len(gone) == 0 {
			p.Printf("No repository is connected. Check one before you connect it: mcpscope audit <folder>\n")
			return nil
		}
		list := func(conflicts []audit.ShadowConflict) {
			var rows [][]string
			for _, c := range conflicts {
				rows = append(rows, []string{mark(p, map[string]string{"critical": "fail", "warning": "warn"}[c.Severity]), agentName(c.Vendor), c.Message})
				if c.Remediation != "" {
					rows = append(rows, []string{"", "", c.Remediation})
				}
			}
			p.Table("  ", rows)
		}
		for _, r := range rep.Repos {
			p.Printf("%s  %s\n  %s\n", p.Bold(r.Slug), p.Dim(tilde(r.RepoPath)), r.Explanation)
			if next := nextStep(m, r); next != "" {
				p.Printf("  Next: %s\n", next)
			}
			list(r.Conflicts)
		}
		list(gone)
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
	if strings.Contains(r.Explanation, "`mcpscope ") {
		return ""
	}
	switch r.RecommendedAction {
	case "adopt", "adopt_with_backup":
		if r.RequiresTakeover {
			return r.Again
		}
		return connect
	case "track_only":
		return connect + " --shadow"
	case "verify":
		if len(r.Conflicts) > 0 { // each one names its own step
			return ""
		}
		servers := m.Repos[r.Slug].Servers
		for _, server := range slices.Sorted(maps.Keys(servers)) {
			if notOn(m, r.Slug, server) == nil && migrate.CanVerify(m.Servers[server], servers[server]) {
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
		failed := func(err error) error { // the check could not start
			if *asJSON { // like every other check that fails
				err = errors.Join(printJSON(failedVerify(m, slug, args, err)), err)
			}
			return err
		}
		if err == nil {
			err = notOn(m, slug, args[1])
		}
		if err != nil {
			return failed(err)
		}
		// A person starts the service first, when it has a part in it. The JSON also has the config files then.
		if !*asJSON && migrate.CanVerify(m.Servers[args[1]], m.Repos[slug].Servers[args[1]]) {
			if _, err := askService(*path); err != nil {
				return err
			}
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
			return failed(err)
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
func failedVerify(m *manifest.Manifest, slug string, args []string, reason error) migrate.VerifyReport {
	server := args[1]
	path, _ := manifest.ExpandHome(m.Repos[slug].Path)
	if slug == "" { // no repository is connected there; version 0.3 answered that too
		path, _ = filepath.Abs(args[0])
		slug = filepath.Base(path)
	}
	return migrate.VerifyReport{
		Verdict: "FAILED", RepoSlug: slug, RepoPath: path, Server: server, BrokerID: m.Servers[server].EffectiveBrokerID(server),
		VendorChecks: []migrate.VendorConfigCheck{}, Failures: []string{reason.Error()}, Warnings: []string{}, Conflicts: []audit.ShadowConflict{},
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
	add := func(ok bool, what, detail, shown string) {
		status := "ok"
		if !ok {
			status = "fail"
			failed = append(failed, detail)
		}
		rows = append(rows, []string{mark(p, status), what, shown})
	}
	for _, v := range rep.VendorChecks {
		add(v.OK, agentName(v.Vendor), v.Detail, v.Detail)
	}
	if probe := rep.LiveProbe; probe != nil {
		shown := fmt.Sprintf("%s in %d ms", count(probe.UpstreamToolCount, "tool", "tools"), probe.LatencyMS)
		if probe.Error != "" {
			shown = failure.Server{Name: rep.Server}.Explain(probe.Error).String()
			if words, own := strings.CutPrefix(failure.Clean(probe.Error), "MCPScope: "); own { // the service explained it already
				shown = words
			}
		}
		add(probe.Error == "", "test call", probe.Error, shown)
	}
	if kt := rep.KillTest; kt != nil {
		add(kt.Passed, "pause test", kt.Detail, kt.Detail)
	}
	p.Table("  ", rows)
	for _, w := range rep.Warnings {
		p.Printf("  %s  %s\n", mark(p, "warn"), verdictWords(rep, w))
	}
	for _, f := range rep.Failures {
		if !slices.ContainsFunc(failed, func(detail string) bool { return strings.Contains(f, detail) }) {
			p.Printf("  %s  %s\n", mark(p, "fail"), verdictWords(rep, f))
		}
	}
}

// verdictWords says for a person what a check found. The report keeps its own texts, because the app
// and scripts read them.
func verdictWords(rep *migrate.VerifyReport, text string) string {
	srv, render := failure.Server{Name: rep.Server}, "Write its config files again with: mcpscope render --repo "+rep.RepoSlug
	switch {
	case strings.HasSuffix(text, "(kill switch ON)"):
		return srv.Blocked(failure.Paused, "").String()
	case strings.Contains(text, " requires sign-in ("):
		return srv.Blocked(failure.SignedOut, "").String()
	case strings.Contains(text, " is missing a vaulted header secret "):
		return srv.Blocked(failure.KeyMissing, "").String()
	case strings.HasSuffix(text, " is not registered in daemon"):
		return "The service does not know " + rep.Server + " yet" + restartHint()
	case strings.HasPrefix(text, "read local token: "):
		return "MCPScope cannot read the local key of its service" + restartHint()
	case strings.HasPrefix(text, "loopback endpoint returned 0"):
		return rep.Server + " has no tools"
	case strings.HasPrefix(text, "loopback endpoint missing"), strings.HasPrefix(text, "unexpected MCP serverInfo"):
		return "Another program answers at the address of MCPScope. Look for it with: mcpscope doctor"
	case strings.HasPrefix(text, "mcpscope_list does not include"):
		return "The service does not offer " + rep.Server + " in " + rep.RepoSlug + " yet. " + render
	case strings.Contains(text, " uses a legacy unscoped broker endpoint"):
		agent, _, _ := strings.Cut(text, " ")
		return agentName(agent) + " uses an address of an older version. " + render
	case strings.HasPrefix(text, "repo is in Track-Only mode"):
		return rep.RepoSlug + " is connected read only, so its agents have no entries of MCPScope"
	}
	for _, c := range rep.Conflicts {
		if c.Message == text && slices.Contains([]string{"codex_does_not_start", "own_key_in_codex", "off_in_codex"}, c.Code) {
			return text + " " + c.Remediation
		}
	}
	return text
}

func setupDoctor(fs *flag.FlagSet) action {
	path := manifestFlag(fs)
	asJSON := jsonFlag(fs)
	return func([]string) error {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		rep := doctor.RunFile(ctx, *path)
		for i := range rep.Checks { // without the service, no agent reaches a server
			if c := &rep.Checks[i]; c.Name == "broker.health" && !rep.BrokerReachable {
				c.Status, rep.OK = "fail", false
			}
		}
		if s, err := getServiceStatus(); err == nil && s.lostProgram() {
			after := 1 + slices.IndexFunc(rep.Checks, func(c doctor.CheckResult) bool { return c.Name == "broker.health" })
			rep.Checks = slices.Insert(rep.Checks, after, doctor.CheckResult{
				Name: "service.program", Status: "warn", Detail: "missing: " + s.ServiceBinary,
				Message:     "The service does not start again after a restart of this computer, because its program is gone: " + tilde(s.ServiceBinary) + ".",
				Remediation: "Repair it with: mcpscope service install",
			})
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
	"change.stopped":    "changes",
	"manifest.validate": "settings", "vault.open": "key store", "vault.save": "key store", "broker.config": "service", "broker.health": "service", "service.program": "service", "broker.servers": "servers",
	"render.drift": "config files", "render.lost": "config files", "render.left": "config files", "render.published": "config files",
	"render.two_writers": "config files", "codex.servers": "Codex", "codex.trust": "Codex", "codex.start": "Codex", "claude.needs_auth_cache": "Claude Code", "t3code.servers": "T3 Code",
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
