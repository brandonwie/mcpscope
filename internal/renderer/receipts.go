package renderer

import (
	"bytes"
	"cmp"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"syscall"
	"time"

	"github.com/brandonwie/mcpscope/internal/gitrepo"
	"github.com/brandonwie/mcpscope/internal/manifest"
	"github.com/brandonwie/mcpscope/internal/scanner"
)

// receipt says what MCPScope wrote into one file. Servers has a hash of each entry that is
// MCPScope's own; everything else in the file belongs to somebody else.
//
// Versions up to 0.3 wrote .mcp.json and the Antigravity config as a whole. Their receipts
// for these files have no Servers that count, and Passthrough lists the entries that are not
// MCPScope's. Passthrough and SHA are still written: an older service can run beside a newer
// command, and without them it would refuse the file or drop these entries. And when the file
// goes away, only Passthrough knows them: see lost. SHA has no fitting sum for a file with more in
// it than the older service would write again: see beyond03.
type receipt struct {
	Path     string            `json:"path"`
	Folder   string            `json:"folder,omitempty"` // that the entries are for, in Claude Code's own settings
	Git      string            `json:"git,omitempty"`    // the Git folder that its folder belongs to: see another
	Vendor   string            `json:"vendor"`
	SHA      string            `json:"sha256"`
	Marker   string            `json:"managed_marker"`
	Preimage string            `json:"preimage_sha256,omitempty"` // empty when MCPScope made the file
	Mode     uint32            `json:"mode,omitempty"`            // of the file before MCPScope wrote its access token into it
	Link     string            `json:"link,omitempty"`            // where a link led that the file, or its folder, replaced
	Servers  map[string]string `json:"server_hashes,omitempty"`
	Joined   bool              `json:"joined,omitempty"`        // Servers has what another name wrote there too. Version 0.3 did not look at that
	Had      []string          `json:"had,omitempty"`           // for Codex: the servers that MCPScope took out of the file. See lateAnswers
	ByEntry  bool              `json:"by_entry,omitempty"`      // Servers is complete, also when it is empty
	Made     int               `json:"made_objects,omitempty"`  // groups that MCPScope made around its entries
	Again    int               `json:"made_again,omitempty"`    // how often MCPScope made the file again, because it was gone
	Lines    []string          `json:"exclude_lines,omitempty"` // for .git/info/exclude

	Passthrough map[string]json.RawMessage `json:"passthrough,omitempty"` // for Codex, each is a string with TOML. See direct too

	// Somebody can kill the program at any moment. So a change notes here first what it is about to do, and
	// then the next command knows it whether it came to that or not: see settled and linkAt.
	Next *receipt `json:"next,omitempty"`       // what is right as soon as the file is written
	Was  string   `json:"was_sha256,omitempty"` // the file before that
	Gone string   `json:"gone,omitempty"`       // where the link led that goes away before the file comes
}

// beyond03 stands in front of the sum of a file with something in it that version 0.3 does not know. That one compares
// the whole word, and then it refuses the file and does not write over it. It also keeps the word as it is.
const beyond03 = "not-for-0.3:"

// isOf reports whether a receipt is about just this text.
func (rec receipt) isOf(text []byte) bool {
	return strings.TrimPrefix(rec.SHA, beyond03) == digest(text)
}

// settingsKey names the receipt for the entries of one folder in Claude Code's own settings. That of any
// other file has the name of the file.
func settingsKey(path, dir string) string { return path + "#" + dir }

// split takes the name of a receipt apart: the file, and the folder when it is Claude Code's own settings.
// A # can be in every path, so the receipt says which folder it is. One of version 0.3 does not, and
// there only the # right behind the name of the settings counts.
func (rec receipt) split(key string) (path, dir string, settings bool) {
	if rec.Folder != "" {
		return strings.TrimSuffix(key, settingsKey("", rec.Folder)), rec.Folder, true
	}
	const name = "/.claude.json"
	if path, dir, settings = strings.Cut(key, settingsKey(name, "")); settings {
		path += name
	}
	return path, dir, settings
}

// whole reports whether version 0.3 or an older one wrote the file, which they did as a whole for two agents.
func (rec receipt) whole(key string) bool {
	_, _, settings := rec.split(key)
	return rec.SHA != "" && !rec.ByEntry && (rec.Vendor == "claude" && !settings || rec.Vendor == "agy")
}

// object says where the servers are in a JSON file. dir is the folder that split returned.
func (rec receipt) object(dir string) []string {
	switch {
	case dir != "":
		return []string{"projects", dir, "mcpServers"}
	case rec.Vendor == "opencode":
		return []string{"mcp", "servers"}
	}
	return []string{"mcpServers"}
}

// direct stands in front of the name of a server that OpenCode has directly under mcp, and not under mcp.servers. That
// is the form of its version 1. Version 2 still reads it, but of two servers with one name it takes the other one.
const direct = "mcp\x00"

// oldForm returns these servers. All of them belong to the owner.
func oldForm(doc *JSONDoc) map[string]json.RawMessage {
	_, entries, _ := doc.Entries("mcp")
	servers := map[string]json.RawMessage{}
	for name, text := range entries {
		if scanner.OpenCodeServer(name) {
			servers[direct+name] = text
		}
	}
	return servers
}

type reconciler struct {
	personalManifest string // global commands must find custom settings even in a new shell
	Options
	noReceipts bool   // nothing tells what MCPScope wrote for the repository
	traces     bool   // a file in the folder at hand shows that MCPScope wrote it
	emptied    string // the last file that lost everything, or would lose it

	m                 *manifest.Manifest
	slug, root, token string
	repo              manifest.RepoConfig
	codex             CodexServers // the settings of the person
	report            *Report
	files             map[string]receipt
	save              func() error    // writes files down
	settings          *JSONDoc        // Claude Code's own, as they were at first
	lock              string          // of a Git command that still changes the folder
	unlinked          bool            // an old link is gone, and the files in its place have to come
	seenNow           []ownFile       // see ownFiles
	exposed           map[string]bool // those that are hidden now
	way, effect       string          // see wayOut
	begins            bool            // see Begin
	second            bool            // a second MCPScope writes the same files
	fresh             []newFile
	outerCache        map[string]*outerGit // per-command batch answers for enclosing repositories
	outerErr          map[string]error     // per-folder enclosing .git read errors
}

const pluginDir = ".agents/plugins/" + agyPluginName
const marker = "mcpscope-generated"

