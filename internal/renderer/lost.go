package renderer

import (
	"bytes"
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/brandonwie/mcpscope/internal/manifest"
)

// hide keeps the config files out of Git, because the access token is in them. But what Git ignores, it replaces
// and deletes without a question: a pull, a checkout or the end of a worktree is enough. The servers that the
// owner has in such a file go with it, and then only the receipts still know them.

// LostFile is a config file that somebody replaced or deleted, with the servers of its owner that went with it.
type LostFile struct {
	Agent, Path string
	Servers     []string
	Text        []byte // a config file that has only these servers
}

// KeepLost puts such files into a backup and returns its name. The package with the backups sets it, because
// that one needs this one.
var KeepLost = func(stateDir, slug, folder string, files []LostFile) (backupID string, err error) {
	return "", errors.New("this program has no backups")
}

// KeepAhead puts servers of the owner in files that Git still ignores into a backup before MCPScope stops watching them.
var KeepAhead func(stateDir, slug, folder string, files []LostFile) (backupID string, err error)

// LostServers returns what the next Render of a repository puts into a backup.
func LostServers(m *manifest.Manifest, slug string, opts Options) []LostFile {
	r := lookAt(m, slug, opts)
	_, _, _ = r.loadReceipts() // when nobody can read them, the next Render says so
	folders := r.folders()
	r.followMoves(folders)
	files, _ := r.lost(append(folders, r.removedFolders()...)...)
	return files
}

// HiddenServers returns the servers of the owner in the config files that Git ignores, as they are now. It notes them in
// the receipts too, because a disconnect that leaves these files needs that: no Render looks at them any more.
func HiddenServers(m *manifest.Manifest, slug string, opts Options) (files []LostFile, err error) {
	r := lookAt(m, slug, opts)
	path, old, err := r.loadReceipts()
	if err != nil {
		return nil, err
	}
	folders := r.folders()
	for _, key := range sortedKeys(r.files) {
		rec := r.files[key]
		dir := rec.folder(key)
		if _, _, settings := rec.split(key); settings || !slices.Contains(folders, dir) {
			continue
		}
		if _, err := os.Stat(key); err != nil { // what it had is lost already
			continue
		}
		if own, ok := rec.own(key); ok {
			rec.Passthrough = own
			r.files[key] = rec
		}
		if len(rec.Passthrough) > 0 && ignored(dir, strings.TrimPrefix(key, dir+"/")) {
			files = append(files, rec.lostFile(key, rec.Passthrough))
		}
	}
	_, err = r.saveReceipts(path, old)
	return files, err
}

// own returns the text of each server that a config file has and that is not as MCPScope wrote it. ok is false when
// MCPScope cannot read the file.
func (rec receipt) own(key string) (own map[string]json.RawMessage, ok bool) {
	own = map[string]json.RawMessage{}
	keep := func(name string, text []byte, now fileEntry) {
		if !slices.Contains(now.hashes, rec.Servers[name]) && !leadsHere(now.value) {
			own[name] = text
		}
	}
	text, err := readFile(key)
	if err != nil {
		return nil, false
	}
	if rec.Vendor == "codex" {
		doc, err := parseCodex(string(text))
		doc.owned = nil // the marker line can name one that somebody changed since then
		hashes := doc.serverHashes(nil)
		for name, text := range doc.others() {
			keep(name, text, fileEntry{doc.table(name), doc.noted(name), []string{hashes[name]}})
		}
		return own, err == nil
	}
	doc, err := ParseJSON(text)
	if err != nil {
		return nil, false
	}
	_, entries, err := doc.Entries(rec.object("")...)
	for name, text := range entries {
		keep(name, text, jsonEntry(text))
	}
	if rec.Vendor == "opencode" {
		maps.Copy(own, oldForm(doc))
	}
	return own, err == nil
}

// LostNote names the servers in one sentence.
func LostNote(files []LostFile) string {
	what, file := "this server of yours is gone", "the file"
	if len(files) > 1 {
		file = "the files"
	}
	if len(files) > 1 || len(files[0].Servers) > 1 {
		what = "these servers of yours are gone"
	}
	return fmt.Sprintf("%s, because Git or somebody else replaced or deleted %s: %s", what, file, InFiles(files))
}

// InFiles names the servers with their files.
func InFiles(files []LostFile) string {
	var servers []string
	for _, f := range files {
		servers = append(servers, inWords(f.Servers)+" in "+Tilde(f.Path))
	}
	return strings.Join(servers, "; ")
}

// keepLost puts the lost servers of some folders into a backup, and says so. After that the receipts do not know
// them any more, so this happens only once.
func (r *reconciler) keepLost(dirs ...string) error {
	files, receipts := r.lost(dirs...)
	if len(files) == 0 {
		maps.Copy(r.files, receipts)
		return nil
	}
	path, _ := manifest.ExpandHome(r.repo.Path)
	path = cmp.Or(r.root, path) // it can be gone
	if r.DryRun || r.CheckOnly {
		return r.action("all", path, "lost", LostNote(files)+". A copy would go into a backup")
	}
	id, err := "", r.stopped()
	if err == nil {
		id, err = KeepLost(r.StateDir, r.slug, path, files)
	}
	if err != nil {
		return err // the receipts still know them
	}
	maps.Copy(r.files, receipts)
	if err := r.save(); err != nil {
		return err
	}
	return r.action("all", path, "lost", fmt.Sprintf("%s. A backup has a copy: `mcpscope restore %s` puts it back, or says where it is", LostNote(files), id))
}

