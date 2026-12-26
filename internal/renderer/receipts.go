package renderer

import (
	"bytes"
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
)

// receipt says what MCPScope wrote into one file. Servers has a hash of each entry that is
// MCPScope's own; everything else in the file belongs to somebody else.
//
// Versions up to 0.3 wrote .mcp.json and the Antigravity config as a whole. Their receipts
// for these files have no Servers, and Passthrough lists the entries that are not
// MCPScope's. Passthrough and SHA are still written: an older service can run beside a newer
// command, and without them it would refuse the file or drop these entries.
type receipt struct {
	Path        string            `json:"path"`
	Vendor      string            `json:"vendor"`
	SHA         string            `json:"sha256"`
	Marker      string            `json:"managed_marker"`
	Preimage    string            `json:"preimage_sha256,omitempty"` // empty when MCPScope made the file
	Mode        uint32            `json:"mode,omitempty"`            // of the file before MCPScope wrote its access token into it
	Link        string            `json:"link,omitempty"`            // where a link led that the file, or its folder, replaced
	Passthrough map[string]any    `json:"passthrough,omitempty"`
	Servers     map[string]string `json:"server_hashes,omitempty"`
	ByEntry     bool              `json:"by_entry,omitempty"`      // Servers is complete, also when it is empty
	Made        int               `json:"made_objects,omitempty"`  // groups that MCPScope made around its entries
	Lines       []string          `json:"exclude_lines,omitempty"` // for .git/info/exclude
}

