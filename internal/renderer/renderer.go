package renderer

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/brandonwie/mcpscope/internal/gitrepo"
	"github.com/brandonwie/mcpscope/internal/manifest"
	"github.com/brandonwie/mcpscope/internal/scanner"
)

const (
	codexOwnedMarkerPrefix = "# mcpscope-managed-mcp-ids-v1: "
	codexGeneratedNote     = "# mcpscope-generated: managed by mcpscope; unrelated tables are preserved."
	agyPluginName          = "mcpscope-repo"
)

// Options controls rendering behavior.
type Options struct {
	RestoreOrder    map[string][]string          // previous project entry order during a Global handback
	RestoreAnswers  map[string]map[string]string // Codex tool choices, by project file and server
	BinaryPath      string
	DryRun          bool
	CheckOnly       bool
	RepoFilter      string
	EnsureExclude   bool
	StateDir        string
	ClaudeConfigDir string
	CodexHome       string // the folder with Codex's own settings; empty means the usual one
	// EachFolder gets every folder of a repository, and write does the work there. So a caller can
	// leave a folder out, go on after an error, or stop before the last folder with fs.SkipAll.
	EachFolder func(dir string, write func() ([]Action, error)) error
	// Stopped is asked before each change of a config file, and an error of it ends the work. The
	// receipts name every file that is written by then, so a later Render can go on. Only after
	// ErrGivenUp they stay as they are too.
	Stopped func() error
	// Missing is asked before a config file comes back that MCPScope wrote and that is gone. An error of it ends
	// the work in the folder.
	Missing func() error
	// New are worktrees that Git has just made, as Git names them. The other worktrees are left out then.
	New []string
	// Begun is what Begin wrote since the last Render.
	Begun []*Begun
	// Takeover is set only by adoption after a verified backup. It replaces entries under the
	// names that MCPScope answers for, and keeps every other entry.
	Takeover bool
	// Fallback is set by an adoption that turns on the settings of Claude Code for its servers. The commands in the
	// report repeat it like Takeover: nothing is saved yet, so the next adoption would not know it.
	Fallback bool
	// Chosen are the other flags of such an adoption, each with its value.
	Chosen []string
	// Leave tells which files cleaning does not touch. A restore cleans only what its change wrote.
	Leave func(dir, agent string) bool
	// Links are the links that version 0.3 replaced, by their places. Its receipts do not tell, and cleaning reports them
	// like those that this version replaced.
	Links map[string]string
	// Writing gets each change of a place that other programs and people use too, right before it happens, and do
	// makes it. So a backup knows what MCPScope did, and does not have to look for it afterwards.
	Writing func(w Write, do func() error) error
	// Ready is asked directly before ReplaceFile renames or removes a file, so a caller can abort with
	// ErrFileChanged if Git changed the working tree's index or lock since Git was asked.
	Ready         func() error
	clean         bool                   // take MCPScope's entries out again
	agents        []string               // only these agents; nil means those of the repository
	trial         bool                   // see wayOut
	git           map[string]*gitAnswers // the answers of Git about each folder
	texts         map[string][]byte      // what a pass that only looks would write, nil for a file that goes away
	timedOutLocks map[string]bool        // own index.lock paths that already timed out once in this command
}

// Write is such a change.
type Write struct {
	Agent string // whose config it is, "" for a file that all of them share
	Path  string
	Text  []byte      // what the file has from then on. It is nil when the path goes away, or when a link comes
	Mode  os.FileMode // of the file
	Link  string      // where the link leads that comes
}

func (o Options) writing(w Write, do func() error) error {
	if o.Writing == nil {
		return do()
	}
	return o.Writing(w, do)
}

// ErrGivenUp is the error of Options.Stopped when the caller has lost the lock of the manifest. A
// command can have changed everything since then, so what this Render knows is old.
var ErrGivenUp = errors.New("another command can work here now")

// Action records one planned or executed attachment change.
type Action struct {
	Repo   string `json:"repo"`
	Vendor string `json:"vendor"`
	Path   string `json:"path"`
	// "unchanged" | "updated" | "removed" | "kept" | "replaced_link" | "would_update" | "drift" | "hidden" |
	// "lost" | "two_writers" | "skipped_missing" | "refused_foreign" | "refused_drift" | "refused_tracked" | "refused_no_git"
	Status string `json:"status"`
	Detail string `json:"detail,omitempty"` // the reason in plain words
	Repair string `json:"repair,omitempty"` // the command that lets MCPScope write the file
	Effect string `json:"effect,omitempty"` // what Repair does besides that, and what it needs
	// Git sees the access token of MCPScope in the file. Repair takes it out, also when MCPScope does not need the file.
	Exposed bool `json:"exposed,omitempty"`
	// The agent still starts a server that MCPScope does not give it any more, because somebody changed the entry.
	Starts bool `json:"starts,omitempty"`
}

