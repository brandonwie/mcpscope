package daemon

import (
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/brandonwie/mcpscope/internal/broker"
	"github.com/brandonwie/mcpscope/internal/gitrepo"
	"github.com/brandonwie/mcpscope/internal/manifest"
	"github.com/brandonwie/mcpscope/internal/renderer"
)

// gitLook is a look at the files that decide what Git sees in a folder, see renderer.GitFiles, and at the config files
// there. It opens none of them and starts no Git process, so the service can look all the time.
type gitLook struct {
	files []string
	at    time.Time // the start of the look
	state string    // changes with each of the files

	config configLook // the zero value asks for another check
	since  time.Time  // the start of the first look that found config so
}

func lookAtGit(files []string) gitLook {
	look := gitLook{files: files, at: time.Now()}
	for _, file := range files {
		if fi, err := os.Stat(file); err == nil {
			look.state += fmt.Sprint(fi.ModTime().UnixNano(), fi.Size())
		}
		look.state += " "
	}
	return look
}

// wantedFiles is what the settings say about the config files of a repository.
type wantedFiles struct {
	settings *manifest.Manifest
	text     string   // changes with all that goes into the files
	files    []string // below each folder
	fallback bool     // Claude Code can have the servers in its own settings
}

// wantedAt keeps the answer until the settings change, because each look at a folder asks.
func (d *Daemon) wantedAt(path string) wantedFiles {
	m := d.currentManifest()
	d.folderMu.Lock()
	defer d.folderMu.Unlock()
	f := d.folders[path]
	if f.wanted.settings == m {
		return f.wanted
	}
	w, parts := wantedFiles{settings: m}, []any{m.Broker}
	for _, slug := range slices.Sorted(maps.Keys(m.Repos)) {
		repo := m.Repos[slug]
		folder, _ := manifest.ExpandHome(repo.Path)
		if _, ours := f.worktrees[folder]; ours { // Now it has files of its own, and later it can come back.
			parts = append(parts, slug)
		}
		if repo.Path != path {
			continue
		}
		parts = append(parts, slug, repo)
		for _, name := range slices.Sorted(maps.Keys(repo.Servers)) {
			parts = append(parts, m.Servers[name])
		}
		w.files = append(w.files, renderer.AgentFiles(repo.Vendors)...)
		w.fallback = w.fallback || repo.ClaudeLocalFallback
	}
	text, _ := json.Marshal(parts)
	w.text = fmt.Sprintf("%x", sha256.Sum256(text))
	f.wanted = w
	return w
}

// configLook keeps file identities too. An editor can replace a file with one of the same size and date.
type configLook struct {
	settings string
	files    []os.FileInfo
}

func (a configLook) same(b configLook) bool {
	return a.settings == b.settings && slices.EqualFunc(a.files, b.files, sameVersion)
}

// configState takes one lstat per file. Only the renderer decides whether a change matters.
func (d *Daemon) configState(path, folder string) configLook {
	w := d.wantedAt(path)
	state := configLook{settings: w.text, files: make([]os.FileInfo, len(w.files))}
	for i, file := range w.files {
		state.files[i], _ = os.Lstat(filepath.Join(folder, file))
	}
	if w.fallback {
		state.settings += " " + d.claude.serversIn(folder)
	}
	return state
}

// claudeLook is the last look at Claude Code's own settings. It writes them all day, and only the servers count.
type claudeLook struct {
	mu      sync.Mutex
	file    os.FileInfo
	servers map[string]string
}

func (l *claudeLook) serversIn(folder string) string {
	l.mu.Lock()
	defer l.mu.Unlock()
	if fi, _ := os.Stat(renderer.ClaudeConfigPath("")); !sameVersion(fi, l.file) {
		l.file, l.servers = fi, renderer.ClaudeServers()
	}
	return l.servers[folder]
}

// lookForRules is the part about single files of a look at the folder of a repository.
func (d *Daemon) lookForRules(path string, f *repoFolder) {
	d.folderMu.Lock()
	looks := maps.Clone(f.git)
	d.folderMu.Unlock()
	for folder, last := range looks {
		look := gitLook{files: last.files, at: time.Now(), state: last.state}
		if _, err := os.Stat(folder); err == nil { // In a folder that went away Git sees nothing.
			look = lookAtGit(last.files)
		}
		if look.config, look.since = d.configState(path, folder), last.since; !look.config.same(last.config) {
			look.since = look.at
		}
		looks[folder] = look
	}
	d.folderMu.Lock()
	defer d.folderMu.Unlock()
	for folder, look := range looks {
		if last, there := f.git[folder]; there && last.at.Before(look.at) { // Else a pass knows better by now.
			f.git[folder] = look
		}
	}
}

