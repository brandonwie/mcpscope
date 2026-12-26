package migrate

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/brandonwie/mcpscope/internal/renderer"
)

// notesFile is in the backup of a change. It gets a line for each write right before the write, and the end of the
// line after it. So only the last line leaves it open whether it came to that.
const notesFile = "written"

// written is one line of the notes.
type written struct {
	Path  string         `json:"path"`
	Was   string         `json:"was"`   // the sum of the path right before the write
	Items []BackedUpItem `json:"items"` // the places that the write changes, as the backup has them after it
}

// errOthers says why a place stays as it is.
var errOthers = errors.New("somebody else changed it at the same time")

// mixed is the AfterSHA256 of a place where nobody can tell the work of somebody else from that of the change. No file
// has this sum.
const mixed = "changed by somebody else too"

// options are those of a renderer whose writes belong to the change.
func (c *change) options() renderer.Options {
	return renderer.Options{StateDir: c.state, Writing: c.writing}
}

// writing makes a write of the renderer.
func (c *change) writing(w renderer.Write, do func() error) error {
	w.Path = c.named(w.Path)
	if c.placeOf(w.Path) == nil && w.Agent != "" { // in a worktree that somebody made a moment ago
		if err := c.save("repo_stub", w.Agent, w.Path); err != nil {
			return err
		}
	}
	after := &BackedUpItem{EntryType: "absent"}
	if w.Link != "" {
		after = &BackedUpItem{EntryType: "symlink", SymlinkTarget: w.Link}
	} else if w.Text != nil {
		after = &BackedUpItem{EntryType: "file", SHA256: digest(w.Text), Mode: uint32(w.Mode)}
	}
	return c.put(w.Path, after, w.Text, do)
}

// put makes one write, and notes it before that. after is what the path becomes, and text what a file has then. do is one
// step on the disk. When it fails, the path is as it was, so the note goes away again.
func (c *change) put(path string, after *BackedUpItem, text []byte, do func() error) error {
	now, old, err := describe(path)
	if err != nil {
		return err
	}
	place := c.placeOf(path)
	if place == nil {
		return fmt.Errorf("the backup does not have %s", renderer.Tilde(path))
	}
	item := *place
	apart, err := c.meet(&item, path, now, old)
	if err == nil {
		err = c.became(&item, path, after, old, text, apart)
	}
	if err != nil {
		return err
	}
	if !apart {
		item.AfterSHA256 = mixed
	}
	places, items := []*BackedUpItem{place}, []BackedUpItem{item}
	for i := range c.Items { // of a folder that comes, or that goes
		inside := c.Items[i]
		if !within([]string{path}, inside.OriginalPath) || inside.place() != inside.OriginalPath {
			continue
		}
		if inside.untouch(); after.EntryType != "dir" {
			if err := c.became(&inside, inside.OriginalPath, &BackedUpItem{EntryType: "absent"}, nil, nil, true); err != nil {
				return err
			}
		}
		places, items = append(places, &c.Items[i]), append(items, inside)
	}
	end, err := c.note(written{path, now.sum(), items})
	if err != nil && !c.failed { // a change that goes back does that also when the disk is full
		return err
	}
	err = do()
	if end(err == nil); err != nil {
		return err
	}
	for i := range places {
		*places[i] = items[i]
	}
	for file := range c.wrote {
		if within([]string{path}, file) {
			delete(c.wrote, file)
		}
	}
	c.wrote[path], c.wrote[item.place()] = after.sum(), item.AfterSHA256
	return nil
}

// note writes a line of the notes, and the disk has it before everything that comes later. end says whether the write is
// made. If not, the line goes away again.
func (c *change) note(w written) (end func(made bool), err error) {
	end = func(bool) {}
	line, err := json.Marshal(w)
	if err != nil {
		return end, err
	}
	line = append([]byte("\n"), line...) // when the disk was full, the end of the last one can be missing
	notes, err := os.OpenFile(filepath.Join(c.bundle, notesFile), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		return end, err
	}
	size := int64(0)
	if info, e := notes.Stat(); e == nil {
		size = info.Size()
	}
	finish := func(made bool) {
		if made {
			_, _ = notes.WriteString("\n")
		} else {
			_ = notes.Truncate(size)
		}
		_ = notes.Close()
	}
	if _, err = notes.Write(line); err == nil {
		err = renderer.WriteOut(notes)
	}
	if err != nil {
		finish(false)
		return end, err
	}
	return finish, nil
}

func init() { renderer.StoppedIn = stoppedIn }

// stoppedIn returns the folders of the writes that began and of which nobody noted the end. An unfinished file or folder can
// be there, with the access token in it.
func stoppedIn(stateDir string) (folders []string) {
	bundles, _ := os.ReadDir(backupsRoot(stateDir))
	for _, b := range bundles {
		var w written
		if json.Unmarshal(openNote(filepath.Join(backupsRoot(stateDir), b.Name(), notesFile)), &w) == nil {
			folders = append(folders, filepath.Dir(w.Path))
		}
	}
	return folders
}