func (a Action) changed() bool { return a.Status == "updated" || a.Status == "removed" }

// IsNews reports whether an action is something that a Render found out besides its own work: Git may replace
// some files from now on, or did that already, or another MCPScope writes them too: see lost.go. Or a server is off, and an entry starts it all
// the same.
func (a Action) IsNews() bool {
	return a.Status == "hidden" || a.Status == "lost" || a.Status == "two_writers" || a.Starts
}

// News has a sentence for each of these actions.
func (r *Report) News() (notes []string) {
	for _, a := range r.Actions {
		if a.IsNews() {
			notes = append(notes, strings.TrimSpace(Tilde(a.Path)+": "+a.Detail+". "+a.Advice()))
		}
	}
	return notes
}

// Report summarizes a Render invocation.
type Report struct {
	Actions []Action `json:"actions"`
	Drifted bool     `json:"drifted"`
	Refused bool     `json:"refused"`

	// Stuck are the folders that no agent of the repository uses any more, but that still have files of MCPScope, and
	// why these files cannot go away now. The service tries it again.
	Stuck map[string]error `json:"-"`
}

// Render reconciles per-repo and linked-worktree configs for Claude Code, Codex CLI, AGY, and OpenCode.
func Render(m *manifest.Manifest, opts Options) (*Report, error) {
	if err := m.Validate(); err != nil {
		return nil, err
	}
	opts = opts.complete()
	if opts.texts == nil {
		opts.texts = map[string][]byte{}
	}
	if opts.timedOutLocks == nil {
		opts.timedOutLocks = map[string]bool{}
	}
	var localToken string
	report := &Report{Actions: []Action{}, Stuck: map[string]error{}}

	slugs := make([]string, 0, len(m.Repos))
	for slug := range m.Repos {
		if opts.RepoFilter != "" && opts.RepoFilter != slug {
			continue
		}
		slugs = append(slugs, slug)
	}
	sort.Strings(slugs)
	codex, _ := codexServers(opts.forAllWork("codex"))

	for _, slug := range slugs {
		repo := m.Repos[slug]
		repoAbs, err := manifest.ExpandHome(repo.Path)
		if err != nil {
			return nil, err
		}
		if fi, err := os.Stat(repoAbs); err != nil || !fi.IsDir() {
			detail := "the folder of the repository is gone"
			if opts.clean {
				detail += ". If somebody moved it, its files still have the entries of MCPScope"
			}
			report.Actions = append(report.Actions, Action{Repo: slug, Vendor: "all", Path: repoAbs, Status: "skipped_missing", Detail: detail})
			repoAbs = "" // worktrees and Claude Code's own settings can still have entries, and Git can have taken servers away
		} else if realPath, err := filepath.EvalSymlinks(repoAbs); err == nil {
			repoAbs = realPath
		}

		if len(repo.Vendors) == 0 && !opts.clean {
			continue
		}
		if !opts.clean && localToken == "" && needsLocalToken(m, repo) {
			if opts.DryRun || opts.CheckOnly {
				localToken, err = manifest.ReadLocalToken(opts.StateDir, m.Broker.LocalTokenFile)
				if errors.Is(err, os.ErrNotExist) {
					localToken = "pending-local-token"
					err = nil
				}
			} else {
				localToken, err = manifest.EnsureLocalToken(opts.StateDir, m.Broker.LocalTokenFile)
			}
			if err != nil {
				return nil, err
			}
		}
		r := &reconciler{Options: opts, m: m, slug: slug, repo: repo, root: repoAbs, token: localToken, codex: codex, report: report}
		if err := r.run(); err != nil {
			return report, fmt.Errorf("%s: %w", slug, err)
		}
	}

	return report, nil
}

// complete fills in what the caller left out.
func (o Options) complete() Options {
	if o.StateDir == "" {
		o.StateDir = manifest.DefaultStateDir()
	}
	if o.BinaryPath == "" {
		o.BinaryPath = OwnProgram()
	}
	return o
}

