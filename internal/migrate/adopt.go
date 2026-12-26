package migrate

import (
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/brandonwie/mcpscope/internal/audit"
	"github.com/brandonwie/mcpscope/internal/manifest"
	"github.com/brandonwie/mcpscope/internal/renderer"
)

// ErrTakeoverRequired reports config files with entries that connecting would replace.
var ErrTakeoverRequired = errors.New("look at the config files first, then connect with --takeover-foreign, which makes a backup, or read only with --shadow")

// ErrPlanChanged signals that a config file changed between review and adoption.
var ErrPlanChanged = errors.New("repository configs changed since plan review (--plan-sha mismatch); re-audit before adopting")

// ErrNeedsConfirmation reports risks that --confirm did not name.
var ErrNeedsConfirmation = errors.New("needs confirmation")

// AdoptOptions controls how a folder is connected. A repository that is connected already keeps
// its agents, its switches and its Claude fallback, unless an option changes them. So does a
// folder that has belonged to another entry so far: see entryBehind.
type AdoptOptions struct {
	ManifestPath          string
	StateDir              string
	RepoPath              string
	Slug                  string
	Vendors               []string // the agents; empty keeps those of the repository, and a new one gets all
	Servers               []string // servers of MCPScope to turn on too
	ClaudeLocalFallback   bool     // when Git shares .mcp.json, use Claude Code's own settings
	NoClaudeLocalFallback bool     // take this choice back
	FromConfig            string
	PlanSHA256            string
	TakeoverForeign       bool
	PruneGlobal           bool
	ShadowOnly            bool     // read only: MCPScope writes no config files
	Confirm               []string // risk codes that the user accepted
	DryRun                bool
	HomeDir               string
	ClaudeConfigDir       string
	CodexHome             string
}

// AdoptReport says what connecting a folder did, or would do.
type AdoptReport struct {
	Mode                 string           `json:"mode"` // "dry_run" | "track_only" | "adopted"
	Slug                 string           `json:"slug"`
	RepoPath             string           `json:"repo_path"`
	UsePath              string           `json:"use_path"` // the folder to connect instead, for a linked worktree, a part of a repository or a bare one
	PlanSHA256           string           `json:"plan_sha256"`
	BackupID             string           `json:"backup_id"`
	Agents               []string         `json:"agents"`         // MCPScope writes config files for them
	SkippedAgents        []FileNote       `json:"skipped_agents"` // left out, because Git shares their file or would see the token
	BlockedFiles         []FileNote       `json:"blocked_files"`  // files that stop the change
	LeftFiles            []FileNote       `json:"left_files"`     // of agents that left: what cannot go away there
	Notes                []string         `json:"notes"`          // sentences about effects that the other fields do not show
	AdoptedServers       []string         `json:"adopted_servers"`
	ServersOn            []string         `json:"servers_on"`  // all that are on in the repository now, not only new ones
	CodexTrust           string           `json:"codex_trust"` // whether Codex uses its config files, in the words of audit.CodexTrust.Of
	PreservedDirect      []string         `json:"preserved_direct"`
	SkippedSecretServers []string         `json:"skipped_secret_servers"`
	TrackedSkipped       []string         `json:"-"`
	PrunedGlobal         []string         `json:"pruned_global"`
	Risks                []Risk           `json:"risks,omitempty"`
	Render               *renderer.Report `json:"-"`
	Audit                *audit.RepoAudit `json:"-"`
}

// FileNote is a config file that MCPScope did not write or clean, with the reason. It can also be
// a whole folder that is gone.
type FileNote struct {
	Agent  string `json:"agent"` // "" for what belongs to no agent, such as a folder
	Path   string `json:"path"`
	Reason string `json:"reason"`
	Repair string `json:"repair"` // the command that lets MCPScope write the file, or ""
	Status string `json:"-"`      // of the action of the renderer
}

// Risk is an effect beyond the adopted repo that the user must accept by name.
type Risk struct {
	Code    string `json:"code"` // "worktree" | "untrack" | "prune"
	Message string `json:"message"`
}

