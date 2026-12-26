package migrate

import (
	"bytes"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/brandonwie/mcpscope/internal/gitrepo"
	"github.com/brandonwie/mcpscope/internal/manifest"
	"github.com/brandonwie/mcpscope/internal/renderer"
	"github.com/brandonwie/mcpscope/internal/words"
)

// A config file that is still as the change left it goes back as a whole. In every other one a restore
// works on single entries: those of MCPScope go out, those that the change took away come back, and all
// that came later stays. After the entries of MCPScope went out, a file gets its whole text in one write.
// So a restore that stops anywhere can be made again, or taken back.

// folder returns the folder of the repository or worktree that a config file belongs to.
func (item *BackedUpItem) folder() string {
	if dir, _, old := strings.Cut(item.OriginalPath, oldFolder+"/"); old {
		return dir
	}
	depth := map[string]int{"claude": 1, "codex": 1, "opencode": 2, "agy": 3}[item.Vendor]
	switch base := filepath.Base(item.OriginalPath); {
	case item.Vendor == "codex" && base == "config.toml", item.Vendor == "agy" && filepath.Ext(base) == ".json":
		depth++
	}
	dir := item.OriginalPath
	for range depth {
		dir = filepath.Dir(dir)
	}
	return dir
}

// oldFolder is where old versions of MCPScope kept their files in a repository, behind links.
const oldFolder = "/.local/mcpscope"

// isConfig reports whether an item is the file with the servers of an agent in a repository. It can also be
// a link, a folder, or the file that names the plugin of Antigravity, and those go back as a whole.
func (item *BackedUpItem) isConfig() bool {
	isFile := item.EntryType == "file" || item.EntryType == "absent"
	return item.Kind == "repo_stub" && isFile && filepath.Base(item.OriginalPath) == serverFile[item.Vendor]
}

// planFiles lists the files that go back. Folders and links come first, because files can belong
// into them.
func (r *restoration) planFiles() {
	for i := range r.rec.Items {
		if item := &r.rec.Items[i]; r.goesBack(item) {
			r.files = append(r.files, item)
			if r.behindLink(item) {
				r.files = append(r.files, item.Referent)
			}
		}
	}
	slices.SortStableFunc(r.files, foldersFirst)
	for _, item := range r.files { // version 0.3 wrote into the main folder of a worktree too, and no entry lists that
		dir := item.folder()
		if item.isConfig() && !slices.ContainsFunc(r.repos, func(repo restoredRepo) bool { return slices.Contains(repo.folders, dir) }) && len(r.repos) > 0 {
			r.repos[0].folders = append(r.repos[0].folders, dir)
		}
	}
}

// goesBack reports whether the restore puts a file of a repository back. A file that stays gets
// a sentence in the report.
func (r *restoration) goesBack(item *BackedUpItem) bool {
	switch item.Kind {
	case "legacy":
		if r.rec.RepoPath == "" && !within(r.folders, item.OriginalPath) {
			return false
		}
	case "repo_stub", "foreign_plugin":
	default:
		return false
	}
	path := item.OriginalPath
	now, text, err := describe(path)
	if err == nil && isLeft(item.AfterSHA256, now) {
		r.asLeft = append(r.asLeft, path)
	}
	if r.now == nil { // without settings, a backup is only about its files
		return true
	}
	if item.RealDir != "" && item.RealDir != filepath.Dir(path) {
		return false // it was behind a link of the owner, and when a change cleaned that file, it has its own item
	}
	if err == nil && item.sameAs(now) {
		_, gone := os.Stat(item.folder()) // then MCPScope still has to know what it wrote there
		return gone == nil
	}
	if !item.touched() { // what is there now is later work
		return false
	}
	if err == nil && r.madeAgain(item, now) {
		return false
	}
	about, reason := r.obstacle(item, now, text)
	if reason != "" {
		r.notes[about] = reason
	}
	return about == ""
}

// onlyOurs reports whether nobody but MCPScope wrote into a file since the change, or since the backup. now is its text.
func (r *restoration) onlyOurs(item *BackedUpItem, now []byte) bool {
	undo := r.undo.at(item.OriginalPath)
	was := undo.target().sum()
	return sumOf(now) == undo.AfterSHA256 && (was == item.AfterSHA256 || was == item.target().sum())
}

// madeAgain reports whether somebody made a saved folder again after the change, such as B3 its plugin.
// That is later work. A folder of MCPScope gets its files back one by one, so it needs no sentence.
func (r *restoration) madeAgain(item *BackedUpItem, now BackedUpItem) bool {
	path := item.OriginalPath
	if item.EntryType != "dir" || now.EntryType == "absent" || slices.Contains(r.asLeft, path) {
		return false
	}
	if slices.ContainsFunc(r.rec.Items, func(file BackedUpItem) bool { return within([]string{path}, file.OriginalPath) }) {
		return now.EntryType == "dir"
	}
	r.notes[path] = renderer.Tilde(path) + " is there again, so it stays as it is now."
	return true
}