// OwnProgram returns the path of this copy of MCPScope, as it is in the config files.
func OwnProgram() string {
	exe, err := os.Executable()
	if err != nil || strings.HasSuffix(exe, ".test") {
		return "mcpscope"
	}
	if real, e := filepath.EvalSymlinks(exe); e == nil {
		exe = real
	}
	return exe
}

// ProgramIn returns the copy of MCPScope that the entries for a folder start in a config file, or "" when they start none.
func ProgramIn(path, agent, dir string) string {
	rec, key := receipt{Vendor: agent}, path
	if path != ConfigFile(dir, agent) {
		rec.Folder, key = dir, settingsKey(path, dir)
	}
	for _, entry := range rec.entries(key) {
		for _, server := range scanner.ExtractJSONServerMap(map[string]any{"": entry.value}) {
			if server.Transport != "http" && leadsHere(entry.value) {
				return server.Command
			}
		}
	}
	return ""
}

func needsLocalToken(m *manifest.Manifest, repo manifest.RepoConfig) bool {
	if repo.GatewayEnabled() {
		return true
	}
	for name := range repo.Servers {
		if srv := m.Servers[name]; srv.UsesDaemonProxy() || srv.UsesDaemonStdio() {
			return true
		}
	}
	return false
}

func enabledServersForVendor(m *manifest.Manifest, repo manifest.RepoConfig, vendor string) ([]string, map[string]manifest.ServerConfig) {
	out := map[string]manifest.ServerConfig{}
	var names []string
	for name, toggle := range repo.Servers {
		srv, ok := m.Servers[name]
		if !ok || !srv.AllowsVendor(vendor) || toggle.EffectiveExposure() == "gateway" || m.GlobalFor(name, vendor) != "" {
			continue
		}
		if srv.Transport == "http" {
			if !srv.UsesDaemonProxy() {
				continue
			}
		} else if srv.EffectiveStdioMode() == "direct" && !toggle.Enabled {
			continue
		}
		out[name] = srv
		names = append(names, name)
	}
	sort.Strings(names)
	return names, out
}

func (r *reconciler) stdio(name string, srv manifest.ServerConfig) (string, []string, map[string]string) {
	cmd, args, env := srv.ExpandStdio()
	if srv.EffectiveStdioMode() == "shim" {
		scope := []string{"stdio-shim", "--repo", r.slug}
		if r.slug == manifest.GlobalScope {
			scope = []string{"stdio-shim", "--global"}
			home, _ := os.UserHomeDir()
			usual := filepath.Join(home, ".mcpscope")
			if r.StateDir != "" && r.StateDir != usual {
				scope = append(scope, "--state-dir", r.StateDir)
			}
			if r.personalManifest != "" && r.personalManifest != filepath.Join(usual, "manifest.json") {
				scope = append(scope, "--manifest", r.personalManifest)
			}
		}
		args = append(append(scope, "--server", name, "--", cmd), args...)
		cmd = r.BinaryPath
	}
	return cmd, args, env
}

// CleanRepo takes everything that MCPScope wrote out of a repository, its worktrees and
// Claude Code's settings for them. Everything else stays in the same files.
func CleanRepo(m *manifest.Manifest, slug string) (*Report, error) {
	return CleanAgents(m, slug, Agents, Options{})
}

// CleanAgents does the same for some agents of the repository.
func CleanAgents(m *manifest.Manifest, slug string, agents []string, opts Options) (*Report, error) {
	if _, ok := m.Repos[slug]; !ok {
		return nil, fmt.Errorf("unknown repo %q", slug)
	}
	opts.RepoFilter, opts.clean, opts.agents, opts.Takeover = slug, true, agents, false
	return Render(m, opts)
}

// ErrFileChanged reports that another program wrote a file while MCPScope was editing it. The edit
// starts again from the new text then, at most FileTries times.
var ErrFileChanged = errors.New("another program changed the file at the same time")

const FileTries = 10