func unconfirmed(risks []Risk, confirm []string) error {
	var codes, lines []string
	for _, r := range risks {
		if !containsStr(confirm, r.Code) {
			codes = append(codes, r.Code)
			lines = append(lines, r.Message)
		}
	}
	if len(codes) == 0 {
		return nil
	}
	return fmt.Errorf("%w: %s To proceed, add --confirm %s", ErrNeedsConfirmation, strings.Join(lines, " "), strings.Join(codes, ","))
}

// Adopt connects a folder. From then on MCPScope answers for its remote servers and keeps its own
// entries in the config files of the agents. Files that Git shares are never changed. Local
// servers, and servers with a key in the file, stay as they are.
//
// Everything is checked before the first write, and a dry run makes the same checks. Then there
// is a backup, and an error in the middle puts everything back.
func Adopt(opts AdoptOptions) (*AdoptReport, error) {
	if opts.ManifestPath == "" {
		opts.ManifestPath = manifest.DefaultManifestPath()
	}
	if opts.StateDir == "" {
		opts.StateDir = manifest.DefaultStateDir()
	}
	if opts.DryRun { // taking the lock would create a file
		return adopt(opts)
	}
	var rep *AdoptReport
	err := manifest.WithLock(opts.ManifestPath, func() (err error) {
		rep, err = adopt(opts)
		return err
	})
	return rep, err
}

// connection is one run of Adopt.
type connection struct {
	AdoptOptions
	rep    *AdoptReport
	folder Folder
	found  *audit.Report
	before *manifest.Manifest  // as it is
	m      *manifest.Manifest  // as it will be
	behind string              // the name of the entry that a new folder has belonged to so far, or ""
	was    manifest.RepoConfig // the entry of the folder so far, empty when it has none
	repo   manifest.RepoConfig // the entry after
	left   []string            // agents that MCPScope writes no config for any more, and that have some
	prune  []pruning
	stops  []*stopped // the changes before this one that somebody stopped
	backup *change    // of this change, as soon as it begins
}

// adopt does the work of Adopt. Unless it is a dry run, the caller holds the manifest lock. The
// report comes with an error too when it says what is in the way.
func adopt(opts AdoptOptions) (*AdoptReport, error) {
	c := &connection{AdoptOptions: opts, rep: &AdoptReport{
		Agents: []string{}, SkippedAgents: []FileNote{}, BlockedFiles: []FileNote{}, LeftFiles: []FileNote{},
		AdoptedServers: []string{}, ServersOn: []string{}, PreservedDirect: []string{}, SkippedSecretServers: []string{},
		TrackedSkipped: []string{}, PrunedGlobal: []string{}, Notes: []string{},
	}}
	for _, step := range []func() error{c.review, c.lookAtStop, c.pickAgents, c.pickServers, c.planPrune} {
		err := step()
		if errors.Is(err, errAgain) {
			return adoptAgain(opts, c.stops[0])
		}
		if errors.Is(err, ErrWrongFolder) && c.rep.UsePath != "" || len(c.rep.BlockedFiles) > 0 {
			return c.rep, err
		}
		if err != nil {
			return nil, err
		}
	}
	c.listRisks()
	asks := unconfirmed(c.rep.Risks, opts.Confirm)
	if asks != nil && !opts.DryRun {
		return c.rep, asks
	}
	if err := c.checkFiles(); err != nil {
		if asks != nil { // the commands in the report accept it
			err = fmt.Errorf("%w\n%w", err, asks)
		}
		return c.rep, err
	}
	if err := c.findLeft(); err != nil {
		return nil, err
	}
	if opts.DryRun {
		c.rep.Mode = "dry_run"
		return c.rep, nil
	}
	if opts.ShadowOnly {
		return c.rep, c.saveReadOnly()
	}
	return c.rep, c.save()
}