// behindLink reports whether what a saved link leads to goes back with it: when it is gone and Git does not share it.
// Anything else belongs to the owner, who can use it in other places too, and no change touched it. When nobody noted
// what the change did, it also goes back in a folder where old versions of MCPScope kept their files.
func (r *restoration) behindLink(item *BackedUpItem) bool {
	if item.Referent == nil {
		return false
	}
	path, dir := item.Referent.OriginalPath, realPath(item.folder())
	if _, err := os.Lstat(path); err != nil {
		tracked, _ := renderer.GitTracked(dir, strings.TrimPrefix(path, dir+"/"))
		return !tracked || !within([]string{dir}, path)
	}
	ours := []string{realPath("~/.local/state/mcpscope/rendered"), realPath(filepath.Join(r.state, "rendered"))}
	for _, dir := range append(slices.Clone(r.folders), dir) {
		ours = append(ours, dir+oldFolder)
	}
	return item.AfterSHA256 == "" && within(ours, path)
}

// within reports whether a path is below one of the folders.
func within(folders []string, path string) bool {
	return slices.ContainsFunc(folders, func(dir string) bool { return strings.HasPrefix(path, dir+"/") })
}

// obstacle says what is in the way of a config file and why it cannot go back. about is empty when
// nothing is, and reason when nobody has to know. text is what is in the file now.
func (r *restoration) obstacle(item *BackedUpItem, now BackedUpItem, text []byte) (about, reason string) {
	path, dir := item.OriginalPath, item.folder()
	if r.otherOwner(dir) != "" {
		return dir, "" // the renderer writes the files there, when it is still connected: see planRepos
	}
	if fi, err := os.Stat(dir); err != nil || !fi.IsDir() {
		return dir, renderer.Tilde(dir) + " is gone, so its files did not come back."
	}
	if why := r.moved(dir); why != "" {
		return dir, why + r.filesStay(dir)
	}
	if r.hasOwnEntry(dir) {
		return dir, fmt.Sprintf("%s has an entry of its own now, so its files stay as they are.", renderer.Tilde(dir))
	}
	if r.rec.RepoPath == "" && !slices.Contains(r.folders, dir) {
		return dir, renderer.Tilde(dir) + " is not connected now" + r.filesStay(dir)
	}
	rel, err := filepath.Rel(dir, path)
	if err != nil {
		return path, err.Error()
	}
	for parent := filepath.Dir(rel); parent != "."; parent = filepath.Dir(parent) {
		at := filepath.Join(dir, parent)
		fi, err := os.Lstat(at)
		if err != nil || fi.IsDir() || r.linkGoesAway(at) {
			continue
		}
		if item.EntryType == "absent" || r.notes[at] != "" {
			return path, "" // nothing has to come back, or there is a sentence about the whole folder
		}
		kind := "link"
		if fi.Mode().IsRegular() {
			kind = "file"
		}
		return path, fmt.Sprintf("%s, because %s is a %s now.", item.unlikeBefore(), renderer.Tilde(at), kind)
	}
	switch left := slices.Contains(r.asLeft, path); {
	case now.EntryType == "symlink" && !left:
		return path, fmt.Sprintf("%s, because it is a link to %s now.", item.unlikeBefore(), renderer.Tilde(now.SymlinkTarget))
	case now.EntryType == "dir" && item.EntryType == "file" && !left:
		return path, item.unlikeBefore() + ", because it is a folder now."
	case now.EntryType == "file" && item.EntryType == "dir" && !left:
		return path, item.unlikeBefore() + ", because it is a file now."
	}
	if lock := gitrepo.Settled(dir, time.Second); lock != "" {
		r.leftOut = true
		return path, fmt.Sprintf("%s stays as it is, because Git is changing this folder at the moment. If no Git command runs here, delete %s.%s", renderer.Tilde(path), lock, r.backupCopyNote(item))
	}
	r.watchPath(path, dir)
	if _, locErr := gitrepo.Locate(dir); !gitrepo.IsOutside(locErr) {
		if locErr != nil {
			r.leftOut = true
			return path, fmt.Sprintf("%s stays as it is, because Git gave no answer: %v.%s", renderer.Tilde(path), locErr, r.backupCopyNote(item))
		}
		tracked, err := renderer.GitTracked(dir, rel)
		if err != nil {
			r.leftOut = true
			return path, fmt.Sprintf("%s stays as it is, because Git gave no answer: %v.%s", renderer.Tilde(path), err, r.backupCopyNote(item))
		}
		if tracked {
			r.leftOut = true
			if now.EntryType == "absent" { // a deletion is a change too, and somebody can still take it back in Git
				return path, item.unlikeBefore() + ", because Git shares it now." + r.backupCopyNote(item)
			}
			return path, fmt.Sprintf("%s stays as it is, because Git shares it now.%s", renderer.Tilde(path), r.backupCopyNote(item))
		}
	}
	if item.EntryType == "file" {
		saved, _ := item.content(r.bundle)
		if why := renderer.Exposes(dir, item.Vendor, saved); why != "" {
			r.leftOut = true
			return path, fmt.Sprintf("%s, because it has the access token of MCPScope in it, and Git would see that: %s.%s", item.unlikeBefore(), why, r.backupCopyNote(item))
		}
		if why := r.hidesOther(dir, item.Vendor); why != "" && renderer.HasToken(saved) {
			r.leftOut = true
			return path, fmt.Sprintf("%s, because it has the access token of MCPScope in it. %s.%s", item.unlikeBefore(), why, r.backupCopyNote(item))
		}
		if _, _, err := renderer.ExcludeFile(dir, item.Vendor); err != nil && renderer.HasToken(saved) {
			r.leftOut = true
			return path, fmt.Sprintf("%s, because it has the access token of MCPScope in it, and MCPScope cannot hide that from Git there: %v.%s", item.unlikeBefore(), err, r.backupCopyNote(item))
		}
	}
	if item.isConfig() && now.EntryType == "file" && !slices.Contains(r.asLeft, path) {
		if _, err := item.config().parse(text); err != nil && item.EntryType == "file" {
			return path, fmt.Sprintf("%s, because MCPScope cannot edit it now: %v.", item.unlikeBefore(), err)
		} else if err != nil {
			return path, r.stays(item)
		}
	}
	if why := item.crowded(); why != "" {
		return path, why
	}
	return "", ""
}