// openNote returns the last line of some notes when it has no end. Most have one, and then a look at one byte is enough.
func openNote(path string) (line []byte) {
	notes, err := os.Open(path)
	if err != nil {
		return nil
	}
	defer notes.Close()
	info, err := notes.Stat()
	last := make([]byte, 1)
	if err != nil || info.Size() == 0 {
		return nil
	}
	if _, err := notes.ReadAt(last, info.Size()-1); err != nil || last[0] == '\n' {
		return nil
	}
	text, _ := readFile(path)
	return text[bytes.LastIndexByte(text, '\n')+1:]
}

// catchUp brings the items of a change that did not finish up to date with its notes.
func (rec *BackupRecord) catchUp(bundle string) error {
	notes, err := readFile(filepath.Join(bundle, notesFile))
	for _, line := range bytes.SplitAfter(notes, []byte("\n")) {
		var w written
		if json.Unmarshal(line, &w) != nil || !bytes.HasSuffix(line, []byte("\n")) && !rec.made(w, bundle) {
			continue // when the disk did not get all of the line, the write never came
		}
		for _, item := range w.Items {
			if place := rec.at(item.OriginalPath); place != nil {
				*place = item
			} else {
				rec.Items = append(rec.Items, item)
			}
		}
	}
	return err
}

// settle takes the notes of the changes that stopped into their backups, and then this change begins. After it nobody could
// tell any more whether the last write of one of them was made. None of them is still at work, because this change has the
// lock of the settings. When the disk is full, a restore has to ask later. The notes also tell where an unfinished file
// can be, so that one goes away at first.
func (c *change) settle() {
	renderer.RemoveTemps(renderer.Options{StateDir: c.state})
	all, _ := ListBackups(c.state)
	for _, rec := range all {
		bundle := filepath.Join(backupsRoot(c.state), rec.ID)
		notes := filepath.Join(bundle, notesFile)
		if _, err := os.Stat(notes); err != nil || rec.CompletedAt != "" || realPath(rec.ManifestPath) != realPath(c.ManifestPath) {
			continue
		}
		if rec.catchUp(bundle) == nil && saveReceipt(bundle, &rec) == nil {
			_ = os.Remove(notes)
		}
	}
}

// made reports whether a write took place although nobody noted its end. It did when the path is as the write leaves it, and
// not when it is as before. When somebody works in the file after the stop, it is neither. Then its entries tell: one that
// the write brings is there, or it only takes some away, and they are gone.
func (rec *BackupRecord) made(w written, bundle string) bool {
	now, text, err := describe(w.Path)
	after, before := w.Items[0], BackedUpItem{}
	switch is := now.sum(); {
	case err != nil:
	case is == after.AfterSHA256 && (after.AfterMode == 0 || after.AfterMode == now.Mode): // a write can change only the mode
		return true
	case is == w.Was:
		return false
	}
	if place := rec.at(after.OriginalPath); place != nil {
		before = *place
	}
	f, _, err := after.servers(bundle)
	g, bad := f.parse(text)
	if err != nil || bad != nil || f.path == "" { // it has no entries
		return true
	}
	is := g.byKey()
	there := func(e EntryRef) bool { return is[e.key()].is(e) }
	brings := append(onlyIn(after.Added, before.Added), onlyIn(before.Removed, after.Removed)...)
	takes := append(onlyIn(after.Removed, before.Removed), onlyIn(before.Added, after.Added)...)
	return slices.ContainsFunc(brings, there) || len(brings) == 0 && !slices.ContainsFunc(takes, there)
}

// onlyIn returns the entries of a list that another one does not have.
func onlyIn(list, other []EntryRef) []EntryRef {
	return slices.DeleteFunc(slices.Clone(list), func(e EntryRef) bool { return slices.ContainsFunc(other, e.is) })
}

// placeOf returns the item that a path belongs to: its own one, or a link that made room for the folder with this path.
// It is nil when the backup has none.
func (rec *BackupRecord) placeOf(path string) *BackedUpItem {
	for _, fits := range []func(item *BackedUpItem) bool{
		func(item *BackedUpItem) bool { return item.OriginalPath == path && item.place() == path },
		func(item *BackedUpItem) bool { return item.place() == path },
		func(item *BackedUpItem) bool {
			return item.EntryType == "symlink" && item.target() == item && within([]string{item.OriginalPath}, path)
		},
	} {
		for i := range rec.Items {
			if fits(&rec.Items[i]) {
				return &rec.Items[i]
			}
		}
	}
	return nil
}