func digest(data []byte) string { return fmt.Sprintf("%x", sha256.Sum256(data)) }
func encode(v any) []byte       { b, _ := json.MarshalIndent(v, "", "  "); return append(b, '\n') }
func encodeNoEscape(v any) []byte {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "  ")
	_ = enc.Encode(v)
	return buf.Bytes()
}

func (r *reconciler) run() (retErr error) {
	path, old, err := r.loadReceipts()
	if err != nil {
		return err
	}
	r.save = func() error {
		if r.CheckOnly || r.DryRun {
			return nil
		}
		if err := r.stopped(); errors.Is(err, ErrGivenUp) {
			return err
		}
		now, err := r.saveReceipts(path, old)
		if err == nil {
			old = now
		}
		return err
	}
	defer func() { // also after an error, because some files are written by then
		if err := r.save(); !errors.Is(err, ErrGivenUp) {
			retErr = errors.Join(retErr, err)
		}
	}()
	if err := r.removeTemps(r.writtenOutside(r.root)...); err != nil {
		return err
	}
	agents := r.agents
	if agents == nil {
		agents = r.repo.Vendors
	}
	var legacy map[string]string
	if r.clean && r.root != "" && len(agents) == len(Agents) && r.Leave == nil {
		// Now, because the links into the old folder tell which of its files are MCPScope's.
		if legacy, err = LegacyFiles(r.root); err != nil {
			return err
		}
	}
	folders, unwanted := r.join(r.folders(), agents)
	names := r.followMoves(folders)
	r.noReceipts = len(r.files) == 0
	r.noteOldLines(folders)
	if err := r.forget(names); err != nil {
		return err
	}
	if err := r.keepLost(r.removedFolders()...); err != nil {
		return err
	}
	if !r.clean && r.root != "" { // else the repository can come back
		stuck := r.takeBack(append(unwanted, r.leftFiles()...))
		for _, b := range r.Begun {
			if stuck[b.Folder] != nil { // it comes here again, and one report about its files is enough
				b.by.report.Actions = nil
			}
		}
		maps.Copy(r.report.Stuck, stuck)
	}
	allFolders := slices.Concat(folders, r.rest(folders))
	r.prefetchEnclosing(allFolders)
	for i, dir := range allFolders {
		write := func() ([]Action, error) { return r.attachAll(dir, agents) }
		if i >= len(folders) {
			write = func() ([]Action, error) { return r.lookOnly(dir) }
		}
		if r.EachFolder == nil {
			_, err = write()
		} else {
			err = r.EachFolder(dir, write)
		}
		if errors.Is(err, fs.SkipAll) {
			break
		}
		if err != nil {
			return err
		}
	}
	if note := r.exposedNote(); note != "" {
		_ = r.action("all", r.root, "hidden", note)
	}
	if r.second {
		r.report.Actions = append(r.report.Actions, Action{Repo: r.slug, Vendor: "all", Path: r.root, Status: "two_writers",
			Detail: "another MCPScope, for example of a second computer, also writes the config files here, and agents can use only the last one",
			Effect: "Disconnect the folder on one of the two.", Repair: "mcpscope remove-repo " + r.slug})
	}
	if !r.clean {
		r.nameLines()
		return nil
	}
	if err := r.cleanRest(folders); err != nil || r.CheckOnly || r.DryRun || r.root == "" {
		return err // files that are not here now stay hidden from Git
	}
	if legacy != nil && !r.report.Refused { // a link that has to stay can lead to them
		if err := r.RemoveLegacy(r.root, legacy); err != nil {
			return err
		}
	}
	r.forgetReplaced()
	r.agents = slices.DeleteFunc(slices.Clone(r.agents), func(v string) bool { // one line hides the files of all folders
		return slices.ContainsFunc(folders, func(dir string) bool { return r.leaves(dir, v) })
	})
	if err := r.unhide(); err != nil {
		return err
	}
	return r.tellHidden(folders)
}

func (r *reconciler) leaves(dir, v string) bool { return r.Leave != nil && r.Leave(dir, v) }

// attachAll does the work in one folder, and returns what it did there, in the order of the agents.
func (r *reconciler) attachAll(dir string, agents []string) ([]Action, error) {
	before := len(r.report.Actions)
	err := r.attachEach(dir, agents)
	if e := r.tellExposed(dir, before); err == nil {
		err = e
	}
	actions := r.report.Actions[before:]
	slices.SortStableFunc(actions, func(a, b Action) int { return byPlaceIn(agents)(a.Vendor, b.Vendor) })
	return actions, err
}

// attachEach saves the receipts after each change, so that after a kill only the last file has to tell what
// came of it. Somebody can remove a worktree at any moment, and it must not come back.
func (r *reconciler) attachEach(dir string, agents []string) error {
	r.settle(dir)
	if r.gone(dir) {
		return nil
	}
	if err := r.askMissing(dir, agents); err != nil {
		return err
	}
	if err := r.removeTemps(writtenIn(dir)...); err != nil {
		return err
	}
	if r.lock == "" { // else Git is just about to replace the files
		if err := r.keepLost(dir); err != nil {
			return err
		}
	}
	r.traces = tracesIn(dir) // now, because cleaning takes them away
	for _, v := range slices.SortedStableFunc(slices.Values(agents), byPlaceIn(soonest)) {
		if r.leaves(dir, v) {
			continue
		}
		r.unlinked = false
		if err := r.stopped(); err != nil || r.gone(dir) {
			return err
		}
		done := len(r.report.Actions)
		err := r.attach(dir, v)
		if slices.ContainsFunc(r.report.Actions[done:], Action.changed) {
			_ = r.save() // When this does not work, the last one tells it.
		}
		if err != nil {
			return err
		}
	}
	if r.clean || slices.Contains(r.repo.Vendors, "codex") {
		return nil
	}
	return r.dropLateAnswers(dir)
}

// settle waits for Git before the work in a folder, because it replaces the files there during a switch to another
// branch. r.lock is what it still holds after that. Waiting for a given owning lock happens at most once per command.
func (r *reconciler) settle(dir string) {
	r.lock = r.waitOwnLock(dir, false)
}