// Again makes an edit once more as long as another program is faster. Claude Code rewrites its settings all day, and
// the service can give a new worktree its files while a command is there: see Begin.
func Again(edit func() error) error {
	for try := 1; ; try++ {
		if err := edit(); !errors.Is(err, ErrFileChanged) || try == FileTries {
			return err
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// ReplaceFile writes a new text for a file, or removes the file when data is nil. old is the text that it was
// made from, nil without a file, and when the file has another one by now, it is ErrFileChanged. The look at the
// file comes last, when the new text is complete on the disk. That takes some time, and Claude Code writes its
// settings all day: a change in between would be gone without a word.
func (o Options) ReplaceFile(path string, old, data []byte, mode os.FileMode) error {
	ready := func() error {
		if o.Ready != nil {
			if err := o.Ready(); err != nil {
				return err
			}
		}
		return unchanged(path, old)
	}
	_, link := os.Readlink(path) // one that leads nowhere reads like no file, and the new one takes its place
	return o.writing(Write{Path: path, Text: data, Mode: mode}, func() error {
		if data != nil {
			return writeFile(path, data, mode, old == nil && link != nil, true, ready)
		}
		if err := ready(); err != nil {
			return err
		}
		return os.Remove(path)
	})
}

func unchanged(path string, old []byte) error {
	now, err := readFile(path)
	if err == nil && !bytes.Equal(now, old) {
		err = ErrFileChanged
	}
	return err
}

func atomicWriteFile(path string, data []byte, mode os.FileMode) error {
	return writeFile(path, data, mode, false, true, func() error { return nil })
}

// NewFile writes a file where nothing is. When something is there by now, it is ErrFileChanged.
func NewFile(path string, data []byte, mode os.FileMode) error {
	return writeFile(path, data, mode, true, true, func() error { return nil })
}

// WriteFile writes a file atomically, using exclusive publication when free is true and running
// o.Ready right before the rename or link.
func (o Options) WriteFile(path string, data []byte, mode os.FileMode, free bool) error {
	ready := func() error {
		if o.Ready != nil {
			return o.Ready()
		}
		return nil
	}
	return writeFile(path, data, mode, free, true, ready)
}

// writeFile writes a file in one step, so that nobody can read a part of it. free says that the caller saw nothing at
// the path: see publish. ready gets its turn right before that step, and its error leaves everything as it is. With
// flush the disk has the new text before that, so not even a power failure takes the old one away.
func writeFile(path string, data []byte, mode os.FileMode, free, flush bool, ready func() error) (err error) {
	defer func() {
		if err != nil {
			err = FileError(path, err)
		}
	}()
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	for _, left := range tempsIn(dir) {
		if err := ready(); err != nil {
			return err
		}
		_ = os.RemoveAll(left)
	}
	tmp, err := os.CreateTemp(dir, TempLine)
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	defer func() {
		if tmpName != "" {
			_ = os.Remove(tmpName)
		}
	}()
	if err := tmp.Chmod(mode); err != nil {
		_ = tmp.Close()
		return err
	}
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return err
	}
	if flush {
		if err := WriteOut(tmp); err != nil {
			_ = tmp.Close()
			return err
		}
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := ready(); err != nil {
		return err
	}
	name := os.Rename
	if free {
		name = publish
	}
	if err := name(tmpName, path); err != nil {
		return err
	}
	tmpName = ""
	return nil
}

// publish gives a complete file its name when nothing else has it. An editor can save a file there after the last look,
// and a rename would take that one away without a word. A link counts too, wherever it leads. Some file systems, such as
// exFAT, cannot give a file two names. There a look and a rename have to do, and only what comes between the two gets lost.
func publish(tmp, path string) error {
	err := os.Link(tmp, path)
	if err == nil {
		_ = os.Remove(tmp) // when that fails, or somebody kills the program here, the next command does it: see tempsIn
		return nil
	}
	if _, there := os.Lstat(path); there == nil || errors.Is(err, os.ErrExist) {
		return ErrFileChanged
	}
	return os.Rename(tmp, path)
}

// modeOf returns the permissions of a file, because a rewrite must not change them. A new file gets
// the other ones.
func modeOf(path string, otherwise os.FileMode) os.FileMode {
	if fi, err := os.Stat(path); err == nil {
		return fi.Mode().Perm()
	}
	return otherwise
}

// IsGitTracked reports whether rel is tracked by git inside repoAbs. Without an answer from Git
// it says yes, because MCPScope must not change a file that other people share.
func IsGitTracked(repoAbs, rel string) bool {
	tracked, err := GitTracked(repoAbs, rel)
	return err != nil || tracked
}

// GitTracked asks Git whether it shares a file, or a file below a folder.
func GitTracked(repoAbs, rel string) (bool, error) {
	shared, err := gitrepo.Shared(repoAbs, filepath.ToSlash(rel))
	return len(shared) > 0, err
}

// LinkedWorktrees returns realpaths of all linked git worktrees OTHER than repoAbs.
func LinkedWorktrees(repoAbs string) []string {
	return scanner.LinkedWorktrees(repoAbs)
}

// ErrDrift signals that --check found out-of-date rendered files.
var ErrDrift = errors.New("rendered repository configs are out of sync with manifest")