// target returns what a change writes for an item. In a repository it replaces a link of the owner, and everywhere else it
// writes into the file that the link leads to.
func (item *BackedUpItem) target() *BackedUpItem {
	if item.Referent == nil || slices.Contains([]string{"repo_stub", "foreign_plugin", "legacy"}, item.Kind) {
		return item
	}
	return item.Referent
}

// place returns the path of the target without links above it.
func (item *BackedUpItem) place() string {
	t := item.target()
	if t.RealDir == "" { // version 0.3 did not note it
		return t.OriginalPath
	}
	return filepath.Join(t.RealDir, filepath.Base(t.OriginalPath))
}

// untouch notes that nothing of the change is at a place.
func (item *BackedUpItem) untouch() {
	t := item.target()
	item.AfterSHA256, item.AfterMode, item.Removed, item.Added, item.ByEntry = t.sum(), t.Mode, nil, nil, true
}

// touched reports whether something of the change is at a place, as far as the backup knows it.
func (item *BackedUpItem) touched() bool {
	t := item.target()
	return item.AfterSHA256 != t.sum() || item.AfterMode != 0 && item.AfterMode != t.Mode
}

// meet takes the work of somebody else into the backup, who wrote at a path since the change saved it or wrote there
// itself. So at every moment the backup has what would be there without the change. It is not apart when nobody can
// tell the two from each other.
func (c *change) meet(item *BackedUpItem, path string, now BackedUpItem, old []byte) (apart bool, err error) {
	apart = item.AfterSHA256 != mixed
	switch sum, wrote := c.wrote[path]; {
	case wrote && isLeft(sum, now), !wrote && path == item.place() && item.target().sameAs(now):
		return apart, nil
	case !wrote && path != item.place() && now.EntryType == "absent": // the folder is new
		return apart, nil
	case item.EntryType == "dir" && now.EntryType == "dir" && c.onlyOneIn(item):
		return apart, nil
	}
	if c.met != nil && !c.failed {
		if err := c.met(); err != nil {
			return false, err
		}
	}
	if _, met := c.first[item.OriginalPath]; !met {
		c.first[item.OriginalPath] = *item
	}
	if !item.touched() {
		fresh, err := snapshotPath(c.bundle, item.Kind, item.Vendor, item.OriginalPath)
		fresh.Moved, fresh.TrustFolder, fresh.TrustLevel = item.Moved, item.TrustFolder, item.TrustLevel
		fresh.untouch()
		*item = fresh
		return apart, err
	}
	text, notes, err := item.without(c.bundle, old)
	if err != nil || len(notes) > 0 || path != item.place() || item.target().EntryType == "symlink" {
		return false, nil
	}
	return apart, item.saveText(c.bundle, text)
}

// onlyOneIn reports whether nobody but this change worked in a folder since the backup.
func (c *change) onlyOneIn(item *BackedUpItem) bool {
	var ours []string
	for path, sum := range c.wrote {
		if within([]string{item.OriginalPath}, path) {
			if now, _, err := describe(path); err != nil || !isLeft(sum, now) {
				return false
			}
			ours = append(ours, path[len(item.OriginalPath)+1:])
		}
	}
	was, errWas := renderer.TreeDigest(filepath.Join(c.bundle, item.SnapshotRel), ours...)
	is, errIs := renderer.TreeDigest(item.OriginalPath, ours...)
	return errWas == nil && errIs == nil && was == is
}

// saveText puts another text into the backup of a file.
func (item *BackedUpItem) saveText(bundle string, text []byte) error {
	t := *item.target()
	if t.EntryType, t.SHA256, t.SnapshotRel = "absent", "", ""; text != nil {
		t.EntryType, t.SHA256 = "file", digest(text)
		t.SnapshotRel = filepath.Join("objects", t.SHA256)
	}
	if item.target() != item {
		item.Referent = &t
	} else {
		*item = t
	}
	if text == nil {
		return nil
	}
	return writePrivateFile(filepath.Join(bundle, t.SnapshotRel), text, 0o600)
}

// became notes in an item what a write at a path makes of its place. When the backup is not apart from the work of somebody
// else, only the difference between the old text and the new one is of the change.
func (c *change) became(item *BackedUpItem, path string, after *BackedUpItem, old, text []byte, apart bool) error {
	if item.AfterSHA256, item.AfterMode = after.sum(), after.Mode; path != item.place() {
		item.AfterSHA256, item.AfterMode = c.folderAfter(item.OriginalPath, path, after), 0
	}
	if !item.touched() {
		item.untouch()
		return nil
	}
	f, saved, err := item.servers(c.bundle)
	switch {
	case err != nil:
	case item.Kind == "exclude":
		item.Removed, item.Added = linesOnlyIn(saved, text), linesOnlyIn(text, saved)
	case f.path != "" && path == f.path && !apart:
		item.noteMore(f, old, text)
	case f.path != "" && (path == item.place() || path == f.path):
		item.ByEntry = item.note(f, saved, text)
	}
	return err
}