func (r *reconciler) waitOwnLock(dir string, alwaysWait bool) string {
	if r.CheckOnly || r.DryRun {
		return ""
	}
	lock := gitrepo.OwnLockPath(dir, !alwaysWait)
	if lock == "" {
		return ""
	}
	if r.timedOutLocks[lock] {
		return lock
	}
	var got string
	if alwaysWait {
		got = gitrepo.WaitLock(dir, time.Second)
	} else {
		got = gitrepo.Settled(dir, time.Second)
	}
	if got != "" {
		if r.timedOutLocks == nil {
			r.timedOutLocks = map[string]bool{}
		}
		r.timedOutLocks[got] = true
	}
	return got
}

// soonest are the agents in the order in which they read their files in a new worktree. A Codex that
// runs already does it at once, and Claude Code has to start before that.
var soonest = []string{"codex", "claude", "opencode", "agy"}

func byPlaceIn(list []string) func(a, b string) int {
	return func(a, b string) int { return slices.Index(list, a) - slices.Index(list, b) }
}

// askMissing asks the caller before the work in a folder where a config file is gone that MCPScope wrote. Somebody
// can be about to remove the whole folder, and then the servers in that file are not lost.
func (r *reconciler) askMissing(dir string, agents []string) error {
	gone := func(v string) bool {
		_, err := os.Stat(ConfigFile(dir, v))
		return r.files[ConfigFile(dir, v)].SHA != "" && errors.Is(err, fs.ErrNotExist)
	}
	if r.Missing == nil || !slices.ContainsFunc(agents, gone) {
		return nil
	}
	return r.Missing()
}

// stopped asks the caller, except when an old link is gone already: the new file has the
// servers of the user that were behind it.
func (r *reconciler) stopped() error {
	if r.Stopped == nil || r.unlinked {
		return nil
	}
	return r.Stopped()
}

// noted saves the receipts before a change, and asks the caller again, because that can take some time.
func (r *reconciler) noted() error {
	if err := r.save(); err != nil {
		return err
	}
	return r.stopped()
}

// saveReceipts makes a file of the receipts when old, which is what the file has, differs. It
// returns the new text of the file.
func (r *reconciler) saveReceipts(path string, old []byte) ([]byte, error) {
	maps.DeleteFunc(r.files, func(_ string, rec receipt) bool { // of a file that never came
		return rec.Vendor != "git" && rec.Next == nil && rec.SHA+rec.Link+rec.Gone == ""
	})
	if len(r.files) == 0 {
		if old == nil {
			return nil, nil
		}
		return nil, os.Remove(path)
	}
	data := encodeNoEscape(r.files) // the text of the owner's servers is in them
	if bytes.Equal(old, data) {
		return old, nil
	}
	if err := manifest.PrivateDir(filepath.Dir(filepath.Dir(path))); err != nil {
		return nil, FileError(path, err)
	}
	return data, atomicWriteFile(path, data, 0600)
}

// PutReceiptsBack restores what MCPScope knows about the files of a repository when a backup puts them
// back. saved are the receipts of that time by the name of their repository, back tells which of them are
// right again, and name is what the repository is called from now on. back gets the name that a receipt is
// from, its key, and the folder of the repository or worktree that it is about, or an exclude file and "".
// The lines there come back too, because the files that they hide can hold the access token.
func PutReceiptsBack(m *manifest.Manifest, slug, name string, saved map[string][]byte, back func(from, key, folder string) bool, opts Options) error {
	r := lookAt(m, slug, opts)
	path, old, err := r.loadReceipts()
	if err != nil {
		return err
	}
	maps.DeleteFunc(r.files, func(key string, rec receipt) bool { return rec.Vendor != "git" && back(name, key, rec.folder(key)) })
	for _, from := range sortedKeys(saved) {
		var was map[string]receipt
		if err := json.Unmarshal(saved[from], &was); err != nil {
			return fmt.Errorf("invalid receipt in the backup: %w", err)
		}
		for _, key := range sortedKeys(was) {
			rec := was[key]
			if !back(from, key, rec.folder(key)) {
				continue
			}
			if rec.Vendor != "git" {
				r.files[key] = rec
				continue
			}
			lines := LinesFor(m, slug, r.root, rec.Lines)
			if err := r.AddExcludeLines(key, lines...); err != nil {
				return err
			}
			r.note(key, lines...)
		}
	}
	if name != slug { // what is about another repository keeps its name: see foreign
		renamed := &reconciler{Options: r.Options, slug: name}
		newPath, newOld, err := renamed.loadReceipts()
		if err != nil {
			return err
		}
		maps.DeleteFunc(renamed.files, func(key string, rec receipt) bool { return !r.foreign(key, rec) })
		maps.DeleteFunc(r.files, func(key string, rec receipt) bool {
			if r.foreign(key, rec) {
				return false
			}
			renamed.files[key] = rec
			return true
		})
		if _, err := renamed.saveReceipts(newPath, newOld); err != nil {
			return err
		}
	}
	_, err = r.saveReceipts(path, old)
	return err
}

// Knows reports whether receipts tell of entries that MCPScope wrote for an agent in a folder.
func Knows(receipts []byte, dir, agent string) bool {
	var files map[string]receipt
	_ = json.Unmarshal(receipts, &files) // what nobody can read tells nothing
	for key, rec := range files {
		if rec.Vendor == agent && SameFolder(rec.folder(key), dir) {
			return true
		}
	}
	return false
}

// TakeReceipts tells a repository what MCPScope wrote into its files while they belonged to another
// one, such as those of a worktree that gets its own entry or loses it. A plain command does not
// show that it is MCPScope's, so turning its server off would leave it in the file.
func TakeReceipts(m *manifest.Manifest, from, slug string, opts Options) error {
	ours, theirs := &reconciler{Options: opts, slug: slug}, &reconciler{Options: opts, slug: from}
	if _, _, err := ours.loadReceipts(); err != nil {
		return err
	}
	_, raw, err := theirs.loadReceipts()
	if raw == nil || err != nil {
		return err
	}
	folders := Folders(m, slug)
	find := finder(folders)
	theirs.takeAll(find) // theirs are the newer ones, also when the folder had another name for them
	theyWrote := func(_, key, folder string) bool {
		rec, known := theirs.files[key]
		if rec.Vendor == "git" {
			return slices.ContainsFunc(folders, func(dir string) bool { p, _, _ := ExcludeFile(dir, "claude"); return SameFolder(p, key) })
		}
		return known && find(folder) != ""
	}
	for key, rec := range theirs.files {
		if rec.Vendor == "git" { // a line that went away since then does not come back
			rec.Lines = linesIn(key, rec.Lines)
		} else {
			rec = rec.and(ours.files[key], key)
		}
		theirs.files[key] = rec
	}
	return PutReceiptsBack(m, slug, slug, map[string][]byte{from: encode(theirs.files)}, theyWrote, opts)
}