// review looks at the folder and at what MCPScope knows about it.
func (c *connection) review() error {
	m, err := manifest.Load(c.ManifestPath)
	if errors.Is(err, os.ErrNotExist) {
		m, err = emptyManifest(manifest.DefaultBroker()), nil
	}
	if err != nil {
		return err
	}
	c.before, c.m = cloneManifest(m), m
	c.folder, err = CheckFolder(m, c.StateDir, c.RepoPath, c.Slug, c.ShadowOnly)
	c.rep.Slug, c.rep.RepoPath, c.rep.UsePath = c.folder.Name, c.folder.Path, c.folder.Use
	if err != nil {
		return err
	}
	if c.folder.Note != "" {
		c.rep.Notes = append(c.rep.Notes, c.folder.Note)
	}
	c.found, err = audit.Run(audit.Options{
		RepoPath: c.folder.Path, HomeDir: c.HomeDir, ClaudeConfigDir: c.ClaudeConfigDir, CodexHome: c.CodexHome, Manifest: m,
	})
	if err != nil {
		return err
	}
	if len(c.found.Repos) == 0 {
		return errors.New("audit returned no repository record")
	}
	ra := &c.found.Repos[0]
	if c.PlanSHA256 != "" && c.PlanSHA256 != ra.PlanSHA256 {
		return fmt.Errorf("%w (expected %s, current %s)", ErrPlanChanged, c.PlanSHA256, ra.PlanSHA256)
	}
	c.rep.PlanSHA256, c.rep.Audit = ra.PlanSHA256, ra

	c.was = m.Repos[c.folder.Name]
	if !c.folder.Known {
		c.behind = c.entryBehind()
		c.was = m.Repos[c.behind]
	}
	c.repo = c.was
	c.repo.Servers = maps.Clone(c.was.Servers)
	if c.repo.Servers == nil {
		c.repo.Servers = map[string]manifest.ServerToggle{}
	}
	if !c.folder.Known {
		c.repo.Path = manifest.ContractHome(c.folder.Path)
	}
	if c.folder.Alone { // it changes nothing outside itself
		c.repo.Worktrees = "none"
	} else if c.repo.Worktrees == "" {
		c.repo.Worktrees = "auto"
	}
	c.repo.ClaudeLocalFallback = c.ClaudeLocalFallback || c.was.ClaudeLocalFallback && !c.NoClaudeLocalFallback
	return nil
}

// errAgain ends a connect that has to begin again, with what was there before a change that was stopped, or with what a
// restore brings back that was stopped.
var errAgain = errors.New("take back the change that was stopped, and begin again")

func (c *connection) lookAtStop() (err error) {
	if !c.DryRun {
		renderer.RemoveTemps(renderer.Options{StateDir: c.StateDir}) // else an unfinished file looks like one of the owner
	}
	c.stops, err = stoppedChanges(c.StateDir, c.ManifestPath, c.folder.Path)
	switch {
	case err != nil:
		return err
	case len(c.stops) == 0 || !c.stops[0].as:
		c.rep.Notes = append(c.rep.Notes, goneNotes(c.stops)...)
	case !c.DryRun:
		return errAgain
	default:
		how := "so MCPScope takes it back first."
		if c.stops[0].redo != "" {
			how = "so MCPScope finishes it first."
		}
		c.rep.Notes = append(c.rep.Notes, stoppedNote+how)
	}
	return nil
}

func adoptAgain(opts AdoptOptions, stop *stopped) (*AdoptReport, error) {
	_, note, err := stop.takeBack(false)
	if err != nil {
		return nil, err
	}
	opts.PlanSHA256 = "" // it was right, but it was about the files of a moment ago
	rep, err := adopt(opts)
	if err != nil {
		return rep, fmt.Errorf("%w\n%s", err, note)
	}
	rep.Notes = append([]string{note}, rep.Notes...)
	return rep, nil
}