// noteMore adds to the notes about the entries of a config file what one more write does.
func (item *BackedUpItem) noteMore(f configFile, before, after []byte) {
	removed, added, ok := f.compare(before, after)
	item.ByEntry = item.ByEntry && ok
	others := func(refs []EntryRef, e EntryRef) []EntryRef {
		return slices.DeleteFunc(slices.Clone(refs), func(ref EntryRef) bool { return ref.key() == e.key() })
	}
	for _, e := range refsOf(removed) {
		if rest := others(item.Added, e); len(rest) < len(item.Added) {
			item.Added = rest // the change had put it there
		} else {
			item.Removed = append(others(item.Removed, e), e)
		}
	}
	for _, e := range refsOf(added) {
		if slices.ContainsFunc(item.Removed, e.is) {
			item.Removed = others(item.Removed, e) // it comes back
		} else {
			item.Added = append(others(item.Added, e), e)
		}
	}
}

// folderAfter returns the sum of the folder that took the place of a link, after one more write in it. The change made
// this folder, so only its own files are there.
func (c *change) folderAfter(folder, path string, after *BackedUpItem) string {
	files := map[string]string{}
	for file, sum := range c.wrote {
		if within([]string{folder}, file) && sum != "absent" {
			files[file[len(folder)+1:]] = sum
		}
	}
	if files[path[len(folder)+1:]] = after.sum(); after.EntryType == "absent" {
		delete(files, path[len(folder)+1:])
	}
	if len(files) == 0 {
		return "absent"
	}
	return folderSum(files)
}

// folderSum is the renderer.TreeDigest of a folder that has only some files. They have their digests.
func folderSum(files map[string]string) string {
	h := sha256.New()
	fmt.Fprintf(h, "%q %d %x\n", ".", os.ModeDir, sha256.Sum256(nil))
	for _, name := range sortedKeys(files) {
		fmt.Fprintf(h, "%q %d %s\n", name, 0, files[name])
	}
	return hex.EncodeToString(h.Sum(nil))
}

// isLeft reports whether a place still has the sum that MCPScope left there. Where it took something away, there can be the
// empty folder for a file that then did not come.
func isLeft(sum string, now BackedUpItem) bool {
	is := now.sum()
	return is != "" && (is == sum || sum == "absent" && is == folderSum(nil))
}

// without returns the text of a file without the work of the change: the saved one, or when somebody else wrote there too,
// the one of now with the entries of the change taken back. notes names those that somebody else made his own.
func (item *BackedUpItem) without(bundle string, now []byte) (text []byte, notes []string, err error) {
	if sumOf(now) == item.AfterSHA256 {
		text, err = item.content(bundle)
		return text, nil, err
	}
	f, saved, err := item.servers(bundle)
	switch {
	case err != nil:
		return nil, nil, err
	case now == nil:
		return nil, nil, errOthers
	case item.Kind == "exclude":
		added := namesIn(item.Added)
		rest := renderer.WithoutLines(string(now), func(line string) bool { return slices.Contains(added, line) })
		if rest = renderer.WithLines(rest, namesIn(item.Removed)...); rest == "" && saved == nil {
			return nil, nil, nil
		}
		return []byte(rest), nil, nil
	case item.Kind == "codex_trust":
		back, err := item.trustBack(bundle, string(now))
		return []byte(back), nil, err
	case f.path == "":
		return nil, nil, errOthers
	}
	taken := takenEntries{item.Removed, slices.Clone(item.Added)}
	if g, err := f.parse(now); err == nil {
		is := g.byKey()
		for i, e := range taken.added { // what somebody added to an entry that leads to MCPScope goes with it, as in every cleaning
			if there := is[e.key()]; there.server().AlreadyBrokered {
				taken.added[i] = there.EntryRef
			}
		}
	}
	return f.takeBack(saved, now, taken)
}

// sumOf is the sum of a file with this text. nil is no file.
func sumOf(text []byte) string {
	if text == nil {
		return "absent"
	}
	return digest(text)
}

// linesOnlyIn returns the lines of a text that another one does not have, in their order, as entries without a group.
func linesOnlyIn(text, other []byte) (refs []EntryRef) {
	seen := lineSet(other)
	for _, line := range strings.Split(string(text), "\n") {
		if line = strings.TrimSpace(line); line != "" && !slices.Contains(seen, line) {
			seen, refs = append(seen, line), append(refs, EntryRef{Object: []string{}, Name: line})
		}
	}
	return refs
}

func namesIn(refs []EntryRef) (names []string) {
	for _, e := range refs {
		names = append(names, e.Name)
	}
	return names
}