// ForgetOutdated makes a repository forget the files of a folder in which nothing is left of what it wrote. The folder
// had an entry of its own in the meantime, so this repository cannot tell any more who took a server out there.
func ForgetOutdated(m *manifest.Manifest, slug, folder string, opts Options) error {
	r := lookAt(m, slug, opts)
	path, old, err := r.loadReceipts()
	if err != nil {
		return err
	}
	maps.DeleteFunc(r.files, func(key string, rec receipt) bool { return SameFolder(rec.folder(key), folder) && rec.outdated(key) })
	_, err = r.saveReceipts(path, old)
	return err
}

// outdated reports whether nothing is left of what the receipt says about a file. A link that a stopped command took
// away still has to come back.
func (rec receipt) outdated(key string) bool {
	path, _, _ := rec.split(key)
	text, _ := os.ReadFile(path)
	return rec.Gone == "" && len(rec.fit(key)) == 0 && !rec.isOf(text)
}

// ServersIn returns the servers that MCPScope wrote into a config file, as the text of saved receipts says. In Claude Code's
// own settings it wrote them for a folder.
func ServersIn(receipts []byte, path, folder string) []string {
	return sortedKeys(savedServers(receipts, path, folder))
}

// SavedWrites holds the receipts of a backup or the current ones, keyed by file and project.
type SavedWrites map[string]receipt

// CurrentWrites reads the current receipts once for a whole backup list.
// Several repositories can have written the same file through a worktree.
func CurrentWrites(stateDir string) SavedWrites {
	files := SavedWrites{}
	for key, rec := range everyReceipt(stateDir) {
		rec = rec.settled(key)
		if other, ok := files[key]; ok {
			rec = rec.and(other, key)
		}
		files[key] = rec
	}
	return files
}

// SavedServer reports whether MCPScope wrote this entry and whether it still matches.
func (files SavedWrites) SavedServer(path, folder, name, text string, file []byte, live bool) (known, unchanged bool) {
	key := path
	if folder != "" {
		key = settingsKey(path, folder)
	}
	rec := files[key]
	sum, ok := rec.Servers[name]
	if !ok && rec.whole(key) {
		// A changed 0.3 file tells us nothing about a single live entry.
		same := rec.isOf(file)
		return !live || same, same
	}
	if !ok || len(sum) != 2*sha256.Size {
		return false, false
	}
	if filepath.Ext(path) == ".toml" {
		if live {
			// A later tool approval does not replace the command. In a
			// backup the approval itself is a personal edit worth keeping.
			doc, err := parseCodex(text)
			if err != nil {
				return false, false
			}
			return true, doc.serverHashes(nil)[name] == sum
		}
		return true, digest([]byte(strings.TrimSpace(text))) == sum
	}
	return true, slices.Contains(jsonEntry([]byte(text)).hashes, sum)
}

func savedServers(receipts []byte, path, folder string) map[string]string {
	var files map[string]receipt
	_ = json.Unmarshal(receipts, &files) // what nobody can read names none
	if folder != "" {
		path = settingsKey(path, folder)
	}
	return files[path].Servers
}

// MadeAgain returns how often MCPScope made a config file again, because it was gone, as the text of saved receipts says.
func MadeAgain(receipts []byte, path string) int {
	var files map[string]receipt
	_ = json.Unmarshal(receipts, &files)
	return files[path].Again
}

// Written returns the servers that are in a config file just as MCPScope wrote them last, as its receipts say, and whether
// the whole file is as MCPScope left it.
func Written(stateDir, path string) (servers []string, whole bool) {
	text, _ := os.ReadFile(path) // of a file that nobody can read, nothing is known
	for key, rec := range everyReceipt(stateDir) {
		if key == path {
			rec = rec.settled(key)
			servers, whole = append(servers, sortedKeys(rec.fit(key))...), whole || rec.isOf(text)
		}
	}
	return servers, whole
}

// and joins two receipts about one file, because MCPScope can have written into it under two names. rec is the newer one,
// and it knows what the other name had written. Version 0.3 did not look at that. There the one that fits better is the
// newer one, and what is still in the file as the other one says is MCPScope's too: a plain command does not show it.
func (rec receipt) and(other receipt, key string) receipt {
	if rec.Joined && other.Joined {
		return rec
	}
	fits, more := rec.fit(key), other.fit(key)
	if len(more) > len(fits) {
		rec, more = other, fits
	}
	all := map[string]string{}
	maps.Copy(all, rec.Servers)
	maps.Copy(all, more)
	rec.Servers = all
	return rec
}

// fit returns the entries that are in the file as the receipt says.
func (rec receipt) fit(key string) map[string]string {
	path, dir, _ := rec.split(key)
	text, _ := os.ReadFile(path) // without the file nothing fits
	now := map[string]string{}
	if rec.Vendor == "codex" {
		if doc, err := parseCodex(string(text)); err == nil {
			now = doc.serverHashes(nil)
		}
	} else if doc, err := ParseJSON(text); err == nil {
		_, entries, _ := doc.Entries(rec.object(dir)...)
		for name, raw := range entries {
			now[name] = entryHash(decodeEntry(raw))
		}
	}
	fits := maps.Clone(rec.Servers)
	maps.DeleteFunc(fits, func(name, hash string) bool { return now[name] != hash })
	return fits
}

// Folders returns the folders whose config files MCPScope keeps for a connected repository: its
// own folder and the linked worktrees that have no entry of their own.
func Folders(m *manifest.Manifest, slug string) []string { return lookAt(m, slug, Options{}).folders() }

// lookAt returns a reconciler that writes nothing. Its root is "" when the folder of the repository is gone.
func lookAt(m *manifest.Manifest, slug string, opts Options) *reconciler {
	if opts.StateDir == "" {
		opts.StateDir = manifest.DefaultStateDir()
	}
	r := &reconciler{Options: opts, m: m, slug: slug, repo: m.Repos[slug]}
	if root, err := manifest.ExpandHome(r.repo.Path); err == nil && root != "" {
		if real, err := filepath.EvalSymlinks(root); err == nil {
			r.root = real
		}
	}
	return r
}

