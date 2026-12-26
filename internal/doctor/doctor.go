// Package doctor checks whether everything is in place that agents need to reach their servers.
package doctor

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/brandonwie/mcpscope/internal/audit"
	"github.com/brandonwie/mcpscope/internal/manifest"
	"github.com/brandonwie/mcpscope/internal/migrate"
	"github.com/brandonwie/mcpscope/internal/oauth"
	"github.com/brandonwie/mcpscope/internal/renderer"
	"github.com/brandonwie/mcpscope/internal/status"
	"github.com/brandonwie/mcpscope/internal/t3code"
	"github.com/brandonwie/mcpscope/internal/words"
)

// CheckResult is one finding of the health check. Message and Remediation are for people. Name and
// Status are fixed words for programs, and Detail has the technical words for a bug report.
type CheckResult struct {
	Name        string `json:"name"`
	Status      string `json:"status"` // "ok" | "warn" | "fail"
	Detail      string `json:"detail"`
	Message     string `json:"message"`
	Remediation string `json:"remediation,omitempty"` // what a person can do about it
}

// Report aggregates all doctor checks.
type Report struct {
	BrokerReachable bool          `json:"-"`
	OK              bool          `json:"ok"`
	Checks          []CheckResult `json:"checks"`
}

func (r *Report) add(c CheckResult) {
	r.OK = r.OK && c.Status != "fail"
	r.Checks = append(r.Checks, c)
}

// RunFile reads the settings file and runs all checks. A file that MCPScope cannot use is a finding
// like any other, so callers always have a report to show.
func RunFile(ctx context.Context, path string) *Report {
	m, err := manifest.Load(path)
	if err == nil {
		rep := Run(ctx, m)
		rep.checkStopped(path)
		return rep
	}
	rep := &Report{OK: true, Checks: []CheckResult{}}
	rep.add(badSettings(path, err))
	return rep
}

// Run checks the settings, the service and its servers, the config files in the repositories, and
// what Codex, Claude Code and T3 Code have set for them.
func Run(ctx context.Context, m *manifest.Manifest) *Report {
	rep := &Report{OK: true, Checks: []CheckResult{}}
	if err := m.Validate(); err != nil {
		rep.add(CheckResult{"manifest.validate", "fail", err.Error(), "MCPScope's settings file is damaged: " + err.Error() + ".", "Correct the file."})
		return rep
	}
	counts := fmt.Sprintf("%d servers, %d repos", len(m.Servers), len(m.Repos))
	rep.add(CheckResult{"manifest.validate", "ok", counts, fmt.Sprintf("The settings file is fine. Servers: %d, repositories: %d.", len(m.Servers), len(m.Repos)), ""})
	rep.checkService(ctx, m)
	outdated := rep.checkFiles(m)
	rep.checkLost(m)
	rep.checkCodexServers(m)
	rep.checkCodexTrust(m)
	rep.checkCodexStart(m, outdated)
	rep.checkClaudeCache()
	rep.checkT3Code(m)
	return rep
}

// checkKeyStore finds out why a service does not start, which only its log says, or why it saves nothing. It
// reports whether a service can start with this key store.
func (r *Report) checkKeyStore(running bool) bool {
	d := oauth.FindDamage("")
	found := func(name, result, effect string) {
		if d.Hidden { // from this program, and not from the service
			result, effect = "warn", "."
		}
		r.add(CheckResult{name, result, d.Err.Error(), d.Why + effect, d.Way + ": " + d.Command})
	}
	switch {
	case d.Err != nil && running:
		found("vault.open", "fail", ". "+status.GoesOn)
	case d.Err != nil:
		found("vault.open", "fail", ", so the service does not start.")
	default:
		r.add(CheckResult{"vault.open", "ok", "the encrypted store opens", "MCPScope can open its key store.", ""})
		if d = oauth.CannotSave(""); d.Err != nil {
			found("vault.save", "warn", ", so nobody can sign in or save a key.")
		}
		return true
	}
	return d.Hidden
}

