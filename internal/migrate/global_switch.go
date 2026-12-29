package migrate

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"hash"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/brandonwie/mcpscope/internal/manifest"
	"github.com/brandonwie/mcpscope/internal/renderer"
)

// GlobalOptions describes a change on this computer only.
type GlobalOptions struct {
	Server                 string
	Enabled                bool
	Agents                 []string
	ManifestPath, StateDir string
	DryRun, Replace        bool
	PlanSHA256             string
}

type GlobalReport struct {
	Server          string           `json:"server"`
	Enabled         bool             `json:"enabled"`
	DryRun          bool             `json:"dry_run"`
	Agents          []string         `json:"agents"`
	Files           []GlobalFile     `json:"files"`
	ProjectOn       []string         `json:"project_on"`
	ProjectOff      []string         `json:"project_off"`
	ProjectUnlisted []string         `json:"project_unlisted"`
	Blocked         []GlobalObstacle `json:"blocked"`
	PlanSHA256      string           `json:"plan_sha256"`
	// The same input fingerprint before and after replacement consent.
	ReviewSHA256 string   `json:"review_sha256"`
	BackupID     string   `json:"backup_id,omitempty"`
	Notes        []string `json:"notes"`
}

type GlobalFile struct {
	Agent  string `json:"agent"`
	Path   string `json:"path"`
	Repo   string `json:"repo,omitempty"`
	Action string `json:"action"`
}
type GlobalObstacle struct {
	Agent   string `json:"agent"`
	Path    string `json:"path"`
	Reason  string `json:"reason"`
	Replace bool   `json:"replace,omitempty"`
}

type projectChange struct {
	slug   string
	agents []string
}

type globalChange struct {
	GlobalOptions
	before, after *manifest.Manifest
	report        *GlobalReport
	hash          hash.Hash
	recordPath    string
	personal      personalRecord
	repos         []projectChange
	remoteKey     string
	restoreOf     string
	noChange      bool
}

// SwitchGlobal previews first under the same lock as every other writer. The
// separate dry-run path does not create a home, lock, credential or backup.
func SwitchGlobal(o GlobalOptions) (report *GlobalReport, err error) {
	if o.StateDir == "" {
		o.StateDir = manifest.DefaultStateDir()
	}
	if o.ManifestPath == "" {
		o.ManifestPath = manifest.DefaultManifestPath()
	}
	run := func() error {
		g := globalChange{GlobalOptions: o}
		if err := g.plan(); err != nil {
			return err
		}
		report = g.report
		if o.PlanSHA256 != "" && o.PlanSHA256 != report.PlanSHA256 {
			return ErrPlanChanged
		}
		if o.DryRun {
			return nil
		}
		return g.apply()
	}
	if o.DryRun {
		err = run()
	} else {
		err = manifest.WithLock(o.ManifestPath, run)
	}
	return report, err
}

func (g *globalChange) fingerprint(values ...any) { _ = json.NewEncoder(g.hash).Encode(values) }

func (g *globalChange) block(agent, path, reason string, replace bool) {
	p := GlobalObstacle{agent, renderer.Tilde(path), reason, replace}
	if !slices.Contains(g.report.Blocked, p) {
		g.report.Blocked = append(g.report.Blocked, p)
	}
}