// folders returns the folders that hold the config files of the repository: its own one, and the linked
// worktrees when it is their keeper. A worktree that has an entry of its own belongs to that one alone, and one
// that somebody still makes is not among them.
func (r *reconciler) folders() []string {
	if r.root == "" { // the folder is gone
		return nil
	}
	folders := []string{r.root}
	place, err := gitrepo.Locate(r.root)
	if keeper := Keeper(r.m, r.root); err != nil || place.Main != r.root || r.repo.Worktrees == "none" || keeper != "" && keeper != r.slug {
		return folders
	}
	common, _ := gitrepo.CommonDir(r.root)
	for _, wt := range gitrepo.Worktrees(common) {
		if r.New != nil && !slices.Contains(r.New, wt.Folder) || wt.Folder == "" || wt.BeingMade() {
			continue // The service writes there as soon as it is complete.
		}
		dir, err := filepath.EvalSymlinks(wt.Folder)
		its, linked := gitrepo.CommonDir(dir) // Git also lists a folder that belongs to another repository by now
		if err == nil && linked && SameFolder(its, common) && !SameFolder(dir, r.root) && r.ownEntry(dir) == "" {
			folders = append(folders, dir)
		}
	}
	slices.Sort(folders[1:])
	return folders
}

// Keeper returns the connected repository that keeps the config files of all worktrees up to date, or "". dir is
// one of the folders that share a Git folder. Only the main folder does this: a worktree that is connected on
// its own changes nothing outside itself. A bare repository has no main folder, so there the first worktree
// that was connected does it. Two of them would write over each other. Up to version 0.3 all of them did it, and
// then the first name counts.
func Keeper(m *manifest.Manifest, dir string) string {
	common := commonDir(dir)
	for _, slug := range sortedKeys(m.Repos) {
		repo := m.Repos[slug]
		if common == "" || repo.Worktrees == "none" || len(repo.Vendors) == 0 { // read only, it keeps nothing
			continue
		}
		root := lookAt(m, slug, Options{}).root
		if place, err := gitrepo.Locate(root); err == nil && place.Main == root && SameFolder(commonDir(root), common) {
			return slug
		}
	}
	return ""
}

// KeptBy returns the connected repository that keeps the config files of a folder up to date together with its
// own, because the folder is one of its worktrees. It returns "" when there is none, and when the folder has an
// entry of its own.
func KeptBy(m *manifest.Manifest, dir string) string {
	slug := Keeper(m, dir)
	if folders := Folders(m, slug); len(folders) > 1 && finder(folders[1:])(dir) != "" {
		return slug
	}
	return ""
}

// ownEntry returns the name of the other entry in the manifest that a folder has, or "".
func (r *reconciler) ownEntry(dir string) string {
	for slug, repo := range r.m.Repos {
		if slug == r.slug {
			continue
		}
		if path, err := manifest.ExpandHome(repo.Path); err == nil && SameFolder(path, dir) {
			return slug
		}
	}
	return ""
}

// handedOver reports whether a file belongs to another connected repository by now: its folder has an entry of its
// own, or another worktree keeps it and wrote it since then. The receipts can still name it.
func (r *reconciler) handedOver(key string) bool {
	dir := r.files[key].folder(key)
	if r.ownEntry(dir) != "" {
		return true
	}
	keeper := Keeper(r.m, dir)
	return keeper != "" && keeper != r.slug && !r.leadsHere(key)
}

// foreign reports whether a receipt is about another repository. Under one name there can be two of them: a
// disconnect can leave the files of a folder together with their receipts, and up to version 0.3 a new folder
// replaced one with the same name. Nothing in the other one is for this one to change, to save or to show to
// Git. A folder that is gone is nobody's, because somebody can have moved it here.
func (r *reconciler) foreign(key string, rec receipt) bool {
	own := commonDir(r.root)
	if r.root == "" { // only the receipts can tell where it had its Git folder
		dir, _ := manifest.ExpandHome(r.repo.Path)
		own = filepath.Join(dir, ".git")
		if _, known := r.files[filepath.Join(own, "info", "exclude")]; !known {
			return false
		}
	}
	folder := rec.gitFolder(key)
	_, err := os.Stat(folder)
	return err == nil && !SameFolder(folder, own)
}

// gitFolder returns the Git folder of the repository that a receipt is about, or "".
func (rec receipt) gitFolder(key string) string {
	if rec.Vendor == "git" {
		return filepath.Dir(filepath.Dir(key)) // of .git/info/exclude
	}
	return commonDir(rec.folder(key))
}

// KnownAs returns the folder of another repository when MCPScope remembers only files of that one under a
// name, else "". folder is the one that asks.
func KnownAs(stateDir, name, folder string) (other string) {
	asks := &manifest.Manifest{Repos: map[string]manifest.RepoConfig{name: {Path: folder}}}
	r := lookAt(asks, name, Options{StateDir: stateDir})
	_, _, _ = r.loadReceipts() // when nobody can read them, the next step says so
	for _, key := range sortedKeys(r.files) {
		if rec := r.files[key]; r.foreign(key, rec) {
			other = strings.TrimSuffix(rec.gitFolder(key), "/.git")
		} else if rec.gitFolder(key) != "" {
			return ""
		}
	}
	return other
}

// cleanRest takes MCPScope's entries out of the places that only the receipts still know,
// such as Claude Code's settings for a worktree that is gone.
func (r *reconciler) cleanRest(done []string) error {
	var told []string
	var last string
	away := comesBack(awayWorktrees(commonDir(r.root)))
	for _, key := range slices.Sorted(maps.Keys(r.files)) {
		rec, open := r.files[key]
		dir := rec.folder(key)
		if !open || dir == "" || !slices.Contains(r.agents, rec.Vendor) || slices.Contains(done, dir) || r.foreign(key, rec) || r.leaves(dir, rec.Vendor) {
			continue
		}
		_, _, settings := rec.split(key)
		_, gone := os.Stat(dir)
		if gone != nil && !settings && (r.root == "" || away(dir) != "") {
			// It can come back, with the access token in it. So the receipt stays, and with it the
			// lines that hide the files: see DropExcludeLines.
			if r.root != "" && !slices.Contains(told, dir) {
				told = append(told, dir)
				detail := "this worktree is not there now, so the entries of MCPScope stay in its files. To remove them when it is back, connect the repository again"
				if len(r.agents) == len(Agents) {
					detail += ", and then disconnect it"
				}
				_ = r.action("all", dir, "skipped_missing", detail)
			}
			continue
		}
		if r.handedOver(key) && !r.leadsHere(key) {
			delete(r.files, key)
			continue
		}
		if other := r.ownEntry(dir); other != "" {
			r.report.Actions = append(r.report.Actions, Action{
				Repo: r.slug, Vendor: rec.Vendor, Path: rec.Path, Status: "kept",
				Detail: "its folder is connected as " + other + ", so the entries of MCPScope stay in it", Repair: "mcpscope remove-repo " + other + " --clean",
			})
			continue
		}
		if dir != last {
			last = dir
			r.settle(dir)
		}
		err := r.removeTemps(writtenIn(dir)...)
		if err == nil && gone == nil && r.lock == "" { // run did this already for a folder that is gone for good
			err = r.keepLost(dir)
		}
		if err == nil {
			err = r.attach(dir, rec.Vendor)
		}
		if err != nil {
			return err
		}
	}
	return nil
}