type reconciler struct {
	Options
	noReceipts bool   // nothing tells what MCPScope wrote for the repository
	emptied    string // the last file that lost everything, or would lose it

	m                 *manifest.Manifest
	slug, root, token string
	repo              manifest.RepoConfig
	codex             CodexServers // the settings of the person
	report            *Report
	files             map[string]receipt
	settings          *JSONDoc // Claude Code's own, as they were at first
	lock              string   // of a Git command that still changes the folder
	unlinked          bool     // an old link is gone, and the files in its place have to come
	way, effect       string   // see wayOut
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
	save := func() error {
		if r.CheckOnly || r.DryRun || errors.Is(r.stopped(), ErrGivenUp) {
			return nil
		}
		now, err := r.saveReceipts(path, old)
		if err == nil {
			old = now
		}
		return err
	}
	// Also after an error, because some files are written by then.
	defer func() { retErr = errors.Join(retErr, save()) }()
	r.noReceipts = old == nil
	agents := r.agents
	if agents == nil {
		agents = r.repo.Vendors
	}
	var legacy map[string]string
	if r.clean && r.root != "" && len(agents) == len(Agents) {
		// Now, because the links into the old folder tell which of its files are MCPScope's.
		if legacy, err = LegacyFiles(r.root); err != nil {
			return err
		}
	}
	folders := r.folders()
	r.noteOldLines(folders)
	if r.New != nil {
		r.beginAll(folders[1:], agents, save)
	}
	for i, dir := range slices.Concat(folders, r.rest(folders)) {
		if i == len(folders) {
			agents = nil // The rest only gets a look for the access token.
		}
		write := func() ([]Action, error) { return r.attachAll(dir, agents, save) }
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
	if !r.clean {
		return nil
	}
	if err := r.cleanRest(folders); err != nil || r.CheckOnly || r.DryRun || r.root == "" {
		return err // files that are not here now stay hidden from Git
	}
	if legacy != nil && !r.report.Refused { // a link that has to stay can lead to them
		if _, err := RemoveLegacy(r.root, legacy); err != nil {
			return err
		}
	}
	return r.unhide()
}

// beginAll gives the new worktrees their files, one agent after the other, so that no agent waits for a file
// that is not its own. Git gets its questions about the next folders in the meantime. The visit of each folder
// follows, and it tells what went wrong.
func (r *reconciler) beginAll(folders, agents []string, save func() error) {
	busy := func(dir string) bool { return gitrepo.Settled(dir, 0) != "" }
	for n, v := range slices.SortedStableFunc(slices.Values(agents), byPlaceIn(soonest)) {
		for i, dir := range folders {
			for _, next := range folders[i:min(i+4, len(folders))] {
				if !busy(next) {
					r.askGit(next)
				}
			}
			_, err := os.Stat(filepath.Join(dir, agentFiles[v][0]))
			if err != nil && (n == 0 || !busy(dir)) { // The first agent has waited for Git long enough.
				_, _ = r.attachAll(dir, []string{v}, save)
			}
		}
	}
}

// attachAll does the work in one folder, and returns what it did there. It saves the receipts
// after each change: somebody can kill the program, or a drive can stop to answer, and then a
// file that they do not name looks like the file of another tool.
func (r *reconciler) attachAll(dir string, agents []string, save func() error) ([]Action, error) {
	before := len(r.report.Actions)
	if !r.CheckOnly && !r.DryRun {
		r.lock = gitrepo.Settled(dir, time.Second)
	}
	var err error
	for _, v := range slices.SortedStableFunc(slices.Values(agents), byPlaceIn(soonest)) {
		r.unlinked = false
		err = r.stopped()
		if _, gone := os.Stat(dir); err != nil || errors.Is(gone, fs.ErrNotExist) {
			break // Somebody can remove a worktree at any moment, and it must not come back.
		}
		done := len(r.report.Actions)
		err = r.attach(dir, v)
		if slices.ContainsFunc(r.report.Actions[done:], Action.changed) {
			_ = save() // When this does not work, the last one tells it.
		}
		if err != nil {
			break
		}
	}
	if e := r.tellExposed(dir, before); err == nil {
		err = e
	}
	actions := r.report.Actions[before:]
	slices.SortStableFunc(actions, func(a, b Action) int { return byPlaceIn(agents)(a.Vendor, b.Vendor) })
	return actions, err
}

// soonest are the agents in the order in which they read their files in a new worktree. A Codex that
// runs already does it at once, and Claude Code has to start before that.
var soonest = []string{"codex", "claude", "opencode", "agy"}

func byPlaceIn(list []string) func(a, b string) int {
	return func(a, b string) int { return slices.Index(list, a) - slices.Index(list, b) }
}

// stopped asks the caller, except when an old link is gone already: the new file has the
// servers of the user that were behind it.
func (r *reconciler) stopped() error {
	if r.Stopped == nil || r.unlinked {
		return nil
	}
	return r.Stopped()
}

// saveReceipts makes a file of the receipts when old, which is what the file has, differs. It
// returns the new text of the file.
func (r *reconciler) saveReceipts(path string, old []byte) ([]byte, error) {
	if len(r.files) == 0 {
		if old == nil {
			return nil, nil
		}
		return nil, os.Remove(path)
	}
	data := encode(r.files)
	if bytes.Equal(old, data) {
		return old, nil
	}
	return data, atomicWriteFile(path, data, 0600)
}

// PutReceiptsBack restores what MCPScope knows about the files of a repository after a backup put
// them back. saved are the receipts of that time, back tells which files are in that state, and name
// is what the repository is called from now on. The lines that hid the files from Git come back too,
// because the files can hold the access token. Receipts for other folders are left out.
func PutReceiptsBack(m *manifest.Manifest, slug, name string, saved [][]byte, back func(path string) bool, opts Options) error {
	r := &reconciler{Options: opts, m: m, slug: slug, repo: m.Repos[slug]}
	path, old, err := r.loadReceipts()
	if err != nil {
		return err
	}
	maps.DeleteFunc(r.files, func(key string, rec receipt) bool { return rec.Vendor != "git" && back(key) })
	folders := Folders(m, slug)
	if dir, err := manifest.ExpandHome(r.repo.Path); err == nil && len(folders) == 0 {
		folders = []string{dir} // it is gone, and its files come back together with it
	}
	for _, text := range saved {
		var was map[string]receipt
		if err := json.Unmarshal(text, &was); err != nil {
			return fmt.Errorf("invalid receipt in the backup: %w", err)
		}
		for _, key := range sortedKeys(was) {
			rec := was[key]
			if rec.Vendor != "git" {
				if back(key) && slices.Contains(folders, rec.folder(key)) {
					r.files[key] = rec
				}
				continue
			}
			if !slices.ContainsFunc(folders, func(dir string) bool { p, _, _ := ExcludeFile(dir, "claude"); return p == key }) {
				continue
			}
			if _, err := AddExcludeLines(key, rec.Lines...); err != nil {
				return err
			}
			r.note(key, rec.Lines...)
		}
	}
	if name != slug {
		if err := os.Remove(path); err != nil && !os.IsNotExist(err) {
			return err
		}
		path, old = filepath.Join(manifest.ReceiptsDir(opts.StateDir), name+".json"), nil
	}
	_, err = r.saveReceipts(path, old)
	return err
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
	theyWrote := func(key string) bool { // when both know a file, the receipt of the last one fits better
		rec, known := theirs.files[key]
		return known && rec.fit(key) >= ours.files[key].fit(key)
	}
	for key, rec := range theirs.files {
		if rec.Vendor == "git" { // a line that went away since then does not come back
			rec.Lines = linesIn(key, rec.Lines)
			theirs.files[key] = rec
		}
	}
	return PutReceiptsBack(m, slug, slug, [][]byte{encode(theirs.files)}, theyWrote, opts)
}

// fit counts the entries that are in the file as the receipt says.
func (rec receipt) fit(key string) (n int) {
	path, dir, settings := strings.Cut(key, "#")
	text, _ := os.ReadFile(path) // without the file nothing fits
	now := map[string]string{}
	if rec.Vendor == "codex" {
		if doc, err := parseCodex(string(text)); err == nil {
			now = doc.serverHashes(nil)
		}
	} else if doc, err := ParseJSON(text); err == nil {
		object := []string{"mcpServers"}
		if settings {
			object = []string{"projects", dir, "mcpServers"}
		} else if rec.Vendor == "opencode" {
			object = []string{"mcp", "servers"}
		}
		_, entries, _ := doc.Entries(object...)
		for name, raw := range entries {
			now[name] = entryHash(decodeEntry(raw))
		}
	}
	for name, hash := range rec.Servers {
		if now[name] == hash {
			n++
		}
	}
	return n
}

// Folders returns the folders whose config files MCPScope keeps for a connected repository: its
// own folder and the linked worktrees that have no entry of their own.
func Folders(m *manifest.Manifest, slug string) []string {
	root, err := manifest.ExpandHome(m.Repos[slug].Path)
	if err != nil {
		return nil
	}
	if root, err = filepath.EvalSymlinks(root); err != nil {
		return nil // the folder is gone
	}
	return (&reconciler{m: m, slug: slug, repo: m.Repos[slug], root: root}).folders()
}

// folders returns the folders that hold the config files of the repository. Only its main
// folder answers for the linked worktrees: a worktree that is connected on its own changes
// nothing outside itself. Such a worktree belongs to its own entry alone. One that somebody still makes
// is not among them.
func (r *reconciler) folders() []string {
	if r.root == "" { // the folder is gone
		return nil
	}
	folders := []string{r.root}
	if place, err := gitrepo.Locate(r.root); err != nil || place.Main != r.root || r.repo.Worktrees == "none" {
		return folders
	}
	common, _ := gitrepo.CommonDir(r.root)
	for _, wt := range gitrepo.Worktrees(common) {
		if r.New != nil && !slices.Contains(r.New, wt.Folder) || wt.Folder == "" || wt.BeingMade() {
			continue // The service writes there as soon as it is complete.
		}
		dir, err := filepath.EvalSymlinks(wt.Folder)
		if _, linked := gitrepo.CommonDir(dir); err == nil && linked && dir != r.root && r.ownEntry(dir) == "" {
			folders = append(folders, dir)
		}
	}
	slices.Sort(folders[1:])
	return folders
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

// SameFolder reports whether two paths lead to the same folder. Their text can differ, because of
// links and because most Mac disks ignore upper and lower case in names.
func SameFolder(a, b string) bool {
	if filepath.Clean(a) == filepath.Clean(b) {
		return true
	}
	x, errA := os.Stat(a)
	y, errB := os.Stat(b)
	return errA == nil && errB == nil && os.SameFile(x, y)
}

// cleanRest takes MCPScope's entries out of the places that only the receipts still know,
// such as Claude Code's settings for a worktree that is gone.
func (r *reconciler) cleanRest(done []string) error {
	var away, told []string
	if r.root != "" {
		away = awayWorktrees(r.root)
	}
	for _, key := range slices.Sorted(maps.Keys(r.files)) {
		rec, open := r.files[key]
		dir := rec.folder(key)
		if !open || dir == "" || !slices.Contains(r.agents, rec.Vendor) || slices.Contains(done, dir) {
			continue
		}
		if _, err := os.Stat(dir); err != nil && !strings.Contains(key, "#") && (r.root == "" || slices.Contains(away, dir)) {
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
		if other := r.ownEntry(dir); other != "" {
			if !r.leadsHere(key) { // that entry wrote the file since then
				delete(r.files, key)
				continue
			}
			r.report.Actions = append(r.report.Actions, Action{
				Repo: r.slug, Vendor: rec.Vendor, Path: rec.Path, Status: "kept",
				Detail: "its folder is connected as " + other + ", so the entries of MCPScope stay in it", Repair: "mcpscope remove-repo " + other + " --clean",
			})
			continue
		}
		if err := r.attach(dir, rec.Vendor); err != nil {
			return err
		}
	}
	return nil
}

// leadsHere reports whether a file sends its agent to MCPScope for this repository.
func (r *reconciler) leadsHere(key string) bool {
	path, dir, settings := strings.Cut(key, "#")
	text, _ := os.ReadFile(path)
	if settings { // only the entries for one folder count
		doc, err := ParseJSON(text)
		if err != nil {
			return false
		}
		_, entries, _ := doc.Entries("projects", dir, "mcpServers")
		text = encode(entries)
	}
	slug := regexp.QuoteMeta(r.slug)
	return regexp.MustCompile(`/mcp/r/` + slug + `/|"--repo",\s*"` + slug + `"`).Match(text)
}

// folder returns the folder of the repository or worktree that a receipt belongs to.
func (rec receipt) folder(key string) string {
	if _, dir, ok := strings.Cut(key, "#"); ok { // Claude Code's own settings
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
	if json.Unmarshal(raw, &doc) != nil {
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
			rec.Preimage = ""
		} else if rec.SHA == "" && !marked(v, p, old) {
			rec.Preimage, rec.Mode = digest(old), uint32(modeOf(p, 0))
		}
	}
	status := "unchanged"
	if force || !bytes.Equal(old, next) || (old == nil) != (next == nil) {
		err := r.stopped()
		if err == nil && old == nil && r.files[key].SHA != "" && r.Missing != nil {
			err = r.Missing()
		}
		if err != nil {
			return err
		}
		if status, err = r.write(p, old, next, r.mode(rec, next)); err != nil {
			return err
		}
	}
	if len(next) == 0 {
		r.emptied = p
	}
	if r.clean {
		delete(r.files, key)
	} else {
		rec.Path = p
		rec.Vendor = v
		rec.SHA = digest(next)
		r.files[key] = rec
	}
	if status == "unchanged" && note == "" && r.clean {
		return nil
	}
	return r.action(v, p, status, note)
}

func (r *reconciler) write(p string, old, next []byte, mode os.FileMode) (status string, err error) {
	if r.CheckOnly || r.DryRun {
		r.texts[p] = next
	}
	switch {
	case r.CheckOnly:
		return "drift", nil
	case r.DryRun:
		return "would_update", nil
	case next != nil:
		// The disk needs a hundredth of a second right after a checkout, and an agent can wait for a new file.
		// Nothing gets lost with such a file: when it is empty after a power failure, the next pass fills it.
		return "updated", writeFile(p, next, mode, old != nil, func() error { return r.ready(p, old) })
	}
	if err = r.ready(p, old); err == nil {
		err = os.Remove(p)
	}
	if err != nil {
		return "", FileError(p, err)
	}
	return "removed", nil
}

// ready has the last word before a change. It asks the caller last, because a drive that does not
// answer can hold up everything before that.
func (r *reconciler) ready(p string, old []byte) error {
	if err := unchanged(p, old); err != nil {
		return err
	}
	return r.stopped()
}

// forgot reports whether a repository gets clean although nothing tells any more what MCPScope wrote for
// an agent: the folder with the receipts is gone. Then an entry that is just as MCPScope writes it counts
// as its own.
func (r *reconciler) forgot(v string) bool {
	return r.noReceipts && r.clean && len(r.agents) == len(Agents) && slices.Contains(r.repo.Vendors, v)
}

// reportLink says what cleaning cannot take back: MCPScope put a file or a folder where a link was.
func (r *reconciler) reportLink(v, path, target string) error {
	if !r.clean || target == "" {
		return nil
	}
	if v == "codex" || v == "agy" {
		path = filepath.Dir(path)
	}
	return r.action(v, path, "replaced_link", "MCPScope replaced a link to "+Tilde(target)+" here, and only a restore of that change brings it back")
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

func RemoveLegacy(root string, files map[string]string) ([]string, error) {
	var removed []string
	for p, sum := range files {
		data, err := os.ReadFile(p)
		if err != nil {
			return removed, err
		}
		if digest(data) != sum {
			return removed, fmt.Errorf("legacy file changed: %s", p)
		}
		if err := os.Remove(p); err != nil {
			return removed, err
		}
		removed = append(removed, p)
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
			return removed, err
		}
	}
	return removed, nil
}