// gitLooks returns what the last look at the folder of a repository found.
func (d *Daemon) gitLooks(path string) map[string]gitLook {
	d.folderMu.Lock()
	defer d.folderMu.Unlock()
	if f := d.folders[path]; f != nil {
		return maps.Clone(f.git)
	}
	return nil
}

// keepLooks hands over what a pass or a check found out. The next looks at the folder compare with it.
func (d *Daemon) keepLooks(path string, git map[string]gitLook) {
	d.folderMu.Lock()
	defer d.folderMu.Unlock()
	f := d.folders[path]
	if f == nil { // A command disconnected it after the check gave up the lock.
		return
	}
	looks := maps.Clone(git)
	for folder, look := range f.git {
		if last, there := looks[folder]; there && last.at.Before(look.at) { // A look since then knows better.
			looks[folder] = look
		}
	}
	f.git = looks
}

// lookAgain starts a pass over the folders in which Git can see other files than after their last one. A rule in
// .gitignore can show the access token at any time, and anybody can add a config file to Git. Git changes its index
// all day, so there is a pause between two of these passes.
func (s *repoSync) lookAgain(now map[string]gitLook, settings *manifest.Manifest, pause time.Duration) {
	if s.pass != nil || time.Now().Before(s.again) {
		return
	}
	changed := false
	for folder, look := range now {
		if last, seen := s.git[folder]; seen && last.state != look.state {
			look.config = last.config
			changed, s.git[folder] = true, look
			delete(s.right, folder)
		}
	}
	if changed {
		s.tries, s.again = 0, time.Now().Add(pause)
		s.begin(settings, s.right)
		s.pass.repair = true
	}
}

// toCheck returns the folders whose config files are not as the last pass or check left them. An editor and Git can
// take a file away for a moment, so a look some seconds later has to find the same.
func (d *Daemon) toCheck(path string, s *repoSync) map[string]configLook {
	folders := map[string]configLook{}
	for folder, look := range d.gitLooks(path) {
		if last, seen := s.git[folder]; seen && !last.config.same(look.config) && look.at.Sub(look.since) >= d.settled {
			folders[folder] = look.config
		}
	}
	return folders
}

// nextCheck returns the repository with such a folder that gets the next turn, or "".
func (d *Daemon) nextCheck(m *manifest.Manifest, syncs map[string]*repoSync) string {
	for _, slug := range slices.Sorted(maps.Keys(syncs)) {
		if s := syncs[slug]; !time.Now().Before(s.check) && len(d.toCheck(m.Repos[slug].Path, s)) > 0 {
			return slug
		}
	}
	return ""
}

// fileCheck is one turn of checkFiles.
type fileCheck struct {
	due       map[string]configLook
	seen      map[string]gitLook // see repoSync.git
	worktrees map[string]int64
	found     map[string]folderCheck
	over      bool  // the other folders have to wait for the next turn
	again     bool  // a folder needs another check, although nothing changes there
	broken    error // of the check itself
}

type folderCheck struct {
	look    gitLook
	files   []broker.ConfigFile
	exposed bool // Git sees the access token in one of the files
}

// checkFiles notes for status what `mcpscope render --check` says about the folders of toCheck. It writes no file, because
// somebody can have deleted one on purpose. It needs the lock of the manifest: a command changes one file after the
// other. A check of many folders takes several turns, as a pass does.
func (d *Daemon) checkFiles(slug, path string, s *repoSync) {
	c := &fileCheck{due: d.toCheck(path, s), seen: maps.Clone(s.git), worktrees: s.worktrees, found: map[string]folderCheck{}}
	err := d.withLock(d.root, func() error {
		m, err := manifest.Load(d.opts.ManifestPath)
		if err != nil || !getsFiles(m.Repos[slug]) || m.Repos[slug].Path != path {
			return errNotNow
		}
		return d.writeIn(path, func(stopped func() error) error {
			d.runCheck(m, slug, c, stopped)
			return stopped()
		})
	})
	if err != nil { // The check can still wait in a lost folder, and c belongs to it.
		s.check = time.Now().Add(d.quiet)
		return
	}
	if c.broken != nil {
		s.check = time.Now().Add(d.quiet)
	} else if c.again {
		s.check = time.Now().Add(d.opts.watchInterval())
	}
	s.noteCheck(slug, path, c)
	d.keepLooks(path, s.git)
}

