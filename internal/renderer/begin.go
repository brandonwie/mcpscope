package renderer

import (
	"cmp"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"time"

	"github.com/brandonwie/mcpscope/internal/gitrepo"
	"github.com/brandonwie/mcpscope/internal/manifest"
)

// An agent can start in a new worktree a tenth of a second after Git has made it, and a command that writes the files
// of many worktrees keeps the lock of the manifest for many seconds. So the first files come without that lock. That
// is safe because Begin only makes files that are not there. It changes nothing that a command, an agent or another
// folder can use at the same moment: no file that exists, no line for Git, no receipt and no settings of an agent.

// Begun is what Begin wrote into one worktree. The next Render of the repository has to get it, see Options.Begun.
type Begun struct {
	Repo, Folder string
	by           *reconciler
}

// errThere is the answer to Begin when a command was faster.
var errThere = errors.New("the file is there already")

// newFile is one that Begin did not put into the worktree yet.
type newFile struct {
	path string
	text []byte
}

// CanBegin reports whether Begin has something to do in a worktree. It costs a few looks at files.
func CanBegin(m *manifest.Manifest, slug, folder string) bool {
	r := beginner(m, slug, Options{})
	dir, err := filepath.EvalSymlinks(folder)
	return err == nil && r.root != "" && slices.ContainsFunc(r.repo.Vendors, func(v string) bool { return r.canBegin(dir, v) })
}

// Begin gives a new worktree its first config files. It leaves everything that is not simple to Render, and that one
// also tells what went wrong. It returns nil when it wrote nothing.
func Begin(m *manifest.Manifest, slug, folder string, opts Options) *Begun {
	opts.New, opts.EnsureExclude = []string{folder}, false
	r := beginner(m, slug, opts.complete())
	folders := r.folders()
	token, err := manifest.ReadLocalToken(r.StateDir, m.Broker.LocalTokenFile)
	if len(folders) != 2 || err != nil {
		return nil
	}
	dir := folders[1]
	if tracesIn(dir) { // somebody moved the worktree, or a command is at work in it
		return nil
	}
	r.token = token
	agents := slices.SortedStableFunc(slices.Values(r.repo.Vendors), byPlaceIn(soonest))
	agents = slices.DeleteFunc(agents, func(v string) bool { return !r.canBegin(dir, v) })
	if len(agents) == 0 {
		return nil
	}
	if r.lock = gitrepo.Settled(dir, time.Second); r.lock != "" {
		return nil
	}
	r.askGit(dir)
	for _, v := range agents {
		done := len(r.report.Actions)
		r.fresh = nil
		err := r.attach(dir, v)
		if err == nil {
			err = r.place(dir, v)
		}
		if err != nil {
			r.report.Actions = r.report.Actions[:done]
			for _, f := range r.fresh {
				delete(r.files, f.path)
			}
		}
	}
	if len(r.files) == 0 {
		return nil
	}
	return &Begun{slug, dir, r}
}

// place puts the fresh files of an agent into the worktree. Git empties a worktree folder by folder. At one that gets a
// file in the meantime it gives up, and then the rest of the checkout stays for good. So the files are ready before
// their folder comes, and it does not stay without them. After an error the files that are missing are still fresh.
func (r *reconciler) place(dir, v string) error {
	var ready []string
	for _, f := range r.fresh {
		tmp, err := os.CreateTemp(dir, TempLine)
		if err != nil {
			return err
		}
		defer os.Remove(tmp.Name())
		_, err = tmp.Write(f.text)
		if err = errors.Join(err, tmp.Close()); err != nil {
			return err
		}
		ready = append(ready, tmp.Name())
	}
	// The last look comes right before the files, because a command can be about to disconnect the repository,
	// or Git can have changed the worktree index or created index.lock.
	if err := r.stopped(); err != nil || !r.canBegin(dir, v) || r.gitChanged(dir) {
		return cmp.Or(err, errThere)
	}
	for i, f := range r.fresh {
		var err error
		if r.gitChanged(dir) {
			err = ErrFileChanged
		} else if err = os.MkdirAll(filepath.Dir(f.path), 0o700); err == nil {
			err = publish(ready[i], f.path)
		}
		if err != nil {
			for up := filepath.Dir(f.path); up != dir; up = filepath.Dir(up) {
				_ = os.Remove(up)
			}
			r.fresh = r.fresh[i:]
			return err
		}
	}
	return nil
}

func beginner(m *manifest.Manifest, slug string, opts Options) *reconciler {
	r := lookAt(m, slug, opts)
	r.codex, _ = codexServers(opts.forAllWork("codex")) // the first file turns a server on too
	r.begins, r.report, r.files, r.save = true, &Report{}, map[string]receipt{}, func() error { return nil }
	return r
}

// canBegin reports whether an agent misses its file in a worktree, and Begin may make it. The file in the main folder and
// the lines for Git show that a command has set up the agent there and that none has begun to take it away. Claude
// Code's own settings can need a change when the repository uses them.
func (r *reconciler) canBegin(dir, v string) bool {
	file := agentFiles[v][0]
	if _, err := os.Lstat(filepath.Join(dir, file)); !errors.Is(err, fs.ErrNotExist) || r.gone(dir) {
		return false
	}
	link, repo := above(dir, file)
	exclude, line, err := ExcludeFile(dir, v)
	_, main := os.Stat(filepath.Join(r.root, file))
	hidden := len(linesIn(exclude, []string{line, TempLine})) == 2
	return !link && repo == "" && err == nil && main == nil && hidden && !(v == "claude" && r.repo.ClaudeLocalFallback)
}

