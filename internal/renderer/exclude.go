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
// depend on whether they are there already.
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
	cmd := gitrepo.Command(dir, "-c", "core.excludesFile="+lines.Name(), "check-ignore", "--no-index", "--verbose", "--non-matching", "-z", "--stdin")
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
// other one belongs to the owner.
func (r *reconciler) hide(wt, v string) error {
	if !r.EnsureExclude {
		return nil
	}
	path, line, err := ExcludeFile(wt, v)
	if err != nil {
		return err
	}
	hidden := len(linesIn(path, []string{line})) > 0
	r.expose(filepath.Join(wt, agentFiles[v][0]), hidden)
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

// expose notes a file of the owner that Git sees until now: see lost. All folders of a repository share the
// lines, so the first one that is missing is the last moment to ask Git about all of them.
func (r *reconciler) expose(path string, hidden bool) {
	if !hidden && r.seenNow == nil {
		r.seenNow, r.exposed = []string{}, map[string]bool{}
		for _, dir := range Folders(r.m, r.slug) { // also those that the caller leaves out: see Options.New
			var own []string
			for _, v := range Agents {
				rec := r.files[filepath.Join(dir, agentFiles[v][0])]
				made := rec.SHA != "" && rec.Preimage == "" && len(rec.Passthrough) == 0 // by MCPScope, and nothing else is in it
				if fi, err := os.Lstat(filepath.Join(dir, agentFiles[v][0])); err == nil && fi.Mode().IsRegular() && !made {
					own = append(own, agentFiles[v][0])
				}
			}
			if len(own) == 0 {
				continue
			}
			seen, _ := gitrepo.Untracked(dir, own...)
			for _, rel := range own {
				if slices.Contains(seen, rel) {
					r.seenNow = append(r.seenNow, filepath.Join(dir, rel))
				}
			}
		}
	}
	if slices.Contains(r.seenNow, path) {
		r.exposed[path] = true
	}
}

func exposedNote(paths []string) string {
	files, these, them := []string{}, "that file", "it"
	for _, path := range paths {
		files = append(files, Tilde(path))
	}
	if len(files) > 1 {
		these, them = "these files", "them"
	}
	return fmt.Sprintf("from now on Git can replace or delete %s without a question, because MCPScope hides %s from it. Your servers in %s would go into a backup", inWords(files), these, them)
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
func realFile(path string) string {
	if real, err := filepath.EvalSymlinks(path); err == nil {
		return real
	}
	return path
}

// EditExclude gives an exclude file the text that edit makes of it. Git and its owner write there too.
func (o Options) EditExclude(path string, edit func(text string) string) error {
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
		left, err := r.DropExcludeLines(&rest, path, r.root, gone)
		if err != nil {
			return err
		}
		// A line that stays for a file keeps its record too, so that a later clean can take it back.
		rec.Lines = slices.DeleteFunc(rec.Lines, func(line string) bool { return slices.Contains(gone, line) && !slices.Contains(left, line) })
		if r.files[path] = rec; len(rec.Lines) == 0 && last {
			delete(r.files, path) // else it still says that the other lines are the owner's
		}
	}
	return nil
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
	find := finder(away)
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

// DropExcludeLines removes lines of MCPScope from an exclude file, which the main folder of a
// repository shares with all its worktrees. A line stays when one of these folders is connected and
// needs it. It also stays when it hides a file with entries of MCPScope: a disconnect can leave such
// a file, and the access token is in it. left are the lines that stay only for that. root is one of
// the folders, because Git does not list the one of a submodule. TempLine stays as long as another line does.
func (o Options) DropExcludeLines(m *manifest.Manifest, path, root string, lines []string) (left []string, err error) {
	if text, err := readFile(path); text == nil || err != nil || len(lines) == 0 {
		return nil, err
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
	folders, away := append(LinkedWorktrees(filepath.Dir(filepath.Dir(path))), root), awayLines(root, o.StateDir)
	for _, line := range lines {
		if !needed[line] && (slices.Contains(away, line) || slices.ContainsFunc(folders, func(dir string) bool { return hides(dir, line, token) })) {
			left = append(left, line)
		}
	}
	needed[TempLine] = len(needed)+len(left) > 0 || slices.ContainsFunc(folders, func(dir string) bool { return len(tempsIn(writtenIn(dir)...)) > 0 })
	return left, o.EditExclude(path, func(text string) string {
		return WithoutLines(text, slices.DeleteFunc(slices.Clone(lines), func(line string) bool { return needed[line] || slices.Contains(left, line) }))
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