// leadsHere reports whether a file sends its agent to MCPScope for this repository.
func (r *reconciler) leadsHere(key string) bool {
	rec := r.files[key]
	path, dir, settings := rec.split(key)
	text, _ := os.ReadFile(path)
	if settings { // only the entries for one folder count
		doc, err := ParseJSON(text)
		if err != nil {
			return false
		}
		_, entries, _ := doc.Entries(rec.object(dir)...)
		text = encode(entries)
	}
	slug := regexp.QuoteMeta(r.slug)
	return regexp.MustCompile(`/mcp/r/` + slug + `/|"--repo",\s*"` + slug + `"`).Match(text)
}

// folder returns the folder of the repository or worktree that a receipt belongs to.
func (rec receipt) folder(key string) string {
	if _, dir, settings := rec.split(key); settings {
		return dir
	}
	for _, rel := range agentFiles[rec.Vendor] {
		if dir, ok := strings.CutSuffix(key, "/"+rel); ok {
			return dir
		}
	}
	return ""
}

func (r *reconciler) action(v, path, status, detail string) error {
	r.report.Actions = append(r.report.Actions, Action{Repo: r.slug, Vendor: v, Path: path, Status: status, Detail: detail})
	r.report.Drifted = r.report.Drifted || status == "drift"
	return nil
}

func ClaudeConfigPath(dir string) string {
	if dir == "" {
		dir = os.Getenv("CLAUDE_CONFIG_DIR")
	}
	if dir == "" {
		dir, _ = os.UserHomeDir()
	}
	return filepath.Join(dir, ".claude.json")
}

// Accept only the exact targets created by the legacy renderer.
func (r *reconciler) legacyTarget(link, target, part string) bool {
	if !filepath.IsAbs(target) {
		target = filepath.Join(filepath.Dir(link), target)
	}
	home, _ := os.UserHomeDir()
	for _, base := range []string{filepath.Join(r.root, ".local", "mcpscope"), filepath.Join(home, ".local", "state", "mcpscope", "rendered", r.slug), filepath.Join(r.StateDir, "rendered", r.slug)} {
		expected := filepath.Join(base, part)
		if filepath.Clean(target) == expected {
			return true
		}
		a, ea := filepath.EvalSymlinks(target)
		b, eb := filepath.EvalSymlinks(expected)
		if ea == nil && eb == nil && a == b {
			return true
		}
	}
	return false
}

func marked(v, p string, raw []byte) bool {
	if v == "codex" {
		d, e := parseCodex(string(raw))
		return e == nil && d.marked
	}
	var doc struct {
		Comment           string `json:"_comment"`
		Name, Description string
	}
	if json.Unmarshal(scanner.WithoutMark(raw), &doc) != nil {
		return false
	}
	if filepath.Base(p) == "plugin.json" {
		return doc.Name == agyPluginName && doc.Description == pluginNote
	}
	return strings.HasPrefix(doc.Comment, marker+":")
}

// apply brings one file from old to next and records it under key. next is nil to remove the
// file, and old is nil when there is none. force also writes the same text again, to replace
// a link by a file. note says what the reader should know about the result.
func (r *reconciler) apply(v, key, p string, old, next []byte, rec receipt, force bool, note string) error {
	if !r.clean {
		if old == nil {
			if rec.Preimage = ""; next != nil && rec.SHA != "" && rec.SHA != digest(nil) {
				rec.Again++
			}
		} else if rec.SHA == "" && !traced(v, p, old) {
			rec.Preimage, rec.Mode = digest(old), uint32(modeOf(p, 0))
			note = sentence(note, unusualNote(p))
		}
		rec.Path, rec.Vendor, rec.SHA, rec.Joined, rec.Next, rec.Was = p, v, digest(next), true, nil, ""
		rec.Git = commonDir(rec.folder(key))
		if !r.knownTo03(v, key, next, rec) {
			rec.SHA = beyond03 + rec.SHA
		}
	}
	status := "unchanged"
	if force || !bytes.Equal(old, next) || (old == nil) != (next == nil) {
		was, known := r.files[key]
		err := r.stopped()
		if err == nil && old == nil && r.files[key].SHA != "" && r.Missing != nil {
			err = r.Missing()
		}
		if err == nil && r.begins && old != nil {
			err = errThere
		}
		if err == nil && !r.clean {
			err = r.announce(key, rec, old)
		}
		if err == nil {
			_, _, settings := receipt{Vendor: v, Folder: rec.Folder}.split(key)
			wt := ""
			if !settings {
				wt = receipt{Vendor: v}.folder(key)
			}
			status, err = r.write(v, wt, p, old, next, r.mode(rec, next), old == nil && !force)
		}
		if err != nil { // so whatever is there now is not from MCPScope
			if r.files[key] = was; !known {
				delete(r.files, key)
			}
			return err
		}
	}
	if len(next) == 0 {
		r.emptied = p
	}
	if !r.clean {
		r.files[key] = rec
		return r.action(v, p, status, note)
	}
	delete(r.files, key)
	if status != "unchanged" || note != "" {
		_ = r.action(v, p, status, note)
	}
	_, dir, _ := rec.split(key)
	if dir == "" && r.toldExposed(v, key) {
		return nil
	}
	return r.tokenLeft(v, p, next, dir)
}

