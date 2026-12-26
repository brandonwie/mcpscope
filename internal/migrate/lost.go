package migrate

import (
	"cmp"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/brandonwie/mcpscope/internal/audit"
	"github.com/brandonwie/mcpscope/internal/gitrepo"
	"github.com/brandonwie/mcpscope/internal/manifest"
	"github.com/brandonwie/mcpscope/internal/renderer"
)

// MCPScope hides its config files from Git, so Git replaces and deletes them without a question, together with
// the servers of the owner in them. The renderer finds that out, and the backup for these servers is here. No
// change of MCPScope is behind it. A restore puts the servers into the files as they are by then.

const lostServers = "lost_servers" // the kind of the items in such a backup, and in the one of its restore

func init() {
	renderer.KeepLost = keepLost
	renderer.KeepAhead = func(stateDir, slug, folder string, files []renderer.LostFile) (string, error) {
		return keepServers(stateDir, slug, folder, files, true)
	}
}

// keepLost makes a backup of lost servers. When a command that was stopped made it already, that one is enough.
func keepLost(stateDir, slug, folder string, files []renderer.LostFile) (id string, err error) {
	return keepServers(stateDir, slug, folder, files, false)
}

// keepHidden does that when a repository leaves MCPScope and its files stay as they are: for what is gone already, and
// ahead for what Git ignores and can still take away. No render looks at these files any more.
func keepHidden(m *manifest.Manifest, stateDir, slug string) (notes []string, err error) {
	folder, opts := repoFolder(m.Repos[slug]), renderer.Options{StateDir: stateDir}
	if lost := renderer.LostServers(m, slug, opts); len(lost) > 0 {
		id, err := keepLost(stateDir, slug, folder, lost)
		if err != nil {
			return nil, err
		}
		notes = append(notes, fmt.Sprintf("%s: %s. A backup has a copy: `mcpscope restore %s` puts it back, or says where it is.", renderer.Tilde(folder), renderer.LostNote(lost), id))
	}
	files, err := renderer.HiddenServers(m, slug, opts)
	if err != nil || len(files) == 0 {
		return notes, err
	}
	id, err := keepServers(stateDir, slug, folder, files, true)
	if err != nil {
		return notes, err
	}
	return append(notes, fmt.Sprintf("Git ignores %s, so a pull or a clean can still take your own servers away with %s: %s. A backup has a copy. When they are gone, bring them back with: mcpscope restore %s",
		oneOrMore(len(files), "this file", "these files"), oneOrMore(len(files), "it", "them"), renderer.InFiles(files), id)), nil
}

func keepServers(stateDir, slug, folder string, files []renderer.LostFile, ahead bool) (id string, err error) {
	place, _ := gitrepo.Locate(folder)
	rec := BackupRecord{SchemaVersion: 1, Kind: "lost", Ahead: ahead, ID: newBackupID(slug), RepoSlug: slug, RepoPath: folder, GitFolder: place.Common}
	for i, f := range files {
		g, err := parseGlobal(f.Path, f.Text)
		if err != nil {
			return "", err
		}
		name := fmt.Sprintf("%d-%s", i+1, strings.TrimPrefix(filepath.Base(f.Path), ".")) // for a person who looks there
		item := BackedUpItem{Kind: lostServers, Vendor: f.Agent, OriginalPath: f.Path, EntryType: "file", SHA256: digest(f.Text), SnapshotRel: filepath.Join("servers", name)}
		for _, e := range g.entries() {
			item.Removed = append(item.Removed, e.EntryRef)
		}
		rec.Items = append(rec.Items, item)
	}
	list, err := ListBackups(stateDir)
	if err != nil {
		return "", err
	}
	same := func(a, b BackedUpItem) bool { return a.OriginalPath == b.OriginalPath && a.SHA256 == b.SHA256 }
	for _, b := range list {
		if b.Kind == "lost" && b.RestoredAt == "" && (ahead || !b.Ahead) && slices.EqualFunc(b.Items, rec.Items, same) {
			return b.ID, nil
		}
	}
	bundle := filepath.Join(backupsRoot(stateDir), rec.ID)
	if err := manifest.PrivateDir(backupsRoot(stateDir)); err != nil {
		return "", err
	}
	if err := os.MkdirAll(bundle, 0o700); err != nil {
		return "", err
	}
	defer holdBundle(bundle)()
	for i, f := range files {
		err = errors.Join(err, writePrivateFile(filepath.Join(bundle, rec.Items[i].SnapshotRel), f.Text, 0o600))
	}
	rec.CreatedAt = nextBackupTime(stateDir)
	rec.CompletedAt = rec.CreatedAt
	if err = errors.Join(err, saveReceipt(bundle, &rec)); err != nil {
		return "", errors.Join(err, os.RemoveAll(bundle))
	}
	return rec.ID, nil
}