// hidesOther says why Git would not see a file of the owner in another worktree any more with the config of an agent in a
// folder, or "".
func (r *restoration) hidesOther(dir, agent string) string {
	for _, repo := range r.repos {
		if slices.Contains(repo.folders, dir) {
			return renderer.HidesOther(r.goal(repo))(dir, agent)
		}
	}
	return ""
}

// filesStay is the end of the sentence about a folder in which no file goes back. It says what is with the entries of
// MCPScope: a folder that is connected loses them all the same, see cleans, and nobody else keeps them up to date.
func (r *restoration) filesStay(dir string) string {
	has := slices.ContainsFunc(renderer.Agents, func(agent string) bool {
		text, _ := os.ReadFile(renderer.ConfigFile(dir, agent))
		return renderer.HasToken(text)
	})
	switch {
	case !has || renderer.KeptBy(r.now, dir) != "":
		return ", so its files stay as they are."
	case connectedAt(r.now, dir) != "":
		return ", so only the entries of MCPScope went out of its files."
	}
	return ", so its files stay as they are. The entries of MCPScope are still in them."
}

// crowded says that a link cannot come back, because somebody else has files in the folder that is there now, or "".
func (item *BackedUpItem) crowded() string {
	if item.EntryType != "symlink" {
		return ""
	}
	entries, _ := os.ReadDir(item.OriginalPath)
	for _, e := range entries {
		if !slices.Contains(ownFiles[item.Vendor], e.Name()) {
			return item.unlikeBefore() + ", because there are other files in it now."
		}
	}
	return ""
}

// unlikeBefore is the first half of the sentence about an item that stays as it is now.
func (item *BackedUpItem) unlikeBefore() string {
	path := renderer.Tilde(item.OriginalPath)
	switch item.EntryType {
	case "absent":
		return path + " stays"
	case "symlink":
		return path + " did not become a link to " + renderer.Tilde(item.SymlinkTarget) + " again"
	}
	return path + " did not come back"
}

// otherOwner returns the folder of another repository that a folder belonged to before the change,
// itself or as a worktree, or "". The backup of the change has files of it only when a server opened
// there for an agent.
func (r *restoration) otherOwner(dir string) string {
	own := realPath(r.rec.RepoPath)
	if r.rec.RepoPath == "" || realPath(dir) == own {
		return ""
	}
	owner := connectedAt(r.before, dir)
	if place, err := gitrepo.Locate(dir); owner == "" && err == nil {
		owner = connectedAt(r.before, place.Main)
	}
	if folder := repoFolder(r.before.Repos[owner]); owner != "" && folder != own {
		return folder
	}
	return ""
}