// pickAgents decides which agents get config files. It leaves out those whose file Git shares, or
// would see with the access token in it, and those whose file it cannot hide without another one. For Claude Code that is not enough: it is the agent that
// most people use, and there is another way for it, so checkFiles asks.
func (c *connection) pickAgents() error {
	c.repo.Vendors = []string{}
	if c.ShadowOnly {
		return nil
	}
	agents := slices.Clone(c.Vendors)
	if len(agents) == 0 {
		agents = slices.Clone(c.was.Vendors)
	}
	if len(agents) == 0 {
		agents = slices.Clone(renderer.Agents)
	}
	slices.Sort(agents)
	after := cloneManifest(c.m)
	repo := c.repo
	repo.Vendors = agents
	after.Repos[c.folder.Name] = repo
	hidesOther := renderer.HidesOther(after, c.folder.Name)
	for _, agent := range slices.Compact(agents) {
		if !slices.Contains(renderer.Agents, agent) {
			return fmt.Errorf("unsupported vendor %q. MCPScope writes config files for %s", agent, strings.Join(renderer.Agents, ", "))
		}
		path, why := renderer.SharedInGit(c.folder.Path, agent)
		if path == "" && agent != "claude" {
			if why = hidesOther(c.folder.Path, agent); why != "" {
				path = renderer.ConfigFile(c.folder.Path, agent)
			}
		}
		if path != "" && agent != "claude" {
			c.rep.SkippedAgents = append(c.rep.SkippedAgents, FileNote{Agent: agent, Path: path, Reason: why})
			c.rep.TrackedSkipped = append(c.rep.TrackedSkipped, path)
			continue
		}
		c.repo.Vendors = append(c.repo.Vendors, agent)
	}
	if len(c.repo.Vendors) == 0 {
		return errors.New("Git shares the config files of all these agents, or would see the access token of MCPScope in them. Connect read only with --shadow")
	}
	c.rep.Agents, c.rep.CodexTrust = c.repo.Vendors, audit.LoadCodexTrust().Of(c.repo)
	return nil
}

// listRisks names what else the change does.
func (c *connection) listRisks() {
	if c.folder.Risk != nil {
		c.rep.Risks = append(c.rep.Risks, *c.folder.Risk)
	}
	if c.ShadowOnly && len(c.was.Vendors) > 0 && (c.folder.Known || c.folder.Keeper != "") {
		c.rep.Risks = append(c.rep.Risks, Risk{"untrack", fmt.Sprintf("MCPScope stops updating the config files of %q. The current files stay and can go stale.", c.folder.Name)})
	}
	if len(c.prune) > 0 {
		c.rep.Risks = append(c.rep.Risks, c.pruneRisk())
	}
}

func (c *connection) renderOptions() renderer.Options {
	claudeDir := c.ClaudeConfigDir
	if claudeDir == "" && os.Getenv("CLAUDE_CONFIG_DIR") == "" {
		claudeDir = c.HomeDir
	}
	codexDir := c.CodexHome
	if codexDir == "" && os.Getenv("CODEX_HOME") == "" && c.HomeDir != "" {
		codexDir = filepath.Join(c.HomeDir, ".codex")
	}
	opts := renderer.Options{
		RepoFilter: c.folder.Name, StateDir: c.StateDir, ClaudeConfigDir: claudeDir, CodexHome: codexDir,
		Takeover: c.TakeoverForeign, Fallback: c.ClaudeLocalFallback && !c.was.ClaudeLocalFallback, EnsureExclude: true,
		Chosen: c.flags(),
	}
	if c.backup != nil {
		opts.Writing = c.backup.writing
	}
	return opts
}

// Chosen are the flags that adopt and add-repo share, for a command that connects a folder in the way that the person
// asked for. An empty value has none.
func Chosen(confirm []string, slug string, vendors, servers []string, fromConfig string) (flags []string) {
	for _, f := range [][2]string{
		{"--confirm", strings.Join(confirm, ",")}, {"--slug", slug}, {"--vendors", strings.Join(vendors, ",")},
		{"--servers", strings.Join(servers, ",")}, {"--from-config", fromConfig},
	} {
		if f[1] != "" {
			flags = append(flags, f[0]+" "+renderer.ShellPath(f[1]))
		}
	}
	return flags
}