// badSettings says why MCPScope cannot use its settings file, and the way back.
func badSettings(path string, err error) CheckResult {
	file := words.Path(path)
	c := CheckResult{Name: "manifest.validate", Status: "fail", Detail: err.Error()}
	saved, when := savedSettings(path)
	theCopy := fmt.Sprintf("the copy from %s (later changes are lost): cp %s %s", when, words.ShellPath(saved), words.ShellPath(path))
	damaged := "MCPScope's settings file " + file + " is damaged"
	switch {
	case manifest.LegacyHomePending(path):
		c.Message, c.Remediation = "The settings are still in the folders of an older version.", "Move them with: mcpscope migrate-home"
	case errors.Is(err, manifest.ErrNewer):
		c.Message, c.Remediation = "MCPScope's settings file "+file+" is from a newer MCPScope.", "Open the newer one again, or update this one. Nothing is lost."
	case errors.Is(err, os.ErrPermission):
		c.Message, c.Remediation = "MCPScope is not allowed to read its settings file "+file+".", "Give your user the right to read and write it."
	case errors.Is(err, os.ErrNotExist) && saved != "":
		c.Message, c.Remediation = "MCPScope's settings file "+file+" is gone.", "Put back "+theCopy
	case errors.Is(err, os.ErrNotExist) && path == manifest.DefaultManifestPath():
		c.Message, c.Remediation = "There is no settings file yet at "+file+".", "Make one with: mcpscope init"
	case errors.Is(err, os.ErrNotExist): // init would not make this one
		c.Message, c.Remediation = "There is no settings file at "+file+".", "Check the path after --manifest."
	case saved == "":
		c.Message, c.Remediation = damaged+words.Damage(path, err)+".", "Correct the file. MCPScope has no backup of it."
	default:
		c.Message, c.Remediation = damaged+words.Damage(path, err)+".", "Correct the file, or put back "+theCopy
	}
	if errors.Is(err, os.ErrNotExist) {
		if copy := manifest.DamagedCopy(path); copy != "" {
			c.Message += " An earlier start over kept a damaged settings file at " + words.Path(copy) + ". Check it for changes you need."
		}
	}
	return c
}

// savedSettings returns the newest copy of the settings file in the backups that MCPScope can read,
// and when it was made. Restoring the backup itself would also take back a connect or an import.
func savedSettings(path string) (saved, when string) {
	state := manifest.DefaultStateDir()
	backups, _ := migrate.ListBackups(state)
	path, _ = filepath.Abs(path)
	for _, b := range backups {
		for _, item := range b.Items {
			if item.Kind != "manifest" || item.OriginalPath != path {
				continue
			}
			copies := []string{item.SnapshotRel} // from before the change
			if b.CompletedAt != "" {
				copies = []string{item.AfterRel, item.SnapshotRel}
			}
			for _, rel := range copies {
				saved = filepath.Join(manifest.BackupsDir(state), b.ID, rel)
				if _, err := manifest.Load(saved); rel != "" && err == nil {
					at, _ := time.Parse(time.RFC3339, b.CreatedAt)
					return saved, at.Local().Format("2006-01-02 15:04")
				}
			}
		}
	}
	return "", ""
}

// checkFiles compares the config files with the settings. The message names everything that is wrong,
// the worst first, and the remediation is the first step. It returns the files that a render repairs.
func (r *Report) checkFiles(m *manifest.Manifest) (repairs []string) {
	rep, err := renderer.Render(m, renderer.Options{CheckOnly: true})
	if err != nil {
		next := "See what you can do with: mcpscope audit"
		if errors.Is(err, renderer.ErrRecord) { // the review stops there too, and the message has the repair
			next = "Then check again with: mcpscope doctor"
		}
		r.add(CheckResult{"render.drift", "fail", err.Error(), "MCPScope could not check the config files: " + err.Error() + ".", next})
		return nil
	}
	var blocked, changed, outdated, refused, starts, gone found
	for _, a := range rep.Actions {
		file, folder := words.Path(a.Path), words.ShellPath(m.Repos[a.Repo].Path)
		switch {
		case a.Status == "refused_drift" && !a.Exposed:
			// The review knows whether connecting again repairs this file.
			if review := look(m, a.Repo); review.InTheWay == "" {
				changed.add(file, review.Again)
			} else if blocked.add(file, "In "+folder+": "+review.InTheWay); len(blocked.commands) > 1 {
				blocked.commands = blocked.commands[:1] // people repair one repository after the other
			}
		case a.Status == "drift" && a.Exposed: // The file itself is right.
			outdated.add(file+" ("+a.Detail+")", "mcpscope render")
		case a.Status == "drift":
			outdated.add(file, "mcpscope render")
			repairs = append(repairs, a.Path)
		case strings.HasPrefix(a.Status, "refused"), a.Exposed:
			refused.add(file+" ("+a.Detail+")", "mcpscope audit "+folder)
		case a.Starts:
			starts.add(file+" ("+a.Detail+")", "")
		case a.Status == "two_writers":
			r.add(CheckResult{"render.two_writers", "warn", "another access token in the config files of " + a.Repo, file + ": " + a.Detail + ".", a.Advice()})
		case a.Status == "skipped_missing":
			gone.add(a.Repo, "mcpscope remove-repo "+a.Repo)
		}
	}
	c := CheckResult{"render.drift", "ok", "all managed repo/worktree attachments match manifest", "All config files are up to date.", ""}
	for _, g := range []struct {
		found
		status, detail, message, remediation string
	}{
		{blocked, "fail", "managed attachment changed outside MCPScope, inspect before rendering",
			"Somebody changed files, so that MCPScope cannot write them any more: %s.", ""},
		{changed, "fail", "managed attachment changed outside MCPScope, inspect before rendering",
			"Somebody changed files that MCPScope wrote, so it leaves them alone: %s.", "Look at them, then let MCPScope write them again after a backup: "},
		{outdated, "fail", "rendered per-repo configs drifted from manifest; run `mcpscope render`",
			"Some config files are out of date: %s.", "Write them again with: "},
		{refused, "warn", "one or more target paths are foreign-managed or git-tracked",
			"MCPScope does not write some files: %s.", "See what you can do with: "},
		{starts, "warn", "an agent still starts a server that is off",
			"An agent still starts a server that MCPScope does not give it: %s.", ""},
		{gone, "warn", "repository directory not found on this host",
			"The folder of a connected repository is gone: %s.", "If you moved it, connect it in its new place. Take the old one off the list with: "},
	} {
		if len(g.names) == 0 {
			continue
		}
		message := fmt.Sprintf(g.message, words.Some(g.names))
		if c.Status != "ok" {
			c.Message += " " + message
			continue
		}
		c = CheckResult{"render.drift", g.status, g.detail, message, g.remediation + words.Some(g.commands)}
	}
	r.add(c)
	return repairs
}

