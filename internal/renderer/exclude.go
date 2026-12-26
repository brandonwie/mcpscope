package renderer

import (
	"bytes"
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"iter"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"

	"github.com/brandonwie/mcpscope/internal/gitrepo"
	"github.com/brandonwie/mcpscope/internal/manifest"
	"github.com/brandonwie/mcpscope/internal/scanner"
)

// hiddenFiles lists what Git must not see for each agent, because it holds the access token.
var hiddenFiles = map[string]string{
	"claude":   ".mcp.json",
	"codex":    ".codex/config.toml",
	"agy":      pluginDir,
	"opencode": filepath.ToSlash(OpenCodeConfigRel),
}

// ExcludeFile returns the file with the exclude lines that only this computer has, for a
// folder in Git, and the line that hides the config of an agent there. All worktrees of a
// repository share the file.
func ExcludeFile(dir, agent string) (path, line string, err error) {
	place, err := gitrepo.Locate(dir)
	if err != nil {
		return "", "", err
	}
	below, err := place.Below(dir)
	if err != nil {
		return "", "", err
	}
	// Lines count from the root of the worktree, and an old entry can be a folder below it.
	return filepath.Join(place.Common, "info", "exclude"), "/" + filepath.ToSlash(filepath.Join(asPattern.Replace(below), hiddenFiles[agent])), nil
}