func (g *globalChange) plan() (err error) {
	if g.before, err = manifest.Load(g.ManifestPath); err != nil {
		return err
	}
	srv, ok := g.before.Servers[g.Server]
	if !ok {
		return fmt.Errorf("MCPScope has no server named %q", g.Server)
	}
	old := g.before.Global.Servers[g.Server]
	if g.Enabled && srv.GlobalProblem() != "" {
		return errors.New(srv.GlobalProblem())
	}
	g.report = &GlobalReport{Server: g.Server, Enabled: g.Enabled, DryRun: g.DryRun, Agents: []string{}, Files: []GlobalFile{}, ProjectOn: []string{}, ProjectOff: []string{}, ProjectUnlisted: []string{}, Blocked: []GlobalObstacle{}, Notes: []string{}}
	g.hash = sha256.New()
	g.fingerprint(g.before, g.Server, g.Enabled)
	if !g.Enabled && (g.Replace || len(g.Agents) > 0) {
		return errors.New("turning off Global always restores all the agents that were selected")
	}
	agents := g.Agents
	if len(agents) == 0 {
		agents = renderer.GlobalAgents(g.before, g.Server)
	}
	if !g.Enabled {
		agents = old.Agents
	}
	if g.after, err = g.before.WithGlobal(g.Server, g.Enabled, agents); err != nil {
		return err
	}
	g.report.Agents = append([]string{}, g.after.Global.Servers[g.Server].Agents...)
	g.recordPath = personalRecordPath(g.StateDir, g.Server)
	for _, slug := range sortedKeys(g.before.Repos) {
		repo := g.before.Repos[slug]
		// Only show projects with at least one affected agent. Track explicit
		// off separately from servers that never appeared in this project.
		if !slices.ContainsFunc(repo.Vendors, func(a string) bool {
			return slices.Contains(old.Agents, a) && old.Enabled || g.Enabled && slices.Contains(g.report.Agents, a)
		}) {
			continue
		}
		on, listed := g.before.SavedProjectChoice(repo, g.Server)
		switch {
		case on:
			g.report.ProjectOn = append(g.report.ProjectOn, slug)
		case listed:
			g.report.ProjectOff = append(g.report.ProjectOff, slug)
		default:
			g.report.ProjectUnlisted = append(g.report.ProjectUnlisted, slug)
		}
	}
	g.noChange = old.Enabled == g.Enabled && slices.Equal(old.Agents, g.report.Agents)
	if old.Enabled || g.Enabled {
		if !old.Enabled {
			if _, err := os.Lstat(g.recordPath); !os.IsNotExist(err) {
				return errors.New("a previous Global change has an outstanding file record. Restore its backup first")
			}
		}
		if err := g.buildPersonal(); err != nil {
			return err
		}
	}
	if g.noChange {
		for i := range g.report.Files {
			g.report.Files[i].Action = "unchanged"
		}
		g.report.Notes = append(g.report.Notes, "The switch is already in this position.")
	} else {
		if err := g.planRepos(); err != nil {
			return err
		}
		if slices.Contains(agents, "agy") || slices.Contains(old.Agents, "agy") {
			g.report.Notes = append(g.report.Notes, "Restart Antigravity after this change.")
		}
		g.report.Notes = append(g.report.Notes, "New agent sessions use the updated settings.")
	}
	// Changing the checkbox changes the plan. The inputs themselves must
	// still match what the user reviewed, including an edit at the same path.
	g.fingerprint(g.report.Agents)
	g.report.ReviewSHA256 = hex.EncodeToString(g.hash.Sum(nil))
	g.fingerprint(g.Replace, g.report.Files, g.report.Blocked)
	g.report.PlanSHA256 = hex.EncodeToString(g.hash.Sum(nil))
	return nil
}

// planRepos considers worktrees and fallback files. A private setting must
// never silently compete with an unmanaged project command of the same name.
func (g *globalChange) planRepos() error {
	saved := renderer.CurrentWrites(g.StateDir)
	claudeFolders := make(map[string]bool)
	if g.personal.ProjectOrder == nil {
		g.personal.ProjectOrder = map[string][]string{}
	}
	if g.personal.ProjectAnswers == nil {
		g.personal.ProjectAnswers = map[string]map[string]string{}
	}
	for _, slug := range sortedKeys(g.before.Repos) {
		repo := g.before.Repos[slug]
		if len(repo.Vendors) == 0 {
			continue
		}
		if g.Enabled {
			for _, dir := range renderer.Folders(g.before, slug) {
				for _, agent := range g.report.Agents {
					if !slices.Contains(repo.Vendors, agent) {
						continue
					}
					g.checkProject(saved, agent, renderer.ConfigFile(dir, agent), nil)
					if agent == "claude" {
						claudeFolders[dir] = true
					}
				}
			}
		}
		change := projectChange{slug: slug}
		for _, a := range repo.Vendors {
			for name := range repo.Servers {
				if g.before.GlobalFor(name, a) != g.after.GlobalFor(name, a) {
					change.agents = append(change.agents, a)
					break
				}
			}
		}
		if len(change.agents) == 0 {
			continue
		}
		g.repos = append(g.repos, change)
		rep, err := renderer.RenderChange(g.before, g.after, slug, renderer.Options{StateDir: g.StateDir, DryRun: true, EnsureExclude: true, RestoreOrder: g.personal.ProjectOrder, RestoreAnswers: g.personal.ProjectAnswers})
		if err != nil {
			return err
		}
		for _, a := range rep.Actions {
			switch {
			case strings.HasPrefix(a.Status, "refused") || a.Starts || a.Status == "lost" || a.Status == "two_writers":
				g.block(a.Vendor, a.Path, a.Detail, false)
			case a.Status == "would_update" || a.Status == "would_remove":
				action := "restore"
				if g.Enabled && slices.Contains(g.report.Agents, a.Vendor) {
					action = "remove"
				}
				if a.Vendor == "git" {
					action = "update"
				}
				g.report.Files = append(g.report.Files, GlobalFile{a.Vendor, renderer.Tilde(a.Path), slug, action})
			case a.Status == "skipped_missing":
				g.report.Notes = append(g.report.Notes, slug+" is missing. Its saved choices are kept.")
			}
		}
		if rep.Refused && len(g.report.Blocked) == 0 {
			return rep.RefusedError()
		}
	}
	// Claude keeps all of its folder overrides in one personal file. Read
	// each profile once regardless of how many repositories are connected.
	if len(claudeFolders) > 0 {
		for _, profile := range renderer.PersonalFiles("claude") {
			g.checkProject(saved, "claude", profile, claudeFolders)
		}
	}
	return nil
}