// moved says where a folder belongs when that is not the repository of the change any more: somebody removed the
// worktree, and put something else in its place. It is "" when nobody did, when the folder is gone, or when the backup
// does not tell. The main folder can also have another place by now. Then its Git folder is gone, and the new one still
// has the lines of MCPScope.
func (r *restoration) moved(dir string) string {
	was := []string{r.rec.GitFolder}
	for _, item := range r.rec.Items {
		if item.Kind == "exclude" {
			was = append(was, filepath.Dir(filepath.Dir(item.OriginalPath)))
		}
	}
	place, _ := gitrepo.Locate(dir)
	same := func(folder string) bool {
		return folder != "" && place.Common != "" && renderer.SameFolder(folder, place.Common)
	}
	there := func(path string) bool { _, err := os.Stat(path); return err == nil }
	ours := func(agent string) bool {
		path, line, _ := renderer.ExcludeFile(dir, agent)
		text, _ := os.ReadFile(path)
		return slices.Contains(lineSet(text), line)
	}
	switch {
	case !there(dir), len(was) == 1 && was[0] == "", slices.ContainsFunc(was, same):
		return ""
	case !slices.ContainsFunc(was, there) && renderer.KeptBy(r.now, dir) == "" && slices.ContainsFunc(renderer.Agents, ours):
		return ""
	case place.Common == "" && realPath(dir) == realPath(r.rec.RepoPath): // it can be without Git for a while
		return ""
	case place.Common == "":
		return renderer.Tilde(dir) + " is no worktree of this repository any more"
	case !place.Linked():
		return renderer.Tilde(dir) + " is another repository now"
	}
	return renderer.Tilde(dir) + " belongs to " + renderer.Tilde(place.Main) + " now"
}

// hasOwnEntry reports whether a folder is connected on its own now, and is not the one that the change was about.
func (r *restoration) hasOwnEntry(dir string) bool {
	return r.rec.RepoPath != "" && realPath(dir) != realPath(r.rec.RepoPath) && connectedAt(r.now, dir) != ""
}

// linkGoesAway reports whether the backup has a real folder where a link is now, and that link is the one of
// the change. Another one stays, and then no file may go through it.
func (r *restoration) linkGoesAway(path string) bool {
	now, _, _ := describe(path)
	return slices.ContainsFunc(r.rec.Items, func(item BackedUpItem) bool {
		return item.OriginalPath == path && item.EntryType == "dir" && item.AfterSHA256 == now.sum()
	})
}

// sameText reports whether two files are the same. nil is no file, and that is not an empty one.
func sameText(a, b []byte) bool { return bytes.Equal(a, b) && (a == nil) == (b == nil) }

// fileSteps returns a step for each file that goes back.
func (r *restoration) fileSteps() (steps []func() error) {
	for _, item := range r.files {
		steps = append(steps, func() error { return r.putFileBack(item) })
	}
	return steps
}

// watchPath snapshots the working tree index state before Git is asked about path,
// keyed by full path so checking another file in the same folder never overwrites this watch.
func (r *restoration) watchPath(path, dir string) gitrepo.IndexWatch {
	if r.watches == nil {
		r.watches = map[string]gitrepo.IndexWatch{}
	}
	w := gitrepo.WatchIndex(dir)
	r.watches[path] = w
	return w
}

// backupCopyNote says where the backup holds a copy of item (or the backup folder itself).
func (r *restoration) backupCopyNote(item *BackedUpItem) string {
	if note := r.copyOf(item); note != "" {
		return note
	}
	return " The backup is in " + renderer.Tilde(r.bundle) + "."
}

