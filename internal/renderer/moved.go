package renderer

import (
	"cmp"
	"errors"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
)

// followMoves gives each folder that nobody knows the receipts of the one that it was before somebody moved
// it. Without them nothing tells whose a plain command is: one of MCPScope looks like one of the owner.
func (r *reconciler) followMoves(folders []string) {
	known := map[string]bool{}
	for key, rec := range r.files {
		known[rec.folder(key)] = true
	}
	for _, dir := range folders {
		if known[dir] {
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
		if from != "" && !slices.Contains(awayWorktrees(commonDir(r.root)), from) { // else it can still come back
			maps.DeleteFunc(r.files, func(key string, _ receipt) bool { _, moved := was[key]; return moved })
		}
	}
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
	same, trace := digest(text) == rec.SHA, traced(rec.Vendor, path, text)
	fits := len(rec.Servers) > 0 && rec.fit(path) == len(rec.Servers)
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