// restoreServers puts the servers of such a backup into their files, or takes back that a restore did it.
func (r *restoration) restoreServers(look ...func(all []BackupRecord) error) error {
	settings := r.rec.lock()
	return r.locked(func() error {
		if err := verifySnapshots(r.bundle, r.rec.Items); err != nil {
			return err
		}
		if r.rec.Ahead && len(r.rec.stillLost()) == 0 { // then the backup has to stay good for the day when they are gone
			return errors.New("nothing was restored, because your servers are all in their files")
		}
		var err error
		if r.now, err = manifest.Load(settings); err != nil { // the servers of the owner do not need them
			r.now = emptyManifest(manifest.DefaultBroker())
		}
		r.planServers()
		if len(r.files) == 0 {
			return errors.New("nothing was restored. " + strings.Join(r.rep.Skipped, " "))
		}
		undo := BackupRecord{Kind: "restore", RestoreOf: r.rec.ID, RepoSlug: r.rec.RepoSlug, RepoPath: r.rec.RepoPath, GitFolder: r.rec.GitFolder, ManifestPath: settings}
		id, err := withBackup(r.state, undo, r.captureServers, r.changeServers)
		if err != nil {
			return fmt.Errorf("the restore failed: %w", err)
		}
		r.finish(id, len(r.files) == len(r.rec.Items) && !r.leftOut) // else the rest is still lost
		if slug := connectedAt(r.now, r.rec.RepoPath); slug != "" {
			// The receipts have to know these servers too, because Git can take them away again.
			opts := renderer.Options{RepoFilter: slug, EnsureExclude: true, StateDir: r.state}
			if rep, err := renderer.Render(r.now, opts); err == nil {
				r.rep.Skipped = append(r.rep.Skipped, rep.News()...)
			}
		}
		return nil
	}, look...)
}

// planServers finds the files that MCPScope may change. For all others, the report says where the text is.
func (r *restoration) planServers() {
	for i := range r.rec.Items {
		item := &r.rec.Items[i]
		path := renderer.Tilde(item.OriginalPath)
		switch why := r.inTheWay(item); {
		case why == "":
			r.files = append(r.files, item)
		case len(item.Removed) > 0:
			r.skip("%s did not come back into %s, because %s. The copy is in %s.", namesOf(item.Removed), path, why, renderer.Tilde(filepath.Join(r.bundle, item.SnapshotRel)))
		default:
			r.skip("%s did not go out of %s, because %s.", namesOf(item.Added), path, why)
		}
	}
}

func namesOf(refs []EntryRef) string {
	var names []string
	for _, e := range refs {
		names = append(names, e.Name)
	}
	return inWords(names)
}

// inTheWay says why MCPScope may not change a config file any more, or "".
func (r *restoration) inTheWay(item *BackedUpItem) string {
	path, dir := item.OriginalPath, item.folder()
	if _, err := os.Stat(dir); err != nil {
		return "its folder is gone"
	}
	if why := r.moved(dir); why != "" {
		return why
	}
	for at := path; at != dir; at = filepath.Dir(at) {
		if at == filepath.Dir(at) {
			return "the saved path is outside its folder"
		}
		if fi, err := os.Lstat(at); err == nil && (at == path && !fi.Mode().IsRegular() || at != path && !fi.IsDir()) {
			return "there is something else in its place"
		}
	}
	if _, err := gitrepo.Locate(dir); !gitrepo.IsOutside(err) {
		if err != nil {
			return fmt.Sprintf("Git gave no answer (%v)", err)
		}
		if lock := gitrepo.Settled(dir, time.Second); lock != "" {
			return fmt.Sprintf("Git is changing this folder at the moment (%s)", lock)
		}
		r.watchPath(path, dir)
		if tracked, gerr := renderer.GitTracked(dir, strings.TrimPrefix(path, dir+"/")); gerr != nil {
			return fmt.Sprintf("Git gave no answer (%v)", gerr)
		} else if tracked {
			return "Git shares that file"
		}
	}
	return ""
}