// gitGuard checks that Git has not started changing or tracking item's path since plan time.
// In the normal case (no retry and this path's own watch unchanged) it runs no Git process; on a
// change or retry it waits a bounded time for index.lock and re-asks Git before returning a pre-rename guard.
func (r *restoration) gitGuard(item *BackedUpItem, saved []byte, retry bool) (ready func() error, note string) {
	if item.Kind == "global_config" {
		return nil, ""
	}
	dir, path := item.folder(), item.OriginalPath
	if dir == "" {
		return nil, ""
	}
	if r.watches == nil {
		r.watches = map[string]gitrepo.IndexWatch{}
	}
	w, ok := r.watches[path]
	if !retry && ok && !w.Changed() {
		return func() error {
			if w.Changed() {
				return renderer.ErrFileChanged
			}
			return nil
		}, ""
	}
	var lock string
	if retry || (ok && w.Changed()) {
		lock = gitrepo.WaitLock(dir, time.Second)
	} else {
		lock = gitrepo.Settled(dir, time.Second)
	}
	if lock != "" {
		return nil, fmt.Sprintf("%s stays as it is, because Git is changing this folder at the moment. If no Git command runs here, delete %s.%s", renderer.Tilde(path), lock, r.backupCopyNote(item))
	}
	w = gitrepo.WatchIndex(dir)
	r.watches[path] = w
	if rel, err := filepath.Rel(dir, path); err == nil {
		if _, locErr := gitrepo.Locate(dir); !gitrepo.IsOutside(locErr) {
			if locErr != nil {
				return nil, fmt.Sprintf("%s stays as it is, because Git gave no answer: %v.%s", renderer.Tilde(path), locErr, r.backupCopyNote(item))
			}
			if tracked, err := renderer.GitTracked(dir, rel); err != nil {
				return nil, fmt.Sprintf("%s stays as it is, because Git gave no answer: %v.%s", renderer.Tilde(path), err, r.backupCopyNote(item))
			} else if tracked {
				return nil, fmt.Sprintf("%s stays as it is, because Git shares it now.%s", renderer.Tilde(path), r.backupCopyNote(item))
			}
		}
		if item.EntryType == "file" && len(saved) > 0 && renderer.HasToken(saved) {
			if why := renderer.Exposes(dir, item.Vendor, saved); why != "" {
				return nil, fmt.Sprintf("%s, because it has the access token of MCPScope in it, and Git would see that: %s.%s", item.unlikeBefore(), why, r.backupCopyNote(item))
			}
			if _, _, err := renderer.ExcludeFile(dir, item.Vendor); err != nil {
				return nil, fmt.Sprintf("%s, because it has the access token of MCPScope in it, and MCPScope cannot hide that from Git there: %v.%s", item.unlikeBefore(), err, r.backupCopyNote(item))
			}
		}
	}
	return func() error {
		if w.Changed() {
			return renderer.ErrFileChanged
		}
		return nil
	}, ""
}

// putFileBack makes one path what it has to be after the restore.
func (r *restoration) putFileBack(item *BackedUpItem) (err error) {
	path := item.OriginalPath
	defer func() {
		if err != nil {
			err = renderer.FileError(path, err)
		}
	}()
	now, _, err := describe(path)
	if err != nil {
		return err
	}
	if item.isConfig() && r.now != nil && (now.EntryType == "file" || now.EntryType == "absent") {
		return r.putEntriesBack(item, takenEntries{item.Removed, item.Added})
	}
	if !item.sameAs(now) {
		text, err := item.content(r.bundle)
		if err != nil {
			return err
		}
		retry := false
		skipped := false
		err = renderer.Again(func() error {
			cur, _, derr := describe(path)
			if derr != nil {
				return derr
			}
			if item.sameAs(cur) {
				return nil
			}
			ready, gitNote := r.gitGuard(item, text, retry)
			retry = true
			if gitNote != "" {
				r.notes[path] = gitNote
				r.leftOut = true
				skipped = true
				return nil
			}
			why := item.crowded() // somebody can have worked there since the plan
			if why == "" && !r.mayGo(item, cur) {
				why = r.stays(item)
			}
			if why != "" {
				if _, said := r.notes[path]; !said {
					r.notes[path] = why
				}
				skipped = true
				return nil
			}
			if item.EntryType == "symlink" {
				if err := r.nameCovered(item); err != nil {
					return err
				}
			}
			return r.undo.putBackGuarded(r.undo.at(path).place(), item, text, r.bundle, cur, ready)
		})
		if skipped {
			return nil
		}
		if errors.Is(err, renderer.ErrFileChanged) { // somebody made a file there a moment ago
			r.notes[path] = r.stays(item)
			return nil
		}
		if err != nil {
			return err
		}
		r.report(path, item.EntryType == "absent")
	}
	maps.DeleteFunc(r.notes, func(about, _ string) bool { return about == path || within([]string{path}, about) })
	if f, saved, now, err := item.around(r.bundle); err == nil && f.hasAll(saved, now) { // behind a link there can be less now
		r.inPlace = append(r.inPlace, path)
	}
	return nil
}

// report puts a path into one of the two lists of what the restore did.
func (r *restoration) report(path string, removed bool) {
	list := &r.rep.RestoredItems
	if removed {
		list = &r.rep.RemovedPaths
	}
	if !slices.Contains(*list, path) { // the cleaning can have removed it
		*list = append(*list, path)
	}
}