// gone reports whether somebody removes a folder, or did so. A worktree always has a file with the name .git, and
// that one goes with the others. A file that comes after that would be in the way.
func (r *reconciler) gone(dir string) bool {
	if dir != r.root {
		dir = filepath.Join(dir, ".git")
	}
	_, err := os.Lstat(dir)
	return errors.Is(err, fs.ErrNotExist)
}

// join adds the files of Begin to the receipts. A command can have changed everything since then. It returns the
// folders that get a visit: where such a file is gone again, somebody removes the worktree at this moment. unwanted
// are the files that have to go, because the repository does not keep that folder or that agent any more.
func (r *reconciler) join(folders, agents []string) (visit, unwanted []string) {
	every := *r
	every.New = nil
	var kept []string
	if len(r.Begun) > 0 {
		kept = every.folders()
	}
	for _, b := range r.Begun {
		for key, rec := range b.by.files {
			dir := rec.folder(key)
			if _, err := os.Lstat(key); err != nil {
				folders = slices.DeleteFunc(folders, func(f string) bool { return f == dir })
			}
			if _, err := os.Stat(dir); err != nil || r.ownEntry(dir) != "" {
				continue
			}
			if len(rec.fit(key)) >= len(r.files[key].fit(key)) { // else a command wrote the file after that
				r.files[key] = rec
			}
			if !slices.Contains(kept, dir) || !slices.Contains(agents, rec.Vendor) {
				unwanted = append(unwanted, key)
			}
		}
		for _, a := range b.by.report.Actions {
			if a.changed() {
				r.report.Actions = append(r.report.Actions, a)
			}
		}
		for dir, answers := range b.by.git {
			r.knowGit(dir, answers)
		}
	}
	return folders, unwanted
}

// Ours reports whether MCPScope still has to take the files back. The worktree can be gone, and with the settings of
// now it can have an entry of its own, or its repository has one again. Then a Render looks after the files.
func (b *Begun) Ours(m *manifest.Manifest) bool {
	_, err := os.Stat(b.Folder)
	now := reconciler{m: m} // it has no name, so an entry with the old name counts too
	return !errors.Is(err, fs.ErrNotExist) && now.ownEntry(b.Folder) == "" && Keeper(m, b.Folder) == ""
}

// TakeBack removes the files again. The repository is not connected any more. stopped is like Options.Stopped. After an
// error it can be asked again: what is gone by then stays gone.
func (b *Begun) TakeBack(stopped func() error) error {
	b.by.Stopped, b.by.report = stopped, &Report{}
	return b.by.takeBack(sortedKeys(b.by.files))[b.Folder]
}

// takeBack takes MCPScope's entries out of files that nobody looks after any more. A folder that is no worktree any
// more goes away too when nothing else is in it. One that cannot be changed does not hold up the others. stuck says
// for each of these why, and the receipts still name the files.
func (r *reconciler) takeBack(keys []string) (stuck map[string]error) {
	out := *r
	out.clean, out.agents, out.Takeover, out.begins, out.git, out.lock = true, Agents, false, false, nil, ""
	stuck = map[string]error{}
	for _, key := range keys {
		rec, known := r.files[key]
		if !known { // it went with the file before it
			continue
		}
		dir := rec.folder(key)
		left, done := r.leftBehind(dir), len(r.report.Actions)
		if left { // Git does not know the folder, so it shares nothing there.
			out.knowGit(dir, &gitAnswers{watch: gitrepo.WatchIndex(dir)})
		} else {
			out.settle(dir)
		}
		err := out.attach(dir, rec.Vendor)
		if err == nil && left && !r.CheckOnly && !r.DryRun {
			err = removeEmpty(dir)
		}
		refused := slices.IndexFunc(r.report.Actions[done:], Action.refused)
		if _, closed := readFile(key); err == nil && errors.Is(closed, fs.ErrPermission) { // nobody can tell what is in it
			err = FileError(key, closed)
		}
		switch {
		case err == nil && refused < 0 || stuck[dir] != nil:
			continue
		case refused >= 0:
			at := r.report.Actions[done+refused]
			err = fmt.Errorf("%w %s: %s", ErrRefused, Tilde(at.Path), at.Detail)
		default: // nothing else in the report says it
			_ = r.action(rec.Vendor, key, "kept", err.Error())
		}
		stuck[dir] = fmt.Errorf("MCPScope cannot take its config files out of %s: %w", Tilde(dir), err)
	}
	return stuck
}

// leftFiles returns the files of MCPScope in the folders that Git has given up. A file that comes at the moment in
// which Git empties a worktree makes it stop there: Git forgets the worktree, and the folder stays for good.
func (r *reconciler) leftFiles() (keys []string) {
	left := map[string]bool{}
	for _, key := range sortedKeys(r.files) {
		dir := r.files[key].folder(key)
		if _, known := left[dir]; !known {
			_, _, settings := r.files[key].split(key)
			left[dir] = !settings && r.leftBehind(dir) && r.ownEntry(dir) == ""
		}
		if left[dir] {
			keys = append(keys, key)
		}
	}
	return keys
}

// leftBehind reports whether a folder was a worktree of the repository until Git gave it up.
func (r *reconciler) leftBehind(dir string) bool {
	if fi, err := os.Stat(dir); dir == "" || dir == r.root || err != nil || !fi.IsDir() {
		return false
	}
	if common, _ := gitrepo.CommonDir(dir); common != "" { // another repository can be there by now
		return false
	}
	common, _ := gitrepo.CommonDir(r.root)
	return !slices.ContainsFunc(gitrepo.Worktrees(common), func(w gitrepo.Worktree) bool { return SameFolder(w.Folder, dir) })
}