func (g *globalChange) checkProject(saved renderer.SavedWrites, agent, path string, folders map[string]bool) {
	raw, err := readFile(path)
	if err != nil {
		g.block(agent, path, "MCPScope cannot read this file to check for duplicate servers.", false)
		return
	}
	g.fingerprint(agent, path, sortedKeys(folders))
	if raw == nil {
		return
	}
	cfg, err := parseGlobal(path, raw)
	if err != nil {
		g.block(agent, path, "MCPScope cannot check this file for duplicate servers.", false)
		return
	}
	for _, e := range cfg.entries() {
		folder := e.folder()
		if folders == nil && folder != "" || folders != nil && !folders[folder] || g.after.GlobalFor(e.Name, agent) != g.Server {
			continue
		}
		g.fingerprint(e.EntryRef)
		known, mine := saved.SavedServer(path, folder, e.Name, e.text, raw, true)
		if cfg.doc != nil && known && mine {
			key := path
			if folder != "" {
				key += "#" + folder
			}
			order, _, _ := cfg.doc.Entries(e.Object...)
			g.personal.ProjectOrder[key] = order
		}
		if agent == "codex" && known && mine {
			if answers := renderer.CodexAnswers(raw, e.Name); answers != "" {
				if g.personal.ProjectAnswers[path] == nil {
					g.personal.ProjectAnswers[path] = map[string]string{}
				}
				g.personal.ProjectAnswers[path][e.Name] = answers
			} else {
				delete(g.personal.ProjectAnswers[path], e.Name)
				if len(g.personal.ProjectAnswers[path]) == 0 {
					delete(g.personal.ProjectAnswers, path)
				}
			}
		}
		if cfg.twice(e.EntryRef) || !known || !mine {
			g.block(agent, path, "This file has its own "+e.Name+" entry. Review it in the repository or leave this agent out of Global.", false)
		}
	}
}

func (g *globalChange) apply() error {
	if len(g.report.Blocked) > 0 {
		p := g.report.Blocked[0]
		return fmt.Errorf("nothing changed. %s: %s", p.Path, p.Reason)
	}
	if g.noChange {
		return nil
	}
	if g.Enabled && g.after.Servers[g.Server].UsesDaemonProxy() {
		var b [32]byte
		if _, err := rand.Read(b[:]); err != nil {
			return err
		}
		g.remoteKey = hex.EncodeToString(b[:])
		row := g.after.Global.Servers[g.Server]
		row.AccessDigest = manifest.GlobalDigest(g.remoteKey)
		g.after.Global.Servers[g.Server] = row
	}
	rec := BackupRecord{Kind: "global", GlobalServer: g.Server, ManifestPath: g.ManifestPath, PlanSHA256: g.report.PlanSHA256, RestoreOf: g.restoreOf}
	if g.restoreOf != "" {
		rec.Kind = "restore"
	}
	var err error
	g.report.BackupID, err = withBackup(g.StateDir, rec, g.capture, g.commit)
	return err
}

func (g *globalChange) capture(b *change) error {
	if err := b.save("manifest", "", g.ManifestPath); err != nil {
		return err
	}
	if err := b.save("global_record", "", g.recordPath); err != nil {
		return err
	}
	for _, e := range g.personal.Entries {
		if err := b.save("global_config", e.Agent, e.Path); err != nil {
			return err
		}
	}
	for _, project := range g.repos {
		if err := b.savePlaces(g.after, project.slug, project.agents, renderer.Options{StateDir: g.StateDir}); err != nil {
			return err
		}
	}
	return b.plan(g.after)
}

func (g *globalChange) commit(b *change) error {
	save := func() error { return manifest.Save(g.ManifestPath, g.after) }
	projects := func() error {
		for _, project := range g.repos {
			rep, err := renderer.RenderChange(g.before, g.after, project.slug, renderer.Options{StateDir: g.StateDir, EnsureExclude: true, Writing: b.writing, RestoreOrder: g.personal.ProjectOrder, RestoreAnswers: g.personal.ProjectAnswers})
			if err != nil {
				return err
			}
			if err := rep.RefusedError(); err != nil {
				return err
			}
		}
		return nil
	}
	personal := func() error { return g.writePersonal(b) }
	record := func() error {
		if !g.Enabled {
			return os.Remove(g.recordPath)
		}
		active := g.personal
		// Once Codex has its project entries back, the user can revoke a
		// tool decision there. Never reuse an earlier copy on the next move.
		if !slices.Contains(g.report.Agents, "codex") {
			active.ProjectAnswers = nil
		}
		active.Entries = slices.DeleteFunc(slices.Clone(active.Entries), func(e personalEntry) bool { return !e.active })
		raw, err := json.Marshal(active)
		if err != nil {
			return err
		}
		if err := manifest.PrivateDir(filepath.Dir(g.recordPath)); err != nil {
			return err
		}
		return writePrivateFile(g.recordPath, raw, 0600)
	}
	// In both directions remove the obsolete entry before publishing its
	// replacement. A failure at any step rolls all edits back under the lock.
	if g.Enabled {
		return inOrder(save, projects, personal, record)
	}
	return inOrder(save, personal, projects, record)
}