// mayGo reports whether what stands in the place of an item may go away for it. That is never the work of
// the owner. A folder was as the change left it when the restore began, and since then the cleaning can
// have taken files out.
func (r *restoration) mayGo(item *BackedUpItem, now BackedUpItem) bool {
	path := item.OriginalPath
	asLeft := now.EntryType == "absent" || slices.Contains(r.asLeft, path)
	switch {
	case item.Kind == "legacy" && item.AfterSHA256 != "": // nothing in it says whose it is, so only the notes count
		return asLeft
	case item.Kind != "repo_stub":
		return item.EntryType != "absent" || now.EntryType != "dir" || asLeft
	case filepath.Base(path) == "plugin.json" && item.EntryType == "absent": // servers of the owner beside it can need it
		config := filepath.Join(filepath.Dir(path), serverFile["agy"])
		_, err := os.Lstat(config)
		came := slices.ContainsFunc(r.rec.Items, func(i BackedUpItem) bool { return i.OriginalPath == config && i.EntryType == "absent" })
		return asLeft && !(came && err == nil)
	case filepath.Base(path) == "plugin.json", item.EntryType == "absent":
		return asLeft
	}
	return true
}

// stays says that a file is not as the backup has it, because its owner has something in it now.
func (r *restoration) stays(item *BackedUpItem) string {
	note := item.unlikeBefore() + ", because it has other content now."
	if item.EntryType != "absent" {
		return note
	}
	text, err := os.ReadFile(item.OriginalPath)
	if err == nil && !renderer.HasToken(text) && (r.next == nil || r.writer(item.folder(), item.Vendor) == "") {
		note += " The entries of MCPScope are out of it."
	}
	return note
}

// nameCovered names what somebody put into the place of a link since the change. The file behind the link
// is not ours to change.
func (r *restoration) nameCovered(item *BackedUpItem) error {
	f, saved, now, err := item.around(r.bundle)
	if err != nil || now == nil || slices.Contains(r.asLeft, item.OriginalPath) {
		return err
	}
	servers, more := f.later(saved, now, takenEntries{item.Removed, item.Added})
	for _, name := range servers {
		r.covered = append(r.covered, name+" in "+renderer.Tilde(item.OriginalPath))
	}
	if more && item.ByEntry {
		r.covered = append(r.covered, "Another change in "+renderer.Tilde(f.path))
	}
	return nil
}

// putEntriesBack gives a config file its entries back.
func (r *restoration) putEntriesBack(item *BackedUpItem, taken takenEntries) error {
	saved, err := item.content(r.bundle)
	if err != nil {
		return err
	}
	path, mode, global := item.OriginalPath, os.FileMode(item.file().Mode), item.Kind == "global_config"
	if _, err := os.Stat(path); err == nil && global {
		mode = 0 // the owner can have changed that
	}
	var text []byte
	var notes []string
	changed := len(r.took(path)) > 0 // the entries of MCPScope went out of it at first
	skipped := false
	if global {
		retry := false
		err = renderer.Again(func() error {
			target, resErr := renderer.ResolveTarget(path)
			if resErr != nil {
				r.notes[path] = fmt.Sprintf("%s stays as it is, because Git gave no answer: %v.%s", renderer.Tilde(path), resErr, r.backupCopyNote(item))
				r.leftOut = true
				skipped = true
				return nil
			}
			base, _, baseErr := renderer.ExistingBase(target)
			if baseErr != nil {
				r.notes[path] = fmt.Sprintf("%s stays as it is, because Git gave no answer: %v.%s", renderer.Tilde(target), baseErr, r.backupCopyNote(item))
				r.leftOut = true
				skipped = true
				return nil
			}
			var ready func() error
			var whyShared string
			if _, locErr := gitrepo.Locate(base); !gitrepo.IsOutside(locErr) {
				if locErr != nil {
					r.notes[path] = fmt.Sprintf("%s stays as it is, because Git gave no answer: %v.%s", renderer.Tilde(target), locErr, r.backupCopyNote(item))
					r.leftOut = true
					skipped = true
					return nil
				}
				var lock string
				if retry {
					lock = gitrepo.WaitLock(base, time.Second)
				} else {
					lock = gitrepo.Settled(base, time.Second)
				}
				if lock != "" {
					r.notes[path] = fmt.Sprintf("%s stays as it is, because Git is changing this folder at the moment. If no Git command runs here, delete %s.%s", renderer.Tilde(target), lock, r.backupCopyNote(item))
					r.leftOut = true
					skipped = true
					return nil
				}
				w := gitrepo.WatchIndex(base)
				whyShared = renderer.WhyShared(target)
				ready = func() error {
					if w.Changed() {
						return renderer.ErrFileChanged
					}
					return nil
				}
			}
			retry = true
			return r.undo.editFileOnce(path, mode, ready, func(now []byte) (_ []byte, err error) {
				text, notes, err = r.textBack(item, taken, saved, now)
				if err == nil && !sameText(text, now) {
					if (whyShared != "" && whyShared != renderer.OpenReason) || (whyShared == renderer.OpenReason && renderer.HasToken(text)) {
						r.notes[path] = fmt.Sprintf("%s stays as it is: %s.%s", renderer.Tilde(target), whyShared, r.backupCopyNote(item))
						r.leftOut = true
						skipped = true
						return now, nil
					}
				}
				changed = changed || err == nil && !sameText(text, now)
				return text, err
			})
		})
	} else {
		retry := false
		err = renderer.Again(func() error {
			ready, gitNote := r.gitGuard(item, saved, retry)
			retry = true
			if gitNote != "" {
				r.notes[path] = gitNote
				r.leftOut = true
				skipped = true
				return nil
			}
			return r.undo.editFileOnce(path, mode, ready, func(now []byte) (_ []byte, err error) {
				text, notes, err = r.textBack(item, taken, saved, now)
				changed = changed || err == nil && !sameText(text, now)
				return text, err
			})
		})
	}
	if skipped {
		return nil
	}
	if errors.Is(err, errNoGlobal) {
		r.notes[path] = fmt.Sprintf("The servers of %s did not come back: %v.", renderer.Tilde(path), err)
		return nil
	}
	if err != nil {
		return err
	}
	item.removeFolders()
	if changed && (text == nil || saved != nil || global) { // else it stays, and a sentence says why
		r.report(path, text == nil)
	}
	if delete(r.notes, path); len(notes) > 0 {
		r.notes[path] = strings.Join(notes, " ")
	}
	if item.config().hasAll(saved, text) { // else its owner has another entry with that name
		r.inPlace = append(r.inPlace, path)
	}
	return nil
}