// lost finds the servers of the owner that went away with their file in some folders. When a file is there and Git
// does not share it, the owner took them out. But an empty one can come from a power failure, or from a program that
// was stopped while it wrote. receipts are those that change, without these servers.
func (r *reconciler) lost(dirs ...string) (files []LostFile, receipts map[string]receipt) {
	receipts = map[string]receipt{}
	for _, key := range sortedKeys(r.files) {
		rec := r.files[key]
		dir := rec.folder(key)
		if len(rec.Passthrough) == 0 || !slices.Contains(dirs, dir) {
			continue
		}
		gone := rec.missing(key, rec.Passthrough)
		text, err := readFile(key)
		there := len(bytes.TrimSpace(text)) > 0
		if there && err == nil && len(gone) > 0 {
			var shared bool
			if shared, err = GitTracked(dir, strings.TrimPrefix(key, dir+"/")); !shared {
				continue
			}
		}
		if len(gone) == 0 || err != nil {
			continue
		}
		rec.Passthrough = maps.Clone(rec.Passthrough)
		maps.DeleteFunc(rec.Passthrough, func(name string, _ json.RawMessage) bool { return gone[name] != nil })
		receipts[key] = rec
		if _, err := os.Stat(dir); err != nil { // no agent works there any more, so only the text of a server counts
			others := Folders(r.m, r.slug) // also those that the caller leaves out: see Options.New
			if r.root == "" {              // it was the folder of the repository
				others = LinkedWorktrees(r.gitFolder())
			}
			for _, other := range others {
				gone = rec.missing(filepath.Join(other, agentFiles[rec.Vendor][0]), gone)
			}
		} else if !there {
			for name, entry := range r.desired(dir, rec.Vendor) { // MCPScope writes this one too
				if entryHash(entry) == entryHash(rec.server(name, gone[name])) {
					delete(gone, name)
				}
			}
		}
		if len(gone) > 0 {
			files = append(files, rec.lostFile(key, gone))
		}
	}
	return files, receipts
}

// removedFolders returns the worktrees that only the receipts know. One that Git still knows can come back. A worktree
// that is connected on its own can be the folder of the repository.
func (r *reconciler) removedFolders() (dirs []string) {
	common := r.gitFolder()
	for _, key := range sortedKeys(r.files) {
		rec := r.files[key]
		if _, err := os.Stat(rec.folder(key)); len(rec.Passthrough) > 0 && errors.Is(err, os.ErrNotExist) && !r.handedOver(key) && !r.another(key, common) {
			dirs = append(dirs, rec.folder(key))
		}
	}
	if len(dirs) == 0 {
		return nil
	}
	if _, err := os.Stat(common); r.root == "" && err != nil { // with the whole repository, all its files are gone
		return nil
	}
	away := comesBack(awayWorktrees(common))
	return slices.DeleteFunc(dirs, func(dir string) bool { return away(dir) != "" })
}

// another reports whether a folder that is gone belonged to another repository, which had this name before. common is the
// Git folder of the one that has it now.
func (r *reconciler) another(key, common string) bool {
	rec := r.files[key]
	git := rec.Git
	if git == "" { // up to version 0.3 only the lines for Git told that, and only of a main folder
		git = filepath.Join(rec.folder(key), ".git")
		if _, known := r.files[filepath.Join(git, "info", "exclude")]; !known {
			return false
		}
	}
	return !SameFolder(git, common)
}

// gitFolder returns the Git folder of the repository. When its own folder is gone, only the receipts know that.
func (r *reconciler) gitFolder() string {
	if r.root != "" {
		return commonDir(r.root)
	}
	for _, key := range sortedKeys(r.files) {
		if rec := r.files[key]; rec.Vendor == "git" {
			return rec.gitFolder(key)
		}
	}
	return ""
}

// missing returns those of some servers that a config file does not have, or not in the same form.
func (rec receipt) missing(key string, servers map[string]json.RawMessage) map[string]json.RawMessage {
	now, gone := rec.entries(key), maps.Clone(servers)
	if text, _ := os.ReadFile(key); rec.Vendor == "opencode" && now != nil {
		doc, _ := ParseJSON(text)
		for name, raw := range oldForm(doc) {
			now[name] = jsonEntry(raw)
		}
	}
	maps.DeleteFunc(gone, func(name string, text json.RawMessage) bool {
		entry, there := now[name]
		return there && entryHash(entry.value) == entryHash(rec.server(name, text))
	})
	return gone
}

// server returns what an agent sees in the text of a server that a receipt remembers. The one of Codex is TOML.
func (rec receipt) server(name string, text json.RawMessage) any {
	value := decodeEntry(text)
	if toml, ok := value.(string); ok && rec.Vendor == "codex" {
		tables, _ := CodexServerTables(toml)
		return tables[name]
	}
	return value
}

// lostFile is a config file with only some servers.
func (rec receipt) lostFile(key string, servers map[string]json.RawMessage) LostFile {
	var names []string
	for _, name := range sortedKeys(servers) {
		names = append(names, strings.TrimPrefix(name, direct))
	}
	return LostFile{rec.Vendor, key, names, rec.config(servers)}
}

// config returns the text of such a file.
func (rec receipt) config(servers map[string]json.RawMessage) []byte {
	doc, _ := ParseJSON(nil)
	tables := map[string]string{}
	for _, name := range sortedKeys(servers) {
		if toml, ok := decodeEntry(servers[name]).(string); ok && rec.Vendor == "codex" {
			tables[name] = toml
		} else if old, ok := strings.CutPrefix(name, direct); ok {
			_, _ = doc.Set([]string{"mcp"}, old, servers[name])
		} else {
			_, _ = doc.Set(rec.object(""), name, servers[name])
		}
	}
	if rec.Vendor == "codex" {
		text, _ := AddCodexServers("", tables)
		return []byte(text)
	}
	return doc.Bytes()
}