// captureServers saves the files, and looks whether all of them can change.
func (r *restoration) captureServers(c *change) error {
	for _, item := range r.files {
		if err := c.save(lostServers, item.Vendor, item.OriginalPath); err != nil {
			return err
		}
		now, err := c.at(item.OriginalPath).content(c.bundle)
		if err == nil {
			_, _, err = r.withServers(item, now)
		}
		if err != nil {
			return fmt.Errorf("%s: %w", renderer.Tilde(item.OriginalPath), err)
		}
	}
	return nil
}

// withServers returns the text of a file after the restore.
func (r *restoration) withServers(item *BackedUpItem, now []byte) (next []byte, notes []string, err error) {
	saved, err := item.content(r.bundle)
	if err != nil {
		return nil, nil, err
	}
	return configFile{path: item.OriginalPath}.takeBack(saved, now, takenEntries{item.Removed, item.Added})
}

func (r *restoration) changeServers(c *change) error {
	for _, item := range r.files {
		var text []byte
		var notes []string
		changed := false
		skipped := false
		retry := false
		err := renderer.Again(func() error {
			ready, gitNote := r.gitGuard(item, nil, retry)
			retry = true
			if gitNote != "" {
				r.rep.Skipped = append(r.rep.Skipped, gitNote)
				r.leftOut = true
				skipped = true
				return nil
			}
			return c.editFileOnce(item.OriginalPath, 0, ready, func(now []byte) (_ []byte, err error) {
				text, notes, err = r.withServers(item, now)
				changed = !sameText(text, now)
				return text, err
			})
		})
		if skipped {
			continue
		}
		if err != nil {
			return err
		}
		item.removeFolders()
		if changed {
			r.report(item.OriginalPath, text == nil)
		}
		r.rep.Skipped = append(r.rep.Skipped, notes...)
	}
	return nil
}

// LostServers are servers of the owner that went away with a config file, and that nobody brought back.
type LostServers struct {
	RepoPath     string
	Note, Repair string // which ones they are, and what a person can do
}

// Lost finds them: those in a backup, those that are gone since somebody stopped a command, and those of connected
// repositories that no render found yet.
func Lost(m *manifest.Manifest, stateDir string) []LostServers {
	list := append(lostBefore(m, stateDir), LostSinceStop(stateDir)...)
	for _, slug := range sortedKeys(m.Repos) {
		if files := renderer.LostServers(m, slug, renderer.Options{StateDir: stateDir}); len(files) > 0 {
			list = append(list, lostIn(repoFolder(m.Repos[slug]), files, "Put a copy into a backup with: mcpscope render --repo "+slug))
		}
	}
	return list
}

func lostIn(folder string, files []renderer.LostFile, repair string) LostServers {
	return LostServers{folder, renderer.Tilde(folder) + ": " + renderer.LostNote(files) + ".", repair}
}

// lostBefore finds those in a backup.
func lostBefore(m *manifest.Manifest, stateDir string) (list []LostServers) {
	backups, _ := ListBackups(stateDir) // `mcpscope backups` says when nobody can read them
	seen := map[string]bool{}           // for each config file, the newest copy made ahead knows best what was there
	for _, rec := range backups {
		if rec.Kind != "lost" || !rec.Ahead && rec.RestoredAt != "" {
			continue
		}
		files := rec.stillLost()
		if rec.Ahead && len(files) > 0 { // also after a restore, because Git still ignores the file
			files = rec.goneSince(m, seen)
		}
		if len(files) > 0 {
			repair := fmt.Sprintf("A backup has a copy: `mcpscope restore %s` puts it back, or says where it is. To go on without it: `mcpscope backups delete %s --confirm lost`.", rec.ID, rec.ID)
			list = append(list, lostIn(rec.RepoPath, files, repair))
		}
	}
	return list
}

// goneSince returns the servers that went away with their file after a disconnect or after an agent left.
// When the owner took them out of it, or MCPScope watches that file again, a copy made ahead says nothing.
func (rec *BackupRecord) goneSince(m *manifest.Manifest, seen map[string]bool) (gone []renderer.LostFile) {
	if rec.GitFolder != "" {
		if _, err := os.Stat(rec.GitFolder); err != nil {
			return nil // with the whole repository, all its files are gone
		}
	}
	for _, f := range rec.stillLost() {
		if seen[f.Path] {
			continue
		}
		seen[f.Path] = true
		item := rec.at(f.Path)
		if item == nil {
			continue
		}
		dir := item.folder()
		if keeper := cmp.Or(connectedAt(m, dir), renderer.KeptBy(m, dir)); keeper != "" && slices.Contains(m.Repos[keeper].Vendors, f.Agent) {
			continue // MCPScope watches this file again
		}
		if _, err := os.Lstat(f.Path); err == nil {
			if !renderer.IsGitTracked(dir, strings.TrimPrefix(f.Path, dir+"/")) {
				continue // the owner took the server out of the file himself
			}
		}
		gone = append(gone, f)
	}
	return gone
}