// textBack returns the text of a config file after the restore. now is the one without the entries of
// MCPScope.
func (r *restoration) textBack(item *BackedUpItem, taken takenEntries, saved, now []byte) (text []byte, notes []string, err error) {
	f, global := item.config(), item.Kind == "global_config"
	if !global && r.onlyOurs(item, now) {
		return saved, nil, nil // nobody changed it, so everything is as it was
	}
	if now == nil && r.wentAway(item) {
		return nil, nil, nil // see nameGone
	}
	// It was gone, or MCPScope made it again after that, or nobody noted what version 0.3 left. Else its owner took his part out.
	gone := r.undo.at(item.OriginalPath).target().EntryType == "absent" || item.AfterSHA256 == "" || r.rec.Finished() && r.cameAgain(item.OriginalPath)
	if now == nil && (!global && gone || item.AfterSHA256 == "absent") {
		return saved, nil, nil // so it comes back as a whole
	}
	taken.removed, notes = r.missing(item, taken, saved, now)
	switch {
	case now == nil && len(taken.removed)+len(notes) == 0 && !gone && saved != nil && r.rec.Finished(): // of others, nameGone tells
		return nil, []string{item.unlikeBefore() + ", because somebody took everything but the entries of MCPScope out of it since then." + r.copyOf(item)}, nil
	case global && !taken.any(), now == nil && len(taken.removed) == 0:
		return now, notes, nil
	case global && now == nil:
		return nil, nil, fmt.Errorf("%w: it is gone", errNoGlobal)
	}
	if item.AfterSHA256 == "" { // version 0.3 noted nothing, and an empty group can still be where its entries were
		taken.added = append(taken.added, EntryRef{Object: []string{"mcp", "servers"}, SHA256: "none"})
	}
	text, stay, err := f.takeBack(saved, now, taken)
	if notes = append(notes, stay...); err != nil || global {
		return text, notes, err
	}
	if saved == nil {
		if text == nil {
			return nil, nil, nil
		}
		return text, append([]string{r.stays(item)}, notes...), nil
	}
	servers, _ := f.later(saved, now, taken)
	for _, name := range servers {
		notes = append(notes, fmt.Sprintf("%s in %s came later, so it stays.", name, renderer.Tilde(f.path)))
	}
	return text, notes, nil
}

// cameAgain reports whether MCPScope made a config file again since the change, because somebody had deleted it.
func (r *restoration) cameAgain(path string) bool {
	times := func(c *change) (n int) {
		for i := range c.Items {
			if item := &c.Items[i]; item.Kind == "receipt" {
				text, _ := item.content(c.bundle) // what nobody can read counts nothing
				n += renderer.MadeAgain(text, path)
			}
		}
		return n
	}
	return times(r.undo) > times(&change{BackupRecord: r.rec, bundle: r.bundle})
}