// knownTo03 reports whether version 0.3 would write all that is in a file again. It writes .mcp.json and the two files for
// Antigravity as a whole: its own comment and the servers, or three fixed words about the plugin. In every other
// file it changes only single entries.
func (r *reconciler) knownTo03(v, key string, text []byte, rec receipt) bool {
	_, _, settings := rec.split(key)
	switch {
	case v != "agy" && (v != "claude" || settings):
		return true
	case filepath.Base(key) == "plugin.json":
		return entryHash(decodeEntry(text)) == entryHash(agyPlugin)
	}
	doc, err := ParseJSON(text)
	if err != nil {
		return false
	}
	known := map[string]bool{"_comment": marked(v, key, text), "mcpServers": true}
	for _, m := range doc.members(doc.root().at) {
		if !known[m.key] {
			return false
		}
		known[m.key] = false // a second one would be gone
	}
	for name, raw := range rec.Passthrough {
		var value any // it reads each number as a float, and it drops a server that MCPScope offers live under that name
		if _ = json.Unmarshal(raw, &value); entryHash(value) != entryHash(decodeEntry(raw)) || r.repo.Servers[name].EffectiveExposure() == "gateway" {
			return false
		}
	}
	return len(doc.Twice("mcpServers")) == 0
}

// tokenLeft names a file that still has the access token.
func (r *reconciler) tokenLeft(v, p string, text []byte, dir string) error {
	if left := TokenLeft(text, r.accessToken(), dir); left != "" {
		return r.action(v, p, "kept", left)
	}
	return nil
}

// TokenLeft says where the access token still is in a file without the entries of MCPScope: in one that comes a second
// time below it, or in what somebody made of an entry. Claude Code's own settings have the ones of other folders too, so
// there only the part for dir counts. It is "" for a file of a repository.
func TokenLeft(text []byte, token, dir string) string {
	if token == "" {
		return ""
	}
	say := func(line int) string {
		return fmt.Sprintf("line %d "+stillToken+". It stays, because the text around it can be yours. Delete the token there", line)
	}
	if dir != "" {
		doc, err := ParseJSON(text)
		if err != nil {
			doc, err = ParseJSON(scanner.StripJSONC(text))
		}
		if err != nil {
			return ""
		}
		for _, projects := range doc.members(doc.root().at) {
			if projects.key != "projects" || doc.src[projects.value] != '{' {
				continue
			}
			for _, m := range doc.members(projects.value) {
				if m.key != dir {
					continue
				}
				if before, _, there := bytes.Cut(doc.src[m.value:m.end], []byte(token)); there {
					return say(1 + bytes.Count(doc.src[:m.value], []byte("\n")) + bytes.Count(before, []byte("\n")))
				}
			}
		}
		return ""
	}
	before, _, there := bytes.Cut(text, []byte(token))
	if !there {
		return ""
	}
	return say(1 + bytes.Count(before, []byte("\n")))
}

const stillToken = "still has the access token of MCPScope"

// TokenStays reports whether this is the action of tokenLeft.
func (a Action) TokenStays() bool {
	return a.Status == "kept" && strings.Contains(a.Detail, stillToken)
}

// announce notes what a file is about to be. Without that, one that is written just before somebody kills the
// program looks like the file of another tool.
func (r *reconciler) announce(key string, next receipt, old []byte) error {
	rec := r.files[key]
	rec.Path, rec.Vendor, rec.Folder, rec.Next, rec.Was = next.Path, next.Vendor, next.Folder, &next, digest(old)
	r.files[key] = rec
	return r.save()
}

// settled returns the receipt that is right for a file. The announced one is, when the file is not as it was
// before the change, and has the text that was to come. Somebody can have edited it since then too, and then
// more of the new entries in it are enough.
func (rec receipt) settled(key string) receipt {
	if rec.Next == nil {
		return rec
	}
	if _, err := os.Stat(rec.folder(key)); err != nil { // nothing tells it as long as the folder is away
		return rec
	}
	path, _, _ := rec.split(key)
	text, _ := os.ReadFile(path)
	if digest(text) != rec.Was && (rec.Next.isOf(text) || len(rec.Next.fit(key)) > len(rec.fit(key))) {
		return *rec.Next
	}
	rec.Next, rec.Was = nil, ""
	return rec
}

func (r *reconciler) write(v, wt, p string, old, next []byte, mode os.FileMode, free bool) (status string, err error) {
	if r.CheckOnly || r.DryRun {
		r.texts[p] = next
	}
	switch {
	case r.CheckOnly:
		return "drift", nil
	case r.DryRun:
		return "would_update", nil
	case r.begins:
		r.fresh = append(r.fresh, newFile{p, next})
		return "updated", nil
	}
	ready := func() error { return r.ready(wt, p, old) }
	err = r.writing(Write{Agent: v, Path: p, Text: next, Mode: mode}, func() error {
		if next != nil {
			// The disk needs a hundredth of a second right after a checkout, and an agent can wait for a new file.
			// Nothing gets lost with such a file: when it is empty after a power failure, the next pass fills it. But
			// one that takes the place of a link or a plugin can have the servers that were there.
			own := r.files[p].Next != nil && len(r.files[p].Next.Passthrough) > 0
			return writeFile(p, next, mode, free, old != nil || r.unlinked || own, ready)
		}
		if err := ready(); err != nil {
			return err
		}
		return os.Remove(p)
	})
	switch {
	case err != nil:
		return "", FileError(p, err)
	case next == nil:
		return "removed", nil
	}
	return "updated", nil
}

// ready has the last word before a change. It checks Git's index and lock with stat calls first,
// then verifies the file bytes, and asks the caller last because a slow drive can hold up everything before that.
func (r *reconciler) ready(wt, p string, old []byte) error {
	if r.gitChanged(wt) {
		return ErrFileChanged
	}
	if r.Ready != nil {
		if err := r.Ready(); err != nil {
			return err
		}
	}
	if err := unchanged(p, old); err != nil {
		return err
	}
	return r.stopped()
}

// forgot reports whether a repository gets clean although nothing tells any more what MCPScope wrote for
// an agent: the receipts are gone.
func (r *reconciler) forgot(v string) bool {
	return r.noReceipts && r.clean && len(r.agents) == len(Agents) && slices.Contains(r.repo.Vendors, v)
}

// traced reports whether a text shows that MCPScope wrote into the file. A plain command does not.
func traced(v, path string, text []byte) bool { return marked(v, path, text) || ownText.Match(text) }

func tracesIn(dir string) bool {
	return slices.ContainsFunc(Agents, func(v string) bool {
		path := filepath.Join(dir, agentFiles[v][0])
		text, _ := os.ReadFile(path)
		return traced(v, path, text)
	})
}