// nameLost says which servers are still only in a backup after a restore of the repository. Its clean can have
// found some, and a file that went back can have brought others back.
func (r *restoration) nameLost() {
	for _, lost := range lostBefore(cmp.Or(r.next, r.now), r.state) {
		if renderer.SameFolder(lost.RepoPath, r.rec.RepoPath) {
			r.skip("%s %s", lost.Note, lost.Repair)
		}
	}
}

// AheadRestoreProblem tells the list when Restore cannot put back any server from a precautionary copy.
// The files may still have all the entries, or a newer entry may occupy the same place.
func (rec *BackupRecord) AheadRestoreProblem() string {
	if !rec.Ahead {
		return ""
	}
	now, err := manifest.Load(rec.lock())
	if err != nil {
		now = emptyManifest(manifest.DefaultBroker())
	}
	r := restoration{rec: rec, now: now}
	why := "MCPScope made this copy in advance. Your servers are still in their files."
	for _, item := range rec.Items {
		text, err := readFile(item.OriginalPath)
		g, parseErr := parseGlobal(item.OriginalPath, text)
		if err != nil || parseErr != nil {
			why = "MCPScope cannot check " + renderer.Tilde(item.OriginalPath) + " now. Keep this copy and check the file."
			continue
		}
		now := g.byKey()
		for _, e := range item.Removed {
			if present, ok := now[e.key()]; ok {
				if !present.is(e) {
					why = "A server with the same name has changed. MCPScope leaves that entry alone."
				}
				continue
			}
			if reason := r.inTheWay(&item); reason != "" {
				why = "MCPScope cannot restore " + renderer.Tilde(item.OriginalPath) + " because " + reason + "."
				break
			}
			return ""
		}
	}
	return why
}

// stillLost returns the servers of the backup that their files do not have.
func (rec *BackupRecord) stillLost() (files []renderer.LostFile) {
	for _, item := range rec.Items {
		f, now := renderer.LostFile{Agent: item.Vendor, Path: item.OriginalPath}, map[string]globalEntry{}
		if text, err := readFile(item.OriginalPath); err == nil {
			if g, err := parseGlobal(item.OriginalPath, text); err == nil {
				now = g.byKey()
			}
		}
		for _, e := range item.Removed {
			if !now[e.key()].is(e) {
				f.Servers = append(f.Servers, e.Name)
			}
		}
		if len(f.Servers) > 0 {
			files = append(files, f)
		}
	}
	return files
}

// AddLost adds the lost servers to the review of their repository, and what MCPScope left in a folder that is not connected
// any more. all says that the review is about every repository. Then it returns those of a folder that the review leaves
// out, because it is gone or not connected.
func AddLost(rep *audit.Report, m *manifest.Manifest, all bool, unfinished ...Unfinished) (gone []audit.ShadowConflict) {
	var found []audit.ShadowConflict
	for _, u := range unfinished {
		found = append(found, audit.ShadowConflict{Severity: "warning", Code: "lost_servers", RepoPath: u.RepoPath, Message: u.Note, Remediation: u.Repair})
	}
	for _, lost := range Lost(m, "") {
		found = append(found, audit.ShadowConflict{Severity: "warning", Code: "lost_servers", RepoPath: lost.RepoPath, Message: lost.Note, Remediation: lost.Repair})
	}
	for _, left := range LeftFolders(m, "") {
		found = append(found, audit.ShadowConflict{Severity: "warning", Code: "left_behind", RepoPath: left.Path, Message: left.Note, Remediation: left.Repair})
	}
	for _, c := range found {
		switch i := slices.IndexFunc(rep.Repos, func(r audit.RepoAudit) bool { return renderer.SameFolder(c.RepoPath, r.RepoPath) }); {
		case i >= 0:
			c.RepoPath = rep.Repos[i].RepoPath
			rep.Repos[i].Conflicts = append(rep.Repos[i].Conflicts, c)
		case all:
			gone = append(gone, c)
		default:
			continue
		}
		rep.Conflicts = append(rep.Conflicts, c)
		rep.Summary.WarningCount++
	}
	return gone
}
