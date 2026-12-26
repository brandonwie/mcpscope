package renderer

import (
	"cmp"
	"errors"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/brandonwie/mcpscope/internal/manifest"
)

// followMoves finds what MCPScope wrote into the folders while they had another name, or before somebody moved them.
// Without that nothing tells whose a plain command is: one of MCPScope looks like one of the owner. It returns the
// receipts of the old names as they are after that.
func (r *reconciler) followMoves(folders []string) (names []*reconciler) {
	find := finder(folders)
	r.followLines()
	r.takeAll(find)
	names = r.oldNames(find)
	wrote := r.wroteInto()
	for _, old := range names {
		common, others := commonDir(r.root), false
		for key, rec := range old.files {
			switch {
			case rec.Vendor == "git" && SameFolder(rec.gitFolder(key), common):
				r.note(key, linesIn(key, rec.Lines)...)
			case find(rec.folder(key)) != "":
				// Once this name wrote into the folder too, the old one knows only how it was before. Then its entries
				// still have to be in the file.
				if !slices.Contains(wrote, find(rec.folder(key))) || len(rec.fit(key)) > 0 {
					r.take(key, rec, find)
				}
				delete(old.files, key)
			case rec.Vendor != "git":
				others = true
			}
		}
		if !others {
			clear(old.files) // the lines for Git alone hide nothing
		}
	}
	wrote = r.wroteInto()
	for _, dir := range folders {
		if slices.Contains(wrote, dir) {
			continue
		}
		from, was := r.movedFrom(dir)
		for key, rec := range was {
			path := dir + strings.TrimPrefix(key, from)
			if rec.Vendor == "git" {
				r.note(path, rec.Lines...)
				continue
			}
			rec.Path = path
			r.files[path] = rec
		}
		if from != "" && comesBack(awayWorktrees(commonDir(r.root)))(from) == "" { // else it can still come back
			maps.DeleteFunc(r.files, func(key string, _ receipt) bool { _, moved := was[key]; return moved })
		}
		for key, rec := range r.files { // its worktrees that are gone by now belong to it all the same
			if rec.Git != "" && rec.Git == filepath.Join(from, ".git") {
				rec.Git = commonDir(dir)
				r.files[key] = rec
			}
		}
	}
	return names
}

// takeAll keeps every receipt under the path that take gives it.
func (r *reconciler) takeAll(find func(path string) string) {
	for _, key := range sortedKeys(r.files) {
		rec := r.files[key]
		delete(r.files, key)
		r.take(key, rec, find)
	}
}

// take keeps a receipt under the path that its folder has for the repository now: see finder. Two about one file become
// one, and the one that has this path already is the newer one. The entries in Claude Code's own settings have the path
// of their folder in them.
func (r *reconciler) take(key string, rec receipt, find func(path string) string) {
	dir := rec.folder(key)
	if _, _, settings := rec.split(key); !settings && find(dir) != "" {
		key = find(dir) + strings.TrimPrefix(key, dir)
		rec.Path = key
	}
	if own, known := r.files[key]; known {
		rec = own.and(rec, key)
	}
	r.files[key] = rec
}

// wroteInto returns the folders that the receipts are about.
func (r *reconciler) wroteInto() (folders []string) {
	for key, rec := range r.files {
		folders = append(folders, rec.folder(key))
	}
	return folders
}

// forget saves the receipts of old names without what is in those of the repository now.
func (r *reconciler) forget(names []*reconciler) error {
	if len(names) == 0 || r.CheckOnly || r.DryRun {
		return nil
	}
	err := r.save()
	for _, old := range names {
		if err == nil {
			err = old.save()
		}
	}
	return err
}

// oldNames returns the receipts of the names that know some folders and that are not connected. A disconnect can leave the
// files of a folder, and a connect after that can give it another name.
func (r *reconciler) oldNames(find func(path string) string) (names []*reconciler) {
	entries, _ := os.ReadDir(manifest.ReceiptsDir(r.StateDir))
	for _, e := range entries {
		old := &reconciler{Options: r.Options, slug: strings.TrimSuffix(e.Name(), ".json")}
		if _, connected := r.m.Repos[old.slug]; connected {
			continue
		}
		path, text, _ := old.loadReceipts() // what nobody can read has no answer
		old.save = func() error { _, err := old.saveReceipts(path, text); return err }
		if slices.ContainsFunc(sortedKeys(old.files), func(key string) bool { return find(old.files[key].folder(key)) != "" }) {
			names = append(names, old)
		}
	}
	return names
}

// movedFrom finds the folder that dir was, and the receipts of that one. It is gone, and the files here are
// as MCPScope left them there. Many worktrees have the same files. So the one with the most of them counts,
// then the one that was a main folder or a worktree too, and then the one whose path ends in the same way.
func (r *reconciler) movedFrom(dir string) (from string, was map[string]receipt) {
	if !slices.ContainsFunc(Agents, func(v string) bool { _, err := os.Stat(filepath.Join(dir, agentFiles[v][0])); return err == nil }) {
		return "", nil // so that nothing has to read all receipts for a new worktree
	}
	all := maps.Collect(everyReceipt(r.StateDir))
	alike := map[string]int{}
	for key, rec := range all {
		if folder := rec.folder(key); folder != "" && rec.Folder == "" && rec.leftAt(filepath.Join(dir, strings.TrimPrefix(key, folder))) {
			alike[folder]++
		}
	}
	exclude := func(folder string) string { return filepath.Join(folder, ".git", "info", "exclude") }
	git, err := os.Stat(filepath.Join(dir, ".git"))
	main := err == nil && git.IsDir()
	sameKind := func(folder string) int {
		if _, was := all[exclude(folder)]; was == main {
			return 1
		}
		return 0
	}
	for _, folder := range sortedKeys(alike) {
		if _, err := os.Stat(folder); !errors.Is(err, os.ErrNotExist) {
			continue
		}
		if from == "" || cmp.Or(
			cmp.Compare(alike[folder], alike[from]), cmp.Compare(sameKind(folder), sameKind(from)), cmp.Compare(sameEnd(folder, dir), sameEnd(from, dir)),
		) > 0 {
			from = folder
		}
	}
	maps.DeleteFunc(all, func(key string, rec receipt) bool {
		return from == "" || rec.Folder != "" || rec.folder(key) != from && key != exclude(from)
	})
	return from, all
}

// leftAt reports whether a file at another place is as MCPScope left the one of the receipt. Two of three
// signs have to be there, because the owner can have a server that looks like one of MCPScope.
func (rec receipt) leftAt(path string) bool {
	text, err := os.ReadFile(path)
	if err != nil || filepath.Base(path) == "plugin.json" { // that one is the same everywhere
		return false
	}
	same, trace := rec.isOf(text), traced(rec.Vendor, path, text)
	fits := len(rec.Servers) > 0 && len(rec.fit(path)) == len(rec.Servers)
	return same && trace || same && fits || trace && fits
}

// sameEnd counts the names at the end that two paths have in common.
func sameEnd(a, b string) (n int) {
	x, y := strings.Split(a, "/"), strings.Split(b, "/")
	for n < min(len(x), len(y)) && x[len(x)-1-n] == y[len(y)-1-n] {
		n++
	}
	return n
}
