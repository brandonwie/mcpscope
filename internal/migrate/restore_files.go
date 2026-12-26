package migrate

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/brandonwie/mcpscope/internal/gitrepo"
	"github.com/brandonwie/mcpscope/internal/renderer"
)

// A config file that is still as the change left it goes back as a whole. In every other one a restore
// works on single entries: those of MCPScope go out, those that the change took away come back, and all
// that came later stays. After the entries of MCPScope went out, a file gets its whole text in one write.
// So a restore that stops anywhere can be made again, or taken back.

// folder returns the folder of the repository or worktree that a config file belongs to.
func (item *BackedUpItem) folder() string {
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
	left := err == nil && r.isAsLeft(item, now)
	if left {
		r.asLeft = append(r.asLeft, path)
	}
	if left || err == nil && item.sameAs(now) {
		r.rest[path] = text
	}
	if item.Kind == "legacy" || r.now == nil { // without settings, a backup is only about its files
		return true
	}
	if item.RealDir != "" && item.RealDir != filepath.Dir(path) {
		return false // it was behind a link of the owner, and when a change cleaned that file, it has its own item
	}
	if err == nil && item.sameAs(now) {
		_, gone := os.Stat(item.folder()) // then MCPScope still has to know what it wrote there
		return gone == nil
	}
	if r.rec.Finished() && !item.touched() { // a change that stopped can have cleaned a file that it was going to leave as it was
		return false // so what is there now is later work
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

// isAsLeft reports whether a file is still as the change left it. One that was stopped could not note that.
func (r *restoration) isAsLeft(item *BackedUpItem, now BackedUpItem) bool {
	return now.sum() != "" && (now.sum() == item.AfterSHA256 || !r.rec.Finished() && renderer.Wrote(r.state, item.OriginalPath, r.known))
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

// behindLink reports whether what a saved link leads to goes back with it: when it is gone, or when it
// is in a folder where old versions of MCPScope kept their files. Anything else belongs to the owner,
// who can use it in other places too, and no change touched it.
func (r *restoration) behindLink(item *BackedUpItem) bool {
	if item.Referent == nil {
		return false
	}
	path := item.Referent.OriginalPath
	if _, err := os.Lstat(path); err != nil {
		return true
	}
	ours := []string{realPath("~/.local/state/mcpscope/rendered"), realPath(filepath.Join(r.state, "rendered"))}
	for _, dir := range append(slices.Clone(r.folders), realPath(item.folder())) {
		ours = append(ours, filepath.Join(dir, ".local", "mcpscope"))
	}
	return within(ours, path)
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
	if r.hasOwnEntry(dir) {
		return dir, fmt.Sprintf("%s has an entry of its own now, so its files stay as they are.", renderer.Tilde(dir))
	}
	if r.rec.RepoPath == "" && !slices.Contains(r.folders, dir) {
		return dir, renderer.Tilde(dir) + " is not connected now, so its files stay as they are."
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
	if now.EntryType != "absent" { // else there is nothing that Git could see change
		if tracked, _ := renderer.GitTracked(dir, rel); tracked {
			return path, fmt.Sprintf("%s stays as it is, because Git shares it now.", renderer.Tilde(path))
		}
	}
	if item.EntryType == "file" {
		saved, _ := item.content(r.bundle)
		if why := renderer.Exposes(dir, item.Vendor, saved); why != "" {
			return path, fmt.Sprintf("%s, because it has the access token of MCPScope in it, and Git would see that: %s.", item.unlikeBefore(), why)
		}
		if _, _, err := renderer.ExcludeFile(dir, item.Vendor); err != nil && renderer.HasToken(saved) {
			return path, fmt.Sprintf("%s, because it has the access token of MCPScope in it, and MCPScope cannot hide that from Git there: %v.", item.unlikeBefore(), err)
		}
	}
	if item.isConfig() && now.EntryType == "file" && !slices.Contains(r.asLeft, path) {
		if _, err := item.config().parse(text); err != nil && item.EntryType == "file" {
			return path, fmt.Sprintf("%s, because MCPScope cannot edit it now: %v.", item.unlikeBefore(), err)
		} else if err != nil {
			return path, r.stays(item)
		}
	}
	if item.EntryType == "symlink" {
		entries, _ := os.ReadDir(path)
		for _, e := range entries {
			if !slices.Contains(ownFiles[item.Vendor], e.Name()) {
				return path, item.unlikeBefore() + ", because there are other files in it now."
			}
		}
	}
	return "", ""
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

// planFile notes in the backup what the restore is going to do with a file. After a stop, nothing else
// would tell which entries came back into it.
func (r *restoration) planFile(c *change, item *BackedUpItem) error {
	undo := c.at(item.OriginalPath)
	undo.AfterSHA256, undo.AfterMode = item.sum(), item.Mode
	if !item.isConfig() {
		return nil
	}
	now, err := undo.content(c.bundle)
	if err != nil {
		return err
	}
	saved, err := item.content(r.bundle)
	_, comes, _ := item.config().compare(now, saved)
	undo.Added = refsOf(comes)
	return err
}

// noteCleaned finds out what the cleaning took out of a config file. before is its text at that time.
func (r *restoration) noteCleaned(f configFile, before []byte) {
	now, _ := readFile(f.path)
	gone, _, ok := f.compare(before, now)
	for _, e := range gone {
		r.cleaned[f.path] = append(r.cleaned[f.path], e.key())
	}
	rest, left := r.rest[f.path]
	if !left {
		return
	}
	only := sameText(before, now)
	if !only && ok {
		after, _ := f.parse(now)
		only = f.replayed(before, takenEntries{removed: refsOf(gone)}, nil).same(after)
	}
	if only && sameText(rest, before) {
		r.rest[f.path] = now
	} else { // somebody changed it at this moment
		delete(r.rest, f.path)
	}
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
		if !r.mayGo(item, now) {
			if _, said := r.notes[path]; !said {
				r.notes[path] = r.stays(item)
			}
			return nil
		}
		if item.EntryType == "symlink" {
			if err := r.nameCovered(item); err != nil {
				return err
			}
		}
		if err := item.putBack(r.bundle, now); err != nil {
			return err
		}
		r.report(path, item.EntryType == "absent")
	}
	delete(r.notes, path)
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
	changed := len(r.cleaned[path]) > 0 // the entries of MCPScope went out of it at first
	err = editFile(path, mode, func(now []byte) (_ []byte, err error) {
		text, notes, err = r.textBack(item, taken, saved, now)
		changed = changed || err == nil && !sameText(text, now)
		return text, err
	})
	if errors.Is(err, errNoGlobal) {
		r.notes[path] = fmt.Sprintf("The servers of %s did not come back: %v.", renderer.Tilde(path), err)
		return nil
	}
	if err != nil {
		return err
	}
	if text == nil {
		item.removeFolders()
	}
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
	if rest, left := r.rest[f.path]; left && sameText(rest, now) {
		return saved, nil, nil // nobody changed it, so everything is as it was
	}
	if now == nil && (!global || item.AfterSHA256 == "absent") {
		return saved, nil, nil // it is gone, or there were only entries of MCPScope in it, so it comes back as a whole
	}
	taken.removed = r.missing(item, taken, saved, now)
	if global && !taken.any() {
		return now, nil, nil
	}
	if global && now == nil && len(taken.removed) > 0 {
		return nil, nil, fmt.Errorf("%w: it is gone", errNoGlobal)
	}
	text, notes, err = f.takeBack(saved, now, taken)
	if err != nil || global {
		return text, notes, err
	}
	if saved == nil {
		if notes = nil; text != nil {
			notes = []string{r.stays(item)}
		}
		return text, notes, nil
	}
	servers, _ := f.later(saved, now, taken)
	for _, name := range servers {
		notes = append(notes, fmt.Sprintf("%s in %s came later, so it stays.", name, renderer.Tilde(f.path)))
	}
	return text, notes, nil
}

// missing returns the entries of a saved file that have to come back: those that the change took out, and
// those that this restore cleaned away. When nobody noted what the change did to a file of a repository, or
// to the entries for its folder in the settings of Claude Code, all of them do.
func (r *restoration) missing(item *BackedUpItem, taken takenEntries, saved, now []byte) (refs []EntryRef) {
	f := item.config()
	gone, _, _ := f.compare(saved, now)
	for _, e := range gone {
		if item.Kind == "global_config" && e.server().AlreadyBrokered && renderer.WhyShared(realPath(f.path)) != "" {
			continue // the access token is in it, and writeEntries says why it stays away
		}
		unknown := f.whole && !item.ByEntry
		if len(e.Object) > 1 && !f.whole {
			if r.hasOwnEntry(e.Object[1]) {
				continue
			}
			unknown = item.AfterSHA256 == "" && !r.guessed && slices.Contains(r.folders, e.Object[1])
		}
		took := slices.ContainsFunc(taken.removed, func(ref EntryRef) bool { return ref.key() == e.key() })
		if unknown || took || slices.Contains(r.cleaned[f.path], e.key()) {
			refs = append(refs, e.EntryRef)
		}
	}
	return refs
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
		case slices.ContainsFunc(taken.added, e.EntryRef.is):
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