func (d *Daemon) runCheck(m *manifest.Manifest, slug string, c *fileCheck, stopped func() error) {
	started, opts := time.Now(), renderer.Options{StateDir: d.opts.StateDir, RepoFilter: slug, EnsureExclude: true, CheckOnly: true, Stopped: stopped}
	opts.EachFolder = func(dir string, check func() ([]renderer.Action, error)) error {
		look, known := c.seen[dir]
		// A folder can come back from a repository that is not connected any more. A new worktree waits for its pass.
		_, back := c.worktrees[dir]
		want, due := c.due[dir]
		switch {
		case known && !due, !known && !back:
			return nil
		case len(c.found) > 0 && (time.Since(started) >= d.lockTurn || len(d.changed) > 0):
			c.over = true
			return fs.SkipAll
		case gitIsBusy(dir):
			c.again = true
			return nil
		case !known:
			look = lookAtGit(renderer.GitFiles(dir))
		}
		path := m.Repos[slug].Path
		look.config = d.configState(path, dir)
		if due && !look.config.same(want) { // A different save started while the check waited for the lock.
			c.again = true
			return nil
		}
		actions, err := check()
		if !look.config.same(d.configState(path, dir)) {
			c.again = true
			return nil
		}
		files, exposed := wrongFiles(slug, dir, actions)
		if err != nil {
			look.config, c.again = configLook{}, true
			files = append(files, broker.ConfigFile{Repo: slug, Folder: dir, Path: dir, Problem: err.Error()})
		}
		c.found[dir] = folderCheck{look, forOneCopy(m, opts, dir, files), exposed}
		return nil
	}
	_, c.broken = renderer.Render(m, opts)
}

// noteCheck keeps what a turn found.
func (s *repoSync) noteCheck(slug, path string, c *fileCheck) {
	if s.files == nil {
		s.files = map[string][]broker.ConfigFile{}
	}
	if delete(s.files, ""); c.broken != nil {
		s.files[""] = []broker.ConfigFile{{Repo: slug, Folder: path, Path: path, Problem: c.broken.Error()}}
	}
	pass := false
	for dir, found := range c.found {
		if s.git[dir], s.files[dir] = found.look, found.files; len(found.files) == 0 {
			delete(s.files, dir)
		}
		refused := slices.ContainsFunc(found.files, func(f broker.ConfigFile) bool { return f.Problem != "" })
		if found.exposed && s.right[dir] || s.wrong[dir] && !found.exposed && !refused {
			// Only a pass tells about the access token. And where the last one could not write a file, nothing is in the way
			// any more, so the next try does not have to wait for its time.
			pass = true
			delete(s.files, dir) // A new worktree may still be waiting for its first files.
			delete(s.right, dir)
		}
	}
	for dir := range c.due {
		if _, visited := c.found[dir]; !visited && !c.over && !c.again && c.broken == nil { // It is gone, or belongs to another repository now.
			delete(s.git, dir)
			delete(s.files, dir)
			delete(s.right, dir)
		}
	}
	if pass {
		s.begin(s.settings, s.right)
		s.pass.repair = true
	}
}

// gitIsBusy reports whether a Git command changes the files of a folder right now. A lock that is older stayed there after
// a command that ended badly.
func gitIsBusy(dir string) bool {
	lock := gitrepo.Settled(dir, 0)
	fi, err := os.Stat(lock)
	return err == nil && gitrepo.Recent(lock, fi.ModTime(), time.Minute)
}

// wrongFiles returns the files that let `mcpscope render --check` fail. exposed says that Git sees the access token in
// one: status has another item for that.
func wrongFiles(slug, dir string, actions []renderer.Action) (files []broker.ConfigFile, exposed bool) {
	for _, a := range actions {
		file := broker.ConfigFile{Repo: slug, Folder: dir, Agent: a.Vendor, Path: a.Path, Repair: a.Repair, Effect: a.Effect}
		switch {
		case a.Exposed:
			exposed = true
			continue
		case a.Status == "drift":
			_, err := os.Lstat(a.Path)
			file.Gone = errors.Is(err, fs.ErrNotExist)
		case strings.HasPrefix(a.Status, "refused"):
			file.Problem = a.Detail
		default:
			continue
		}
		files = append(files, file)
	}
	return files, exposed
}

// forOneCopy marks the files that are only out of date because they start another copy of MCPScope, such as one that somebody
// built. Each copy writes its own path for local servers, so for that one they are right, and its render changes nothing.
func forOneCopy(m *manifest.Manifest, opts renderer.Options, dir string, files []broker.ConfigFile) []broker.ConfigFile {
	for i, f := range files {
		if f.Problem != "" || f.Gone || f.Copy != "" {
			continue
		}
		opts.BinaryPath = renderer.ProgramIn(f.Path, f.Agent, dir)
		if _, err := os.Stat(opts.BinaryPath); err != nil || opts.BinaryPath == renderer.OwnProgram() {
			continue // Without that program no agent can start it.
		}
		opts.EachFolder = func(at string, check func() ([]renderer.Action, error)) error {
			if at != dir {
				return nil
			}
			actions, err := check()
			wrong, _ := wrongFiles(f.Repo, dir, actions)
			for j := i; j < len(files) && err == nil; j++ {
				if !slices.Contains(wrong, files[j]) {
					files[j].Copy = opts.BinaryPath
				}
			}
			return err
		}
		_, _ = renderer.Render(m, opts)
	}
	return files
}
