package migrate

import (
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/brandonwie/mcpscope/internal/gitrepo"
	"github.com/brandonwie/mcpscope/internal/manifest"
	"github.com/brandonwie/mcpscope/internal/renderer"
)

// replaced is a server that the owner had in a config file. A change of MCPScope took it out, because MCPScope answers
// for it, and nobody brought it back. So only the backup of that change has it.
type replaced struct {
	*restoration
	item *BackedUpItem
	globalEntry
}

// whichServers says which of them a caller asks for.
type whichServers func(rec *BackupRecord, item *BackedUpItem, e globalEntry) bool

// replacedServers finds them, the last change first.
func replacedServers(stateDir string, which whichServers) (list []replaced) {
	all, _ := ListBackups(stateDir) // `mcpscope backups` says when nobody can read them
	since, done := map[string][]BackedUpItem{}, map[string]bool{}
	for _, rec := range all {
		if !rec.Finished() || rec.RestoredAt != "" { // it took nothing, or that is back
			continue
		}
		r, err := newRestoration(stateDir, rec.ID)
		if err != nil {
			continue // it is about the folders of version 0.2
		}
		for i := range r.rec.Items {
			item := &r.rec.Items[i]
			if item.Kind != "repo_stub" && item.Kind != "global_config" {
				continue
			}
			var took []globalEntry
			if item.lostSome() {
				took, _, _ = r.goneServers(item)
			}
			for _, e := range took {
				id := item.OriginalPath + "\x00" + e.key()
				back := slices.ContainsFunc(since[item.OriginalPath], func(later BackedUpItem) bool { return later.settles(e.EntryRef) })
				if !done[id] && !back && which(r.rec, item, e) {
					list = append(list, replaced{r, item, e})
				}
				done[id] = true // an earlier change can only have an older one
			}
			since[item.OriginalPath] = append(since[item.OriginalPath], *item)
		}
	}
	return list
}

// lostSome reports whether a change took something out of a config file, or nobody noted what it did. Without that nobody
// has to read the file, which can be a big one.
func (item *BackedUpItem) lostSome() bool {
	return len(item.Removed) > 0 || !item.ByEntry || item.AfterSHA256 == "" || item.target().EntryType != "file"
}

// settles reports whether a later change of the same file brought a server back that an earlier one took, or did not
// find any with its name. If the file does not have it now, its owner took it out.
func (item *BackedUpItem) settles(e EntryRef) bool {
	named := func(list []EntryRef) bool {
		return slices.ContainsFunc(list, func(o EntryRef) bool { return o.key() == e.key() })
	}
	return slices.ContainsFunc(item.Added, e.is) || named(item.Added) && !named(item.Removed)
}

// inFolders asks for the servers of some agents in the config files of some folders, and for those that Claude Code has
// for these folders in its own settings.
func inFolders(folders, agents []string) whichServers {
	return func(_ *BackupRecord, item *BackedUpItem, e globalEntry) bool {
		dir := item.folder()
		if item.Kind == "global_config" {
			dir = e.folder()
		}
		return slices.Contains(agents, item.Vendor) && slices.Contains(folders, dir)
	}
}

// giveBack puts such servers back into their files, as a part of a change after which MCPScope does not answer for them
// there any more. A file that is gone, that Git shares by now, whose Git state cannot be read, or that nobody can edit
// stays as it is.
func (c *change) giveBack(which whichServers) (back []replaced, err error) {
	for _, s := range replacedServers(c.state, which) {
		path := s.item.OriginalPath
		if s.item.Kind == "repo_stub" && s.inTheWay(s.item) != "" {
			continue
		}
		saved, err := s.item.content(s.bundle)
		if err != nil {
			return back, err
		}
		if c.placeOf(path) == nil {
			if err := c.save(s.item.Kind, s.item.Vendor, path); err != nil {
				return back, err
			}
		}
		skipped := false
		retry := false
		err = renderer.Again(func() error {
			ready, blocked := c.giveBackGuard(s.item, retry)
			retry = true
			if blocked {
				skipped = true
				return nil
			}
			return c.editFileOnce(path, 0, ready, func(now []byte) ([]byte, error) {
				if now == nil {
					return nil, fmt.Errorf("%w: it is gone", errNoGlobal)
				}
				text, _, err := configFile{path: path}.takeBack(saved, now, takenEntries{removed: []EntryRef{s.EntryRef}})
				return text, err
			})
		})
		if skipped || errors.Is(err, errNoGlobal) {
			continue
		}
		if err != nil {
			return back, err
		}
		back = append(back, s)
	}
	return back, nil
}