// flags are what a command in the report needs to connect the folder in the way that the person asked for.
func (c *connection) flags() (flags []string) {
	var codes []string
	for _, r := range c.rep.Risks {
		codes = append(codes, r.Code)
	}
	slug := ""
	if c.Slug != "" && !c.folder.Known {
		slug = c.folder.Name
	}
	flags = Chosen(codes, slug, c.Vendors, c.Servers, c.FromConfig)
	if c.PruneGlobal {
		flags = append(flags, "--prune-global")
	}
	if c.NoClaudeLocalFallback {
		flags = append(flags, "--no-claude-local-fallback")
	}
	return flags
}

// checkFiles finds the files that MCPScope may not write, before anything is written.
func (c *connection) checkFiles() error {
	c.m.Repos[c.folder.Name] = c.repo
	if c.ShadowOnly {
		return c.m.Validate()
	}
	opts := c.renderOptions()
	opts.DryRun = true
	rendered, err := renderer.Render(c.m, opts)
	if err != nil {
		return err
	}
	review := false
	rendered.Actions = append(rendered.Actions, renderer.CodexClashes(c.before, c.m, c.folder.Name, opts)...)
	for _, a := range rendered.Actions {
		switch {
		case strings.HasPrefix(a.Status, "refused"):
			c.rep.BlockedFiles = append(c.rep.BlockedFiles, fileNote(a))
			review = review || !c.TakeoverForeign && strings.HasSuffix(a.Repair, "--takeover-foreign")
		case a.IsNews() && !c.DryRun: // writeFiles names the backup too
		case a.Detail != "" && (!a.Exposed || a.Status == "unchanged" && slices.Contains(c.repo.Vendors, a.Vendor)): // connecting does the others
			if a.Exposed && strings.HasPrefix(a.Repair, "mcpscope adopt ") { // This is that command. Only the part for a person is left.
				a.Repair = "mcpscope render --repo " + c.folder.Name
			}
			c.rep.Notes = append(c.rep.Notes, strings.TrimSpace(renderer.Tilde(a.Path)+": "+a.Detail+". "+a.Advice()))
		}
	}
	err = rendered.RefusedError()
	if review {
		return fmt.Errorf("%w. %w", ErrTakeoverRequired, err)
	}
	return err
}

func fileNote(a renderer.Action) FileNote {
	if a.Vendor == "all" { // a whole folder, or what a stopped command left
		a.Vendor = ""
	}
	return FileNote{Agent: a.Vendor, Path: a.Path, Reason: a.Detail, Repair: a.Repair, Status: a.Status}
}

// saveReadOnly stores the entry of a repository that MCPScope only shows. It makes a backup when
// that ends the work for some agents of its old entry, because connecting again could choose
// others. A new entry goes away again with a disconnect.
func (c *connection) saveReadOnly() (err error) {
	save := func(*change) error { return manifest.Save(c.ManifestPath, c.m) }
	if !c.folder.Known || len(c.was.Vendors) == 0 {
		err = save(nil)
	} else {
		c.rep.BackupID, err = withBackup(c.StateDir, c.record("read_only"), func(b *change) error {
			if err := b.save("manifest", "", c.ManifestPath); err != nil {
				return err
			}
			return b.plan(c.m)
		}, save)
	}
	if err == nil {
		c.rep.Mode = "track_only"
	}
	return err
}

func (c *connection) record(kind string) BackupRecord {
	return BackupRecord{Kind: kind, RepoSlug: c.folder.Name, RepoPath: c.folder.Path, ManifestPath: c.ManifestPath, PlanSHA256: c.rep.PlanSHA256}
}

// findLeft finds the agents that leave. The old entry does not name all of them: read only, it names
// none, and the files are still there. An agent without an entry of MCPScope is not in the list,
// because its file is not ours to save or to put back.
func (c *connection) findLeft() error {
	if c.ShadowOnly { // the files stay as they are
		return nil
	}
	opts := c.renderOptions()
	opts.DryRun = true
	found, err := renderer.CleanAgents(c.m, c.folder.Name, c.others(), opts)
	if err != nil {
		return err
	}
	c.left = slices.DeleteFunc(c.others(), func(agent string) bool {
		return !slices.Contains(c.was.Vendors, agent) && !slices.ContainsFunc(found.Actions, func(a renderer.Action) bool { return a.Vendor == agent })
	})
	c.rep.LeftFiles = slices.DeleteFunc(LeftFiles(found), func(f FileNote) bool { return f.Status == "lost" }) // checkFiles named them
	return nil
}