// checkLost names servers of the user that went away with a config file: see internal/migrate/lost.go. It also names
// places where the access token stays, or where it can go, that Git does not show.
func (r *Report) checkLost(m *manifest.Manifest) {
	var notes []string
	list := migrate.Lost(m, "")
	for _, lost := range list {
		notes = append(notes, lost.Note)
	}
	if len(list) > 0 {
		r.add(CheckResult{"render.lost", "warn", "config files with servers of their owner were replaced or deleted", strings.Join(notes, " "), list[0].Repair})
	}
	for _, left := range migrate.LeftFolders(m, "") {
		r.add(CheckResult{"render.left", "warn", "entries of MCPScope in a folder that is not connected: " + left.Path, left.Note, left.Repair})
	}
	for _, slug := range slices.Sorted(maps.Keys(m.Repos)) {
		if note, repair := renderer.Published(m, slug, renderer.Options{}); note != "" {
			r.add(CheckResult{"render.published", "warn", "npm publish would send the access token: " + slug, note, repair})
		}
	}
}

// checkStopped names each change that somebody stopped in the middle, when it left something to do. Its own report never
// came, and the config files can be fine without what it took.
func (r *Report) checkStopped(path string) {
	for _, u := range migrate.UnfinishedChanges("", path) {
		r.add(CheckResult{"change.stopped", "warn", "a change was stopped in the middle", u.Note, u.Repair})
	}
}

// look reviews a connected folder.
func look(m *manifest.Manifest, slug string) audit.RepoAudit {
	rep, err := audit.Run(audit.Options{RepoPath: m.Repos[slug].Path, Manifest: m})
	if err != nil || len(rep.Repos) == 0 {
		return audit.RepoAudit{Again: "mcpscope audit " + words.ShellPath(m.Repos[slug].Path)}
	}
	return rep.Repos[0]
}

// found collects what has the same problem, and the commands that help, each only once.
type found struct{ names, commands []string }

func (f *found) add(name, command string) {
	if !slices.Contains(f.names, name) {
		f.names = append(f.names, name)
	}
	if !slices.Contains(f.commands, command) {
		f.commands = append(f.commands, command)
	}
}