// giveBackGuard checks Git tracking, lock state, and index watch before giveBack writes a file.
// Any tracked file, active owning index.lock, Borrowed .git, or Git error refuses the write.
func (c *change) giveBackGuard(item *BackedUpItem, retry bool) (ready func() error, blocked bool) {
	if item.Kind == "repo_stub" {
		dir, path := item.folder(), item.OriginalPath
		if dir == "" {
			return nil, false
		}
		if _, locErr := gitrepo.Locate(dir); gitrepo.IsOutside(locErr) {
			return nil, false
		} else if locErr != nil {
			return nil, true
		}
		var lock string
		if retry {
			lock = gitrepo.WaitLock(dir, time.Second)
		} else {
			lock = gitrepo.Settled(dir, time.Second)
		}
		if lock != "" {
			return nil, true
		}
		w := gitrepo.WatchIndex(dir)
		rel, err := filepath.Rel(dir, path)
		if err != nil {
			return nil, true
		}
		if tracked, err := renderer.GitTracked(dir, rel); err != nil || tracked {
			return nil, true
		}
		return func() error {
			if w.Changed() {
				return renderer.ErrFileChanged
			}
			return nil
		}, false
	}
	target, err := renderer.ResolveTarget(item.OriginalPath)
	if err != nil {
		return nil, true
	}
	base, _, err := renderer.ExistingBase(target)
	if err != nil {
		return nil, true
	}
	if _, locErr := gitrepo.Locate(base); gitrepo.IsOutside(locErr) {
		return nil, false
	} else if locErr != nil {
		return nil, true
	}
	var lock string
	if retry {
		lock = gitrepo.WaitLock(base, time.Second)
	} else {
		lock = gitrepo.Settled(base, time.Second)
	}
	if lock != "" {
		return nil, true
	}
	w := gitrepo.WatchIndex(base)
	if why := renderer.WhyShared(target); why != "" && why != renderer.OpenReason {
		return nil, true
	}
	return func() error {
		if w.Changed() {
			return renderer.ErrFileChanged
		}
		return nil
	}, false
}

// whereabouts says where the servers of the owner are that repositories which leave MCPScope do not have in their files,
// or that Git can still take away there. m has the settings from before that, and after those from then on.
func whereabouts(m, after *manifest.Manifest, stateDir string, slugs ...string) (notes []string) {
	var folders []string
	for _, slug := range slugs {
		repo := repoFolder(m.Repos[slug])
		if connectedAt(after, repo) != "" || renderer.KeptBy(after, repo) != "" { // MCPScope goes on there
			continue
		}
		folders = append(folders, repo)
		folders = append(folders, renderer.Folders(m, slug)...)
		hidden, err := keepHidden(m, stateDir, slug)
		if err != nil {
			hidden = append(hidden, fmt.Sprintf("There is no copy of your own servers in %s: %v.", renderer.Tilde(repo), err))
		}
		notes = append(notes, hidden...)
	}
	theirs := inFolders(folders, renderer.Agents)
	return append(awayNotes(after, replacedServers(stateDir, func(rec *BackupRecord, item *BackedUpItem, e globalEntry) bool {
		// A connect can also take servers out of the settings for all repositories, and so can an import.
		forAll := item.Kind == "global_config" && len(e.Object) == 1
		return theirs(rec, item, e) || forAll && (len(after.Repos) == 0 || slices.Contains(folders, rec.RepoPath))
	})), notes...)
}

// backNotes names the servers that are in their files again.
func backNotes(back []replaced) []string {
	if len(back) == 0 {
		return nil
	}
	servers, places := placesOf(back)
	return []string{fmt.Sprintf("Your own %s back: %s.", oneOrMore(servers, "server is", "servers are"), places)}
}

// awayNotes has a sentence for each backup with servers that did not come back. m has the settings of now: a restore
// takes a whole connect back, so it is no way to get a single server while the repository is connected.
func awayNotes(m *manifest.Manifest, away []replaced) (notes []string) {
	for len(away) > 0 {
		first := away[0]
		other := func(s replaced) bool { return s.rec.ID != first.rec.ID }
		these := slices.DeleteFunc(slices.Clone(away), other)
		away = slices.DeleteFunc(slices.Clone(away), func(s replaced) bool { return !other(s) })
		servers, places := placesOf(these)
		way := fmt.Sprintf("Bring %s back with: mcpscope restore %s", oneOrMore(servers, "it", "them"), first.rec.ID)
		if first.rec.RepoPath != "" && connectedAt(m, first.rec.RepoPath) != "" {
			var copies []string
			for _, s := range these {
				copies = append(copies, renderer.Tilde(filepath.Join(s.bundle, s.item.file().SnapshotRel)))
			}
			way = "A copy is in " + inWords(slices.Compact(slices.Sorted(slices.Values(copies)))) + "."
		}
		notes = append(notes, fmt.Sprintf("MCPScope took your own %s not back: %s. %s", oneOrMore(servers, "server out, and it is", "servers out, and they are"), places, way))
	}
	return notes
}

func oneOrMore(count int, one, more string) string {
	if count == 1 {
		return one
	}
	return more
}

// placesOf names servers with their files, and counts the servers.
func placesOf(list []replaced) (servers int, places string) {
	files, names := map[string][]string{}, []string{}
	for _, s := range list {
		if files[s.Name] == nil {
			names = append(names, s.Name)
		}
		files[s.Name] = append(files[s.Name], renderer.Tilde(s.item.OriginalPath))
	}
	for i, name := range names {
		names[i] = name + " in " + inWords(files[name])
	}
	return len(names), strings.Join(names, "; ")
}