// reportLink says what cleaning cannot take back: MCPScope put a file or a folder where a link was.
func (r *reconciler) reportLink(v, path, target string) error {
	if v == "codex" || v == "agy" {
		path = filepath.Dir(path)
	}
	if target = cmp.Or(target, r.Links[path]); !r.clean || target == "" {
		return nil
	}
	return r.action(v, path, "replaced_link", replacedLink(target))
}

func replacedLink(target string) string {
	return "MCPScope replaced a link to " + Tilde(target) + " here, and only a restore of that change brings it back"
}

// mode returns the permissions for a file. Only its owner may read it while the access token is in it,
// and after that it gets the old ones back.
func (r *reconciler) mode(rec receipt, text []byte) os.FileMode {
	if !r.clean || rec.Mode == 0 {
		return 0o600
	}
	token, _ := manifest.ReadLocalToken(r.StateDir, r.m.Broker.LocalTokenFile)
	if hasToken(text, token) {
		return 0o600
	}
	return os.FileMode(rec.Mode)
}

// removeEmpty removes folders, the innermost first, as long as they are empty.
func removeEmpty(dirs ...string) error {
	for _, dir := range dirs {
		err := os.Remove(dir)
		if errors.Is(err, syscall.ENOTEMPTY) || errors.Is(err, syscall.EEXIST) {
			return nil
		}
		if err != nil && !os.IsNotExist(err) {
			return err
		}
	}
	return nil
}

// LegacyFiles returns only recognized regular files, never traversing a
// symlinked directory. Unknown siblings are deliberately left in place.
func LegacyFiles(root string) (map[string]string, error) {
	base := filepath.Join(root, ".local", "mcpscope")
	result := map[string]string{}
	for _, name := range []string{"claude.mcp.json", "codex/config.toml", "agy/mcpscope-repo/plugin.json", "agy/mcpscope-repo/mcp_config.json"} {
		p := filepath.Join(base, name)
		real, err := filepath.EvalSymlinks(p)
		if os.IsNotExist(err) {
			continue
		}
		if err != nil {
			return nil, err
		}
		if real != p || IsGitTracked(root, filepath.Join(".local", "mcpscope", name)) {
			continue
		}
		raw, err := os.ReadFile(p)
		if err != nil {
			return nil, err
		}
		if name == "codex/config.toml" && marked("codex", p, raw) || name != "codex/config.toml" && marked("claude", p, raw) {
			result[p] = digest(raw)
		}
	}
	// A legacy passthrough has no marker of its own. Only remove a
	// verified subset of the generated Claude document linked by this repo.
	claude := filepath.Join(base, "claude.mcp.json")
	if result[claude] != "" {
		pt := filepath.Join(base, "claude.passthrough.json")
		target, _ := filepath.EvalSymlinks(filepath.Join(root, ".mcp.json"))
		if real, e := filepath.EvalSymlinks(pt); e == nil && real == pt && target == claude && !IsGitTracked(root, ".local/mcpscope/claude.passthrough.json") {
			var doc struct {
				Servers map[string]any `json:"mcpServers"`
			}
			var entries map[string]any
			raw, err := os.ReadFile(pt)
			if err != nil {
				return nil, err
			}
			src, err := os.ReadFile(claude)
			if err != nil {
				return nil, err
			}
			if json.Unmarshal(src, &doc) == nil && json.Unmarshal(raw, &entries) == nil && entries != nil {
				matches := true
				for id, v := range entries {
					if !bytes.Equal(encode(v), encode(doc.Servers[id])) {
						matches = false
						break
					}
				}
				if matches {
					result[pt] = digest(raw)
				}
			}
		}
	}
	// The old AGY config lacked a marker. Require the managed sibling
	// metadata, exact directory link and a valid MCP document.
	plugin := filepath.Join(base, "agy", agyPluginName)
	if result[filepath.Join(plugin, "plugin.json")] != "" {
		link := filepath.Join(root, pluginDir)
		fi, e := os.Lstat(link)
		target, _ := filepath.EvalSymlinks(link)
		cfg := filepath.Join(plugin, "mcp_config.json")
		if e == nil && fi.Mode()&os.ModeSymlink != 0 && target == plugin && !IsGitTracked(root, ".local/mcpscope/agy/mcpscope-repo/mcp_config.json") {
			if real, e := filepath.EvalSymlinks(cfg); e == nil && real == cfg {
				var doc map[string]map[string]any
				if data, e := os.ReadFile(cfg); e == nil && json.Unmarshal(data, &doc) == nil && len(doc) == 1 && doc["mcpServers"] != nil {
					result[cfg] = digest(data)
				}
			}
		}
	}
	return result, nil
}

// RemoveLegacy removes these files, unless somebody changed one of them or Git started tracking
// one since LegacyFiles found it.
func (o Options) RemoveLegacy(root string, files map[string]string) error {
	for _, p := range sortedKeys(files) {
		rel, relErr := filepath.Rel(root, p)
		first := true
		err := Again(func() error {
			var lock string
			if first {
				lock = gitrepo.Settled(root, time.Second)
			} else {
				lock = gitrepo.WaitLock(root, time.Second)
			}
			first = false
			if lock != "" {
				return fmt.Errorf("Git is changing this folder at the moment. If no Git command runs here, delete %s", lock)
			}
			watch := gitrepo.WatchIndex(root)
			if relErr == nil && IsGitTracked(root, filepath.ToSlash(rel)) {
				return nil
			}
			data, err := os.ReadFile(p)
			if errors.Is(err, os.ErrNotExist) {
				return nil
			}
			if err != nil {
				return err
			}
			if digest(data) != files[p] {
				return fmt.Errorf("legacy file changed: %s", p)
			}
			return o.writing(Write{Path: p}, func() error {
				if watch.Changed() {
					return ErrFileChanged
				}
				return os.Remove(p)
			})
		})
		if err != nil {
			return err
		}
	}
	base := filepath.Join(root, ".local", "mcpscope")
	for _, rel := range []string{"agy/mcpscope-repo", "agy", "codex", "."} {
		p := filepath.Join(base, rel)
		if real, err := filepath.EvalSymlinks(p); err != nil || real != p {
			continue
		}
		if info, err := os.Stat(p); err != nil || !info.IsDir() {
			continue
		}
		if err := os.Remove(p); err != nil && !errors.Is(err, syscall.ENOTEMPTY) {
			return err
		}
	}
	return nil
}