// Git takes these signs in a line for a pattern.
var (
	asPattern   = strings.NewReplacer(`\`, `\\`, `*`, `\*`, `?`, `\?`, `[`, `\[`)
	fromPattern = strings.NewReplacer(`\\`, `\`, `\*`, `*`, `\?`, `?`, `\[`, `[`)
)

// commonDir returns the Git folder that a folder shares with all worktrees of its repository, or "".
func commonDir(dir string) string {
	if dir == "" {
		return ""
	}
	place, _ := gitrepo.Locate(dir)
	return place.Common
}

// seenByGit tells which config files Git would see although hide has added their lines, and why. unhidden are those that
// nothing in the repository hides now. The keys are agents. A rule in a .gitignore file that begins with ! takes a file in again, and such rules
// count more than .git/info/exclude. The lines there also do not reach into another repository, such as
// a submodule. Git gets the lines here as rules that count less than all others, so the answer does not
// depend on whether they are there already. Where MCPScope adds no lines, only the rules that are there count: see
// LeadsOut.
func seenByGit(dir string) (why map[string]string, unhidden map[string]bool, err error) {
	lines, err := os.CreateTemp("", "mcpscope-*.exclude")
	if err != nil {
		return nil, nil, err
	}
	defer os.Remove(lines.Name())
	why, unhidden = map[string]string{}, map[string]bool{}
	asked := map[string]string{} // our name for one that the disk has
	var paths []string
	var files, rules strings.Builder
	fmt.Fprintln(&rules, TempLine)
	for _, v := range Agents {
		fmt.Fprintf(&rules, "**/%s\n", hiddenFiles[v])
		switch link, repo := above(dir, agentFiles[v][0]); {
		case link: // Git gives no answer there
		case repo != "":
			why[v] = repo + " is a Git repository of its own"
		default:
			paths = append(paths, agentFiles[v][0], hiddenFiles[v], tempBeside(v))
		}
	}
	for i, name := range gitrepo.OnDisk(dir, paths...) {
		asked[name] = paths[i]
		files.WriteString(name + "\x00")
	}
	_, err = lines.WriteString(rules.String())
	if err := errors.Join(err, lines.Close()); err != nil { // the disk is full, for example
		return nil, nil, err
	}
	ask := []string{"-c", "core.excludesFile=" + lines.Name(), "check-ignore", "--no-index", "--verbose", "--non-matching", "-z", "--stdin"}
	exclude, outside := "", ""
	if common := commonDir(dir); common != "" {
		exclude = filepath.Join(common, "info", "exclude")
		outside = LeadsOut(exclude)
	}
	if outside != "" {
		ask = ask[2:]
	}
	cmd := gitrepo.Command(dir, ask...)
	cmd.Stdin = strings.NewReader(files.String())
	out, err := cmd.Output()
	var exit *exec.ExitError
	if errors.As(err, &exit) && exit.ExitCode() != 1 { // 1 means that Git sees all of them
		if inside, err := gitrepo.Command(dir, "rev-parse", "--is-inside-work-tree").Output(); err == nil && strings.TrimSpace(string(inside)) == "false" {
			return why, unhidden, nil // the folder of a bare repository, where Git has no files
		}
		return nil, nil, errors.New(strings.Join(strings.Fields(string(exit.Stderr)), " "))
	} else if exit == nil && err != nil {
		return nil, nil, err
	}
	shows, onlyHere := map[string]string{}, map[string]bool{} // the rule that shows a path, and whether only the lines here hide it
	for answer := strings.Split(string(out), "\x00"); len(answer) >= 4; answer = answer[4:] {
		file, line, rule, name := answer[0], answer[1], answer[2], answer[3]
		switch path := asked[name]; {
		case strings.HasPrefix(rule, "!"):
			shows[path] = fmt.Sprintf("%s has the rule %s in line %s", Tilde(file), rule, line)
		case rule == "" && outside != "":
			shows[path] = outsideReason(exclude, outside)
		case rule == "" && name != path:
			shows[path] = "its name here is " + name + ", and Git tells upper and lower case apart"
		case rule == "":
			shows[path] = "a rule in .gitignore shows its folder"
		default:
			onlyHere[path] = file == lines.Name()
		}
	}
	for _, v := range Agents {
		unhidden[v] = onlyHere[agentFiles[v][0]]
		if shown := cmp.Or(shows[agentFiles[v][0]], shows[tempBeside(v)]); shown != "" {
			why[v] = cmp.Or(shows[hiddenFiles[v]], shown) // a rule for the folder of the plugin shows the files in it
		}
	}
	return why, unhidden, nil
}

// tempBeside returns a name that a file of an agent can have before its own one.
func tempBeside(v string) string {
	return filepath.ToSlash(filepath.Join(filepath.Dir(agentFiles[v][0]), ".mcpscope-1.tmp"))
}

// above looks at the folders between dir and a file: whether one of them is a link, and which one is a
// Git repository of its own.
func above(dir, file string) (link bool, repo string) {
	for up := filepath.Dir(file); up != "."; up = filepath.Dir(up) {
		if fi, err := os.Lstat(filepath.Join(dir, up)); err == nil && fi.Mode()&os.ModeSymlink != 0 {
			return true, ""
		}
		if _, err := os.Lstat(filepath.Join(dir, up, ".git")); err == nil {
			repo = up
		}
	}
	return false, repo
}

// Exposes says why Git would see the access token when a file with this text is the config of an agent
// in a folder, or why nobody knows that. It is "" without the token, or when Git would not see it.
func Exposes(dir, agent string, text []byte) string {
	if !ownText.Match(text) {
		return ""
	}
	why, _, err := seenByGit(dir)
	if err != nil {
		return "Git gives no answer (" + err.Error() + ")"
	}
	return why[agent]
}

// hide keeps the config of an agent out of Git. It remembers the line when it was not there: every
// other one belongs to the owner. When a rule hides the file already, and the line would hide one of
// the owner in another worktree, that line does not come: see hidesOther.
func (r *reconciler) hide(wt, v string) error {
	if !r.EnsureExclude {
		return nil
	}
	path, line, err := ExcludeFile(wt, v)
	if err != nil || LeadsOut(path) != "" { // then the lines of a person hide it
		return err
	}
	hidden := len(linesIn(path, []string{line})) > 0
	if !hidden {
		if git := r.askGit(wt); r.hidesOther(wt, v) != "" {
			git.open.Wait()
			hidden = !git.unhidden[v]
		}
		if hidden {
			line = TempLine // the rule can be for the name of the file alone
		} else {
			r.expose(v)
		}
	}
	if r.DryRun || r.CheckOnly {
		return nil
	}
	if err := r.stopped(); err != nil {
		return err
	}
	if hidden {
		r.note(path)
	} else {
		r.note(path, line) // before it is there, because somebody can kill the program right after that
		err = r.noted()
	}
	if err == nil {
		err = r.AddExcludeLines(path, line)
	}
	return err
}

// ownFile is a file of the owner that Git sees until the line for an agent hides it: see lost.
type ownFile struct {
	agent, path string
	kept        bool // the receipts know the servers in it
	elsewhere   bool // in a worktree where nobody connected the agent
}

// ownFiles finds these files. All worktrees of a repository share the lines, so it looks at all of them. The first
// line that is missing is the last moment for that.
func (r *reconciler) ownFiles() []ownFile {
	if r.seenNow != nil {
		return r.seenNow
	}
	r.seenNow, r.exposed = []ownFile{}, map[string]bool{}
	folders := Folders(r.m, r.slug) // also those that the caller leaves out: see Options.New
	place, err := gitrepo.Locate(r.root)
	way, errWay := place.Below(r.root) // an old entry can be a folder below a worktree
	if own := finder(folders); err == nil && errWay == nil {
		for _, wt := range append(gitrepo.Worktrees(place.Common), gitrepo.Worktree{Folder: place.Main}) {
			dir := filepath.Join(wt.Folder, way)
			if wt.Folder != "" && own(dir) == "" && SameFolder(commonDir(wt.Folder), place.Common) && !wt.BeingMade() {
				folders = append(folders, dir)
			}
		}
	}
	keep := map[string]func(dir string) string{}
	for slug := range r.m.Repos {
		keep[slug] = finder(Folders(r.m, slug))
	}
	for _, dir := range folders {
		there := slices.DeleteFunc(slices.Collect(maps.Values(hiddenFiles)), func(file string) bool {
			_, err := os.Lstat(filepath.Join(dir, file))
			return err != nil
		})
		if len(there) == 0 {
			continue // as nearly always
		}
		seen, _ := gitrepo.Untracked(dir, there...)
		for _, v := range Agents {
			keeps := func(slug string) bool { return slices.Contains(r.m.Repos[slug].Vendors, v) && keep[slug](dir) != "" }
			kept := slices.ContainsFunc(sortedKeys(keep), keeps)
			for _, file := range seen {
				f := ownFile{agent: v, path: filepath.Join(dir, file), kept: kept && file == agentFiles[v][0], elsewhere: !kept}
				if strings.HasPrefix(file+"/", hiddenFiles[v]+"/") && r.isOwn(f) {
					r.seenNow = append(r.seenNow, f)
				}
			}
		}
	}
	return r.seenNow
}

// isOwn reports whether such a file has something of the owner. When only its text can tell that, the access token in it
// counts more. The report about a link in the place of a config file says itself what goes away.
func (r *reconciler) isOwn(f ownFile) bool {
	if rec := r.files[f.path]; rec.SHA != "" {
		return rec.Preimage != "" || len(rec.Passthrough) > 0
	}
	fi, err := os.Lstat(f.path)
	if err != nil || !fi.Mode().IsRegular() && !f.elsewhere {
		return false
	}
	text, _ := os.ReadFile(f.path)
	if !traced(f.agent, f.path, text) {
		return true
	}
	// A marker belongs to the file, not to every entry the owner added later.
	if f.agent == "claude" || f.agent == "opencode" {
		doc, err := ParseJSON(text)
		if err != nil {
			return true
		}
		group := "mcpServers"
		if f.agent == "opencode" {
			group = "mcp"
		}
		for _, member := range doc.members(doc.root().at) {
			if member.key != "_comment" && member.key != "$schema" && member.key != group {
				return true
			}
		}
	}
	entries, err := scanner.Entries(f.agent, text)
	if err != nil {
		return true
	}
	for _, entry := range entries {
		if !leadsHere(entry) {
			return true
		}
	}
	return false
}

// hidesOther names a file of the owner that Git would not see any more either when it gets the line for an agent in a
// folder. Then it could replace or delete that file without a question, in a worktree where nobody connected the agent.
// It is "" when there is none, or when the line is there already.
func (r *reconciler) hidesOther(wt, v string) string {
	path, line, err := ExcludeFile(wt, v)
	if err != nil || len(linesIn(path, []string{line})) > 0 {
		return ""
	}
	for _, f := range r.ownFiles() {
		if f.agent == v && f.elsewhere {
			return f.path
		}
	}
	return ""
}

// otherReason says why MCPScope does not write its access token into the config of an agent then. An access token that
// is in the file already counts more.
func (r *reconciler) otherReason(wt, v string) string {
	git, other := r.askGit(wt), r.hidesOther(wt, v)
	if git.open.Wait(); other == "" || !git.unhidden[v] || r.hasInside(filepath.Join(wt, agentFiles[v][0]), r.accessToken()) {
		return ""
	}
	return "MCPScope cannot hide this file from Git without hiding your " + Tilde(other) + " too, and then Git could replace or delete that one without a question"
}

// LinesFor returns those of some lines for a folder of a repository that hide no file of the owner in another worktree.
func LinesFor(m *manifest.Manifest, slug, dir string, lines []string) []string {
	why := HidesOther(m, slug)
	return slices.DeleteFunc(slices.Clone(lines), func(line string) bool {
		return slices.ContainsFunc(Agents, func(v string) bool {
			_, its, err := ExcludeFile(dir, v)
			return err == nil && its == line && why(dir, v) != ""
		})
	})
}

// WatchOwn looks which files of the owner Git sees now in the worktrees of a repository. After a change, the function that
// it returns says which of them Git can replace from then on, as the report of a Render does, or "".
func WatchOwn(m *manifest.Manifest, slug string, opts Options) (note func() string) {
	r := lookAt(m, slug, opts)
	_, _, _ = r.loadReceipts() // when nobody can read them, the change says so
	r.ownFiles()
	return func() string {
		_, _, _ = r.loadReceipts()
		for _, f := range r.seenNow {
			seen, err := gitrepo.Untracked(filepath.Dir(f.path), filepath.Base(f.path))
			r.exposed[f.path] = err == nil && len(seen) == 0 && r.isOwn(f)
		}
		return r.exposedNote()
	}
}

// expose notes that Git does not see the files behind the line for an agent any more.
func (r *reconciler) expose(v string) {
	for _, f := range r.ownFiles() {
		if f.agent == v {
			r.exposed[f.path] = true
		}
	}
}

// exposedNote says it, or "" when there is no such file.
func (r *reconciler) exposedNote() string {
	var files, saved []string
	for _, f := range r.seenNow {
		if r.exposed[f.path] {
			files = append(files, Tilde(f.path))
		}
		if r.exposed[f.path] && f.kept {
			saved = append(saved, Tilde(f.path))
		}
	}
	if len(files) == 0 {
		return ""
	}
	these, them := "that file", "it"
	if len(files) > 1 {
		these, them = "these files", "them"
	}
	note := fmt.Sprintf("from now on Git can replace or delete %s without a question, because MCPScope hides %s from it", inWords(files), these)
	switch len(saved) {
	case 0:
	case len(files):
		note += ". Your servers in " + them + " would go into a backup"
	default:
		note += ". Your servers in " + inWords(saved) + " would go into a backup"
	}
	return note
}

// note remembers lines of MCPScope in an exclude file.
func (r *reconciler) note(path string, lines ...string) {
	rec := r.files[path]
	rec.Path, rec.Vendor, rec.Marker = path, "git", "exclude"
	for _, line := range lines {
		if !slices.Contains(rec.Lines, line) {
			rec.Lines = append(rec.Lines, line)
		}
	}
	slices.Sort(rec.Lines) // The text is the same, whichever agent came first.
	r.files[path] = rec
}

// noteOldLines finds the lines of MCPScope that this repository does not remember. Another entry can have
// noted them, such as the one of a worktree. Version 0.3 noted none, and the receipts can be gone: then
// there was one for each file that MCPScope wrote. It forgets those that are gone: one that comes later is the owner's.
// The same is true for all of them without TempLine, because then somebody wrote the whole file.
func (r *reconciler) noteOldLines(folders []string) {
	if len(folders) == 0 {
		return
	}
	path, _, err := ExcludeFile(folders[0], "claude") // all of them share it
	if err != nil {
		return // without Git there is no such file
	}
	exclude, _ := os.ReadFile(path)
	if rec, known := r.files[path]; known {
		if rec.Lines = linesIn(path, rec.Lines); !hasLine(string(exclude), TempLine) {
			rec.Lines = nil
		}
		r.files[path] = rec
		return
	}
	var there, wrote []string // the lines in it, and those of the files that MCPScope wrote
	for _, dir := range folders {
		for _, v := range Agents {
			_, line, err := ExcludeFile(dir, v)
			if err != nil || !hasLine(string(exclude), line) {
				continue
			}
			file := filepath.Join(dir, agentFiles[v][0])
			if text, _ := os.ReadFile(file); r.files[file].SHA != "" || traced(v, file, text) || r.forgot(v) && tracesIn(dir) {
				wrote = append(wrote, line)
			}
			there = append(there, line)
		}
	}
	if len(there) == 0 {
		return // most repositories have none, so that nothing has to read the receipts of all others
	}
	if others, noted := NotedLines(r.StateDir, path); noted {
		wrote = slices.DeleteFunc(there, func(line string) bool { return !slices.Contains(others, line) })
	}
	if len(wrote) > 0 {
		r.note(path, wrote...)
	}
}

// NotedLines returns the lines of MCPScope that the receipts of all repositories note for an exclude file, and whether any
// receipt is about it.
func NotedLines(stateDir, path string) (lines []string, noted bool) {
	for key, rec := range everyReceipt(stateDir) {
		if SameFolder(key, path) {
			noted, lines = true, append(lines, rec.Lines...)
		}
	}
	return lines, noted
}

// followLines gives the lines of MCPScope the path that their file has now. Somebody can have moved the main folder with
// it, and then the worktrees that stayed tell where it is. Under the same name there can be files of another repository
// too: see foreign. Its main folder, or its own lines, tell that nobody moved it.
func (r *reconciler) followLines() {
	for _, key := range sortedKeys(r.files) {
		rec := r.files[key]
		if _, err := os.Stat(rec.gitFolder(key)); rec.Vendor != "git" || err == nil {
			continue
		}
		for _, file := range sortedKeys(r.files) {
			dir := r.files[file].folder(file)
			common := commonDir(dir)
			exclude := filepath.Join(common, "info", "exclude")
			if _, another := r.files[exclude]; common != "" && common != filepath.Join(dir, ".git") && !another {
				delete(r.files, key)
				r.note(exclude, rec.Lines...)
				break
			}
		}
	}
}

// linesIn returns those of the lines that a file has.
func linesIn(path string, lines []string) []string {
	text, _ := os.ReadFile(path)
	return slices.DeleteFunc(slices.Clone(lines), func(line string) bool { return !hasLine(string(text), line) })
}

func hasLine(text, line string) bool {
	return slices.ContainsFunc(strings.Split(text, "\n"), func(l string) bool { return ExcludeRule(l) == line })
}

// ExcludeRule returns a line of an exclude file as Git reads it. Only blanks at its end do not count: with one at the
// begin, or with a tab, it is a rule for another file.
func ExcludeRule(line string) string {
	return strings.TrimRight(strings.TrimSuffix(strings.TrimSuffix(line, "\n"), "\r"), " ")
}

// realFile returns the file that a link leads to, so that a write does not replace the link.
// If the target file does not exist yet behind a symlink, resolve its parent folder so Git checks
// still inspect the destination repository.
func realFile(path string) string {
	if real, err := filepath.EvalSymlinks(path); err == nil {
		return real
	}
	if link, err := os.Readlink(path); err == nil {
		if !filepath.IsAbs(link) {
			link = filepath.Join(filepath.Dir(path), link)
		}
		if dir, err := filepath.EvalSymlinks(filepath.Dir(link)); err == nil {
			return filepath.Join(dir, filepath.Base(link))
		}
		return filepath.Clean(link)
	}
	return path
}

// EditExclude gives an exclude file the text that edit makes of it. Git and its owner write there too. One outside of
// the Git folder stays as it is.
func (o Options) EditExclude(path string, edit func(text string) string) error {
	if LeadsOut(path) != "" {
		return nil
	}
	path = realFile(path)
	return Again(func() error {
		old, err := readFile(path)
		if err != nil {
			return err
		}
		next, mode := []byte(edit(string(old))), modeOf(path, 0o644)
		if bytes.Equal(old, next) {
			return nil
		}
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			return err
		}
		return o.ReplaceFile(path, old, next, mode)
	})
}

// AddExcludeLines appends the lines that an exclude file does not have yet. TempLine comes before the first of them.
func (o Options) AddExcludeLines(path string, lines ...string) error {
	if len(lines) == 0 {
		return nil
	}
	return o.EditExclude(path, func(text string) string { return WithLines(text, append([]string{TempLine}, lines...)...) })
}

// WithLines returns a text with some lines behind it, as far as it does not have them.
func WithLines(text string, lines ...string) string {
	for _, line := range lines {
		if hasLine(text, line) {
			continue
		}
		if text != "" && !strings.HasSuffix(text, "\n") {
			text += "\n"
		}
		text += line + "\n"
	}
	return text
}

// unhide takes back the lines that hide added for the agents that were cleaned.
func (r *reconciler) unhide() error {
	if path, _, err := ExcludeFile(r.root, "claude"); err == nil {
		r.note(path) // the lines of the agents can all be the owner's, but TempLine is not
	}
	last := true // no config file of the repository is left on record
	for key, rec := range r.files {
		last = last && (rec.Vendor == "git" || r.foreign(key, rec))
	}
	rest, repo := *r.m, r.repo
	repo.Vendors = slices.DeleteFunc(slices.Clone(repo.Vendors), func(v string) bool { return slices.Contains(r.agents, v) })
	rest.Repos = maps.Clone(r.m.Repos)
	rest.Repos[r.slug] = repo
	for _, path := range sortedKeys(r.files) {
		rec := r.files[path]
		if rec.Vendor != "git" || r.foreign(path, rec) {
			continue
		}
		gone := []string{TempLine}
		for _, line := range rec.Lines {
			if slices.ContainsFunc(r.agents, func(v string) bool { return strings.HasSuffix(line, "/"+hiddenFiles[v]) }) {
				gone = append(gone, line)
			}
		}
		left, removable, err := r.dropExcludeLines(&rest, path, r.root, gone)
		if err != nil {
			return err
		}
		if outside := LeadsOut(path); outside != "" {
			if stay := linesIn(path, removable); len(stay) > 0 {
				_ = r.action("all", path, "kept", "it leads out of the Git folder to "+Tilde(outside)+", and MCPScope does not change that file. You can take out these lines of MCPScope yourself: "+inWords(stay))
			}
		}
		// A line that stays for a file keeps its record too, so that a later clean can take it back.
		rec.Lines = slices.DeleteFunc(rec.Lines, func(line string) bool { return slices.Contains(gone, line) && !slices.Contains(left, line) })
		if r.files[path] = rec; len(rec.Lines) == 0 && last {
			delete(r.files, path) // else it still says that the other lines are the owner's
		}
	}
	return nil
}

// tellHidden names the files of the owner in the cleaned folders that Git does not see even now: another folder of the
// repository is connected and needs the line. When they hold servers of the owner, a copy goes into a backup ahead, as
// after a disconnect that leaves the files.
func (r *reconciler) tellHidden(folders []string) error {
	var files []string
	var hidden []LostFile
	for _, dir := range folders {
		for _, v := range r.agents {
			exclude, line, err := ExcludeFile(dir, v)
			file := ConfigFile(dir, v)
			if err != nil || len(linesIn(exclude, []string{line})) == 0 || !r.isOwn(ownFile{agent: v, path: file, kept: true}) {
				continue
			}
			if lines, _ := NotedLines(r.StateDir, exclude); slices.Contains(lines, line) { // else the owner hides it himself
				files = append(files, Tilde(file))
				rec := r.files[file]
				rec.Vendor = v
				if own, ok := rec.own(file); ok && len(own) > 0 {
					hidden = append(hidden, rec.lostFile(file, own))
				}
			}
		}
	}
	if len(files) == 0 {
		return nil
	}
	note := fmt.Sprintf("Git still ignores %s, because the lines for another connected folder of this repository count here too. So it can replace or delete %s without a question",
		inWords(files), itOrThem(files))
	if !r.DryRun && !r.CheckOnly && len(hidden) > 0 && KeepAhead != nil {
		if err := r.stopped(); err != nil {
			return err
		}
		id, err := KeepAhead(r.StateDir, r.slug, folders[0], hidden)
		if err != nil {
			return err
		}
		note += ". A backup has a copy. When they are gone, bring them back with: mcpscope restore " + id
	}
	return r.action("all", folders[0], "hidden", note)
}

// awayWorktrees returns the folders of linked worktrees that Git knows and that are not there now:
// somebody renamed them, or their disk is not connected. common is the Git folder that they share.
func awayWorktrees(common string) (folders []string) {
	if common == "" {
		return nil
	}
	for _, wt := range gitrepo.Worktrees(common) {
		if _, err := os.Stat(wt.Folder); err != nil && wt.Folder != "" {
			folders = append(folders, wt.Folder)
		}
	}
	return folders
}

// awayLines returns the lines that hide files in worktrees that are not there now. Only the receipts
// know these files.
func awayLines(root, stateDir string) (lines []string) {
	away := awayWorktrees(commonDir(root))
	if len(away) == 0 {
		return nil
	}
	find := comesBack(away)
	for key, rec := range everyReceipt(stateDir) {
		if _, _, settings := rec.split(key); !settings && find(rec.folder(key)) != "" {
			lines = append(lines, "/"+hiddenFiles[rec.Vendor])
		}
	}
	return lines
}

// everyReceipt goes through the receipts of all repositories, also of those that are not connected any
// more and whose files stayed.
func everyReceipt(stateDir string) iter.Seq2[string, receipt] {
	return func(yield func(string, receipt) bool) {
		dir := manifest.ReceiptsDir(stateDir)
		names, _ := os.ReadDir(dir)
		for _, name := range names {
			raw, _ := os.ReadFile(filepath.Join(dir, name.Name()))
			var r reconciler
			_ = json.Unmarshal(raw, &r.files) // what nobody can read has no answer
			r.followLines()
			for key, rec := range r.files {
				if !yield(key, rec) {
					return
				}
			}
		}
	}
}

// notedElsewhere reports whether a receipt of any repository has just this entry of a file. In version 0.3 a worktree with
// an entry of its own also wrote into the main folder, and turned off there what it did not have itself.
func notedElsewhere(stateDir, path, server, hash string) bool {
	for key, rec := range everyReceipt(stateDir) {
		if key == path && rec.Servers[server] == hash {
			return true
		}
	}
	return false
}

// DropExcludeLines removes lines of MCPScope from an exclude file, which the main folder of a
// repository shares with all its worktrees. A line stays when one of these folders is connected and
// needs it. It also stays when it hides a file with entries of MCPScope: a disconnect can leave such
// a file, and the access token is in it. left are the lines that stay only for that. root is one of
// the folders, because Git does not note the one of a submodule. TempLine stays as long as another line does.
func (o Options) DropExcludeLines(m *manifest.Manifest, path, root string, lines []string) (left []string, err error) {
	left, _, err = o.dropExcludeLines(m, path, root, lines)
	return left, err
}

func (o Options) dropExcludeLines(m *manifest.Manifest, path, root string, lines []string) (left, removable []string, err error) {
	if text, err := readFile(path); text == nil || err != nil || len(lines) == 0 {
		return nil, nil, err
	}
	needed := map[string]bool{}
	for _, repo := range m.Repos {
		dir, err := manifest.ExpandHome(repo.Path)
		if err != nil {
			continue
		}
		for _, v := range repo.Vendors {
			p, line, err := ExcludeFile(dir, v)
			if err != nil || !SameFolder(p, path) {
				continue
			}
			if _, shared := SharedInGit(dir, v); shared == "" { // else MCPScope does not write it
				needed[line] = true
			}
		}
	}
	token, _ := manifest.ReadLocalToken(o.StateDir, m.Broker.LocalTokenFile) // without one, no file has it
	common, away := filepath.Dir(filepath.Dir(path)), awayLines(root, o.StateDir)
	folders := []string{root, strings.TrimSuffix(common, "/.git")}
	for _, wt := range gitrepo.Worktrees(common) { // Git itself lists none of them when it cannot read one
		folders = append(folders, wt.Folder)
	}
	for key, rec := range everyReceipt(o.StateDir) { // and Git's own file about one can be empty
		if SameFolder(rec.gitFolder(key), common) {
			folders = append(folders, rec.folder(key))
		}
	}
	slices.Sort(folders)
	folders = slices.DeleteFunc(slices.Compact(folders), func(dir string) bool { return dir == "" })
	for _, line := range lines {
		if !needed[line] && (slices.Contains(away, line) || slices.ContainsFunc(folders, func(dir string) bool { return hides(dir, line, token) })) {
			left = append(left, line)
		}
	}
	needed[TempLine] = len(needed)+len(left) > 0 || slices.ContainsFunc(folders, NeedsTempLine)
	for _, line := range lines {
		if !needed[line] && !slices.Contains(left, line) {
			removable = append(removable, line)
		}
	}
	return left, removable, o.EditExclude(path, func(text string) string {
		return WithoutLines(text, removable)
	})
}

// WithoutLines returns a text without some of its lines. MCPScope adds each of them only once, so a second one is the
// owner's. It stays as all others do, in their order.
func WithoutLines(text string, lines []string) string {
	gone := map[string]bool{}
	for _, line := range lines {
		gone[line] = true
	}
	kept := strings.Builder{}
	for _, line := range strings.SplitAfter(text, "\n") {
		if rule := ExcludeRule(line); gone[rule] {
			gone[rule] = false
		} else {
			kept.WriteString(line)
		}
	}
	return kept.String()
}

// hides reports whether there is a file behind an exclude line that has entries of MCPScope or its
// access token. The token can also be in an entry that the owner of the file changed.
func hides(dir, line, token string) bool {
	for _, v := range Agents {
		below, ok := strings.CutSuffix(line, hiddenFiles[v])
		if !ok {
			continue
		}
		raw, err := os.ReadFile(filepath.Join(dir, fromPattern.Replace(below), agentFiles[v][0]))
		if errors.Is(err, os.ErrPermission) || hasToken(raw, token) {
			return true
		}
	}
	return false
}

func hasToken(text []byte, token string) bool {
	return ownText.Match(text) || token != "" && bytes.Contains(text, []byte(token))
}