// others returns the agents that the repository does not have.
func (c *connection) others() []string {
	return slices.DeleteFunc(slices.Clone(renderer.Agents), func(agent string) bool { return slices.Contains(c.repo.Vendors, agent) })
}

// save connects the repository.
func (c *connection) save() error {
	id, err := withBackup(c.StateDir, c.record("connect"), func(b *change) error {
		if err := b.save("manifest", "", c.ManifestPath); err != nil {
			return err
		}
		if err := b.savePlaces(c.m, c.folder.Name, append(slices.Clone(c.repo.Vendors), c.left...), c.renderOptions()); err != nil {
			return err
		}
		for _, p := range c.prune {
			if err := b.save("global_config", p.agent, p.path); err != nil {
				return err
			}
		}
		return b.plan(c.m)
	}, c.write)
	if err != nil {
		return err
	}
	c.rep.Mode, c.rep.BackupID = "adopted", id
	return nil
}

// write makes the change. The settings come before the config files: an entry there that leads to a
// server that MCPScope does not know is dead, and the next connect would remove it. The global configs
// come last: their servers go away only when MCPScope answers for them.
func (c *connection) write(backup *change) error {
	c.backup = backup
	return inOrder(
		c.takeReceipts,
		func() error { return manifest.Save(c.ManifestPath, c.m) },
		c.writeFiles, c.cleanFiles, c.pruneGlobals,
	)
}

func (c *connection) takeReceipts() error {
	if c.behind == "" {
		return nil
	}
	return renderer.TakeReceipts(c.m, c.behind, c.folder.Name, c.renderOptions())
}

func (c *connection) writeFiles() (err error) {
	if c.rep.Render, err = renderer.Render(c.m, c.renderOptions()); err != nil {
		return err
	}
	c.rep.Notes = append(c.rep.Notes, c.rep.Render.News()...)
	if note, repair := renderer.Published(c.m, c.folder.Name, c.renderOptions()); note != "" {
		c.rep.Notes = append(c.rep.Notes, note+" "+repair)
	}
	return c.rep.Render.RefusedError()
}

func (c *connection) cleanFiles() error {
	if len(c.left)+len(c.rep.LeftFiles) == 0 {
		return nil
	}
	cleaned, lost, err := CleanAgents(c.m, c.folder.Name, c.others(), c.renderOptions())
	if err != nil {
		return err
	}
	c.rep.LeftFiles = LeftFiles(cleaned)
	c.rep.Notes = append(c.rep.Notes, lost...)
	c.rep.Notes = append(c.rep.Notes, hiddenNotes(cleaned)...)
	theirs := inFolders(renderer.Folders(c.m, c.folder.Name), c.others())
	back, err := c.backup.giveBack(theirs)
	c.rep.Notes = append(c.rep.Notes, append(backNotes(back), awayNotes(c.m, replacedServers(c.StateDir, theirs))...)...)
	return err
}

// hiddenNotes says which files of the owner Git does not see although nothing of MCPScope is in them any more. LeftFiles
// has the other news of a clean.
func hiddenNotes(rep *renderer.Report) []string {
	if rep == nil {
		return nil
	}
	hidden := renderer.Report{Actions: slices.DeleteFunc(slices.Clone(rep.Actions), func(a renderer.Action) bool { return a.Status != "hidden" })}
	return hidden.News()
}

// LeftFiles lists what cleaning does not bring back to the way it was before MCPScope.
func LeftFiles(rep *renderer.Report) []FileNote {
	left := []FileNote{}
	for _, a := range rep.Actions {
		if slices.Contains([]string{"kept", "replaced_link", "skipped_missing", "lost"}, a.Status) || strings.HasPrefix(a.Status, "refused") {
			left = append(left, fileNote(a))
		}
	}
	return left
}

func containsStr(slice []string, s string) bool { return slices.Contains(slice, s) }