// wentAway reports whether a file was gone already when this restore began, after a change that was stopped and that
// did not take it away. When the change reached its end, a file that is gone comes back.
func (r *restoration) wentAway(item *BackedUpItem) bool {
	return !r.rec.Finished() && item.AfterSHA256 != "" && item.AfterSHA256 != "absent" && r.undo.at(item.OriginalPath).target().EntryType == "absent"
}

// missing returns the entries of a saved file that have to come back: those that the change took out, and
// those that this restore cleaned away. When nobody noted what the change did to a file of a repository, or to the
// entries for its folder in the settings of Claude Code, those come back that it can have replaced. notes names the
// others, and those with the access token of MCPScope that Git would share now.
func (r *restoration) missing(item *BackedUpItem, taken takenEntries, saved, now []byte) (refs []EntryRef, notes []string) {
	f := item.config()
	var shared string
	if item.Kind == "global_config" {
		shared = renderer.WhyShared(realPath(f.path))
	}
	token, open := r.accessToken(), []string{}
	gone, _, _ := f.compare(saved, now)
	there := map[string]globalEntry{}
	if g, err := f.parse(now); err == nil {
		there = g.byKey()
	}
	for _, e := range gone {
		unknown := f.whole && !item.ByEntry
		if len(e.Object) > 1 && !f.whole {
			if r.hasOwnEntry(e.Object[1]) {
				continue
			}
			unknown = item.AfterSHA256 == "" && !r.guessed && slices.Contains(r.folders, e.Object[1])
		}
		took := slices.ContainsFunc(slices.Concat(taken.removed, r.took(f.path)), func(ref EntryRef) bool { return ref.key() == e.key() })
		_, changed := there[e.key()]
		if unknown && !took && !changed && len(e.Object) > 0 && !e.server().AlreadyBrokered && !servedAs(r.answered(), e) {
			notes = append(notes, item.notTraced(e))
			continue
		}
		switch {
		case !unknown && !took:
		case shared != "" && token != "" && strings.Contains(e.text, token) && !slices.ContainsFunc(r.took(f.path), e.is): // it was not there right before
			open = append(open, e.Name)
		default:
			refs = append(refs, e.EntryRef)
		}
	}
	if slices.Sort(open); len(open) > 0 {
		notes = append(notes, fmt.Sprintf("%s did not come back into %s: %s.", words.List(slices.Compact(open)), renderer.Tilde(realPath(f.path)), shared))
	}
	return refs, notes
}

// notTraced says why an entry that is missing stays away, when the backup does not say what the change did.
func (item *BackedUpItem) notTraced(e globalEntry) string {
	return fmt.Sprintf("%s was in %s before this change and is not there now. It did not come back, because nothing says that the change removed it.", e.Name, renderer.Tilde(item.OriginalPath))
}

// answered returns the servers of MCPScope that the repository of the change had before it or after it, or all of them
// when that is not known.
func (r *restoration) answered() map[string]manifest.ServerConfig {
	list, all := map[string]manifest.ServerConfig{}, map[string]manifest.ServerConfig{}
	for _, m := range []*manifest.Manifest{r.before, r.after} {
		if m == nil {
			continue
		}
		maps.Copy(all, m.Servers)
		for name := range m.Repos[connectedAt(m, realPath(r.rec.RepoPath))].Servers {
			list[name] = m.Servers[name]
		}
	}
	if len(list) == 0 {
		return all
	}
	return list
}

// later finds what somebody did in a config file after a change: the servers that came, and whether there
// is more. taken is what the change did.
func (f configFile) later(saved, now []byte, taken takenEntries) (servers []string, more bool) {
	removed, added, ok := f.compare(saved, now)
	if !ok {
		return nil, true
	}
	has := func(refs []EntryRef, e globalEntry) bool {
		return slices.ContainsFunc(refs, func(ref EntryRef) bool { return ref.key() == e.key() })
	}
	for _, e := range added {
		switch {
		case slices.ContainsFunc(taken.added, e.is):
		case len(e.Object) == 0 || has(refsOf(removed), e) || has(taken.added, e): // it is not new, only different
			more = true
		default:
			servers = append(servers, e.Name)
		}
	}
	more = more || slices.ContainsFunc(removed, func(e globalEntry) bool { return !has(taken.removed, e) })
	old, _ := f.parse(saved)
	g, _ := f.parse(now)
	return servers, more || old.around() != g.around()
}

// around returns the text of a Codex config around its servers.
func (g *globalConfig) around() string {
	servers, all := map[string]bool{}, g.byKey()
	for _, e := range all {
		servers[e.Name] = true
	}
	text, _ := renderer.RemoveCodexServers(g.toml, servers)
	return strings.TrimSpace(text)
}