// checkCodexTrust finds the connected folders whose settings Codex ignores.
func (r *Report) checkCodexTrust(m *manifest.Manifest) {
	config := audit.CodexSettings()
	raw, err := os.ReadFile(config)
	trust, mistake := audit.ReadCodexTrust(string(raw))
	var used bool
	var untrusted, open []string
	var clashes []renderer.CodexClash // servers because of which Codex would not start there
	for _, slug := range slices.Sorted(maps.Keys(m.Repos)) {
		repo := m.Repos[slug]
		if !slices.Contains(repo.Vendors, "codex") {
			continue
		}
		used = true
		root, ok := folder(repo)
		if !ok {
			continue
		}
		for _, dir := range append([]string{root}, audit.CoveredWorktrees(m, root, repo)...) {
			if trust.In(dir) == audit.Trusted {
				continue
			}
			untrusted = append(untrusted, dir)
			for _, c := range trust.Servers().Clashes(m, slug, dir) {
				if !slices.Contains(clashes, c) {
					clashes = append(clashes, c)
				}
			}
			// A worktree follows its main folder, so accepting that one is enough.
			if dir == root || trust.In(root) == audit.Trusted {
				open = append(open, words.Path(dir))
			}
		}
	}
	c := CheckResult{"codex.trust", "warn", "", "", audit.BeforeTrust(clashes) + "Open Codex once in each of these folders and accept its question, or run there: mcpscope trust"}
	switch {
	case !used:
		c = CheckResult{c.Name, "ok", "no managed repo uses Codex", "No connected repository uses Codex.", ""}
	case err == nil && mistake != nil:
		c.Detail = fmt.Sprintf("could not parse %s: %v (skipping Codex trust audit)", config, mistake)
		c.Message = fmt.Sprintf("MCPScope cannot read %s: %v. So it does not know which folders Codex trusts.", words.Path(config), mistake)
		c.Remediation = "Repair the file. Codex cannot use it either."
	case len(untrusted) == 0:
		c = CheckResult{c.Name, "ok", "Codex trusts every managed repo and linked worktree", "Codex trusts all your repositories.", ""}
	case errors.Is(err, os.ErrNotExist): // a new connection includes Codex, also for people who do not have it
		c = CheckResult{c.Name, "ok", config + " does not exist", "Codex has no settings file here. When you open Codex in one of your repositories, it asks once if you trust it.", ""}
	case err != nil:
		c.Detail = fmt.Sprintf("could not read %s (skipping Codex trust audit)", config)
		c.Message = "MCPScope cannot read " + words.Path(config) + ", so it does not know whether Codex trusts these folders: " + words.Some(open) + "."
	default:
		c.Detail = fmt.Sprintf("missing realpath trust_level = \"trusted\" in %s for: %s", config, strings.Join(untrusted, ", "))
		c.Message = "Codex does not trust these folders yet, so it ignores their settings: " + words.Some(open) + "."
	}
	r.add(c)
}

// checkCodexStart names the config files that stop Codex, except those that a render repairs: see
// renderer.CodexHalves. In a folder that it does not trust, Codex does not read them.
func (r *Report) checkCodexStart(m *manifest.Manifest, repairs []string) {
	trust := audit.LoadCodexTrust()
	var files, paths []string
	for _, dir := range migrate.CodexFolders(m, "") {
		path, tables := renderer.ConfigFile(dir, "codex"), renderer.CodexHalves(dir, renderer.Options{})
		if len(tables) > 0 && trust.In(dir) == audit.Trusted && !slices.Contains(repairs, path) {
			files = append(files, words.Path(path)+" ("+strings.Join(tables, ", ")+")")
			paths = append(paths, path)
		}
	}
	if len(files) > 0 {
		r.add(CheckResult{"codex.start", "fail", "server tables without url or command in: " + strings.Join(paths, ", "),
			"Codex does not start where a config file has something about a server and not how to reach it: " + words.Some(files) + ".",
			"Delete these tables there, or the whole file when it has nothing else."})
	}
}

// folder returns the real path of a connected folder that exists.
func folder(repo manifest.RepoConfig) (string, bool) {
	path, err := manifest.ExpandHome(repo.Path)
	if err != nil {
		return "", false
	}
	path, err = filepath.EvalSymlinks(path)
	return path, err == nil
}

// agentDir returns the folder where an agent keeps its own data.
func agentDir(env, name string) string {
	if dir := os.Getenv(env); dir != "" {
		return dir
	}
	home, _ := os.UserHomeDir()
	return filepath.Join(home, name)
}

// checkClaudeCache finds servers that Claude Code skips because a sign-in was missing once.
func (r *Report) checkClaudeCache() {
	path := filepath.Join(agentDir("CLAUDE_CONFIG_DIR", ".claude"), "mcp-needs-auth-cache.json")
	c := CheckResult{"claude.needs_auth_cache", "ok", "clean", "Claude Code remembers no old sign-in problems.", ""}
	raw, err := os.ReadFile(path)
	if err != nil {
		c.Detail = "no stale mcp-needs-auth-cache.json"
	}
	var entries map[string]any
	if json.Unmarshal(raw, &entries) == nil && len(entries) > 0 {
		c = CheckResult{c.Name, "warn", fmt.Sprintf("%d entries in %s may block headless runs even after broker login", len(entries), path),
			"Claude Code remembers old sign-in problems and may skip servers.", "Delete " + words.Path(path) + "."}
	}
	r.add(c)
}

// checkT3Code finds servers that agents in T3 Code do not get as MCPScope gives them, in the words of
// mcpscope status. Nobody without T3 Code reads about it.
func (r *Report) checkT3Code(m *manifest.Manifest) {
	if t3code.Read() == nil {
		return
	}
	rows := status.InT3Code(m)
	for _, a := range rows {
		r.add(CheckResult{"t3code.servers", "warn", a.Code + ": " + a.Server, a.Title + ".", a.Detail})
	}
	if len(rows) == 0 {
		r.add(CheckResult{"t3code.servers", "ok", "no server is off or has a namesake there", "T3 Code leaves your servers as they are.", ""})
	}
}
