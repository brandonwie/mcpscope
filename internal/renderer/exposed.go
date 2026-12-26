package renderer

import (
	"bytes"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/brandonwie/mcpscope/internal/gitrepo"
	"github.com/brandonwie/mcpscope/internal/manifest"
)

// exposure says how Git sees a config file with the access token in it.
type exposure struct {
	added     []string // the files that somebody added to Git
	unwatched bool     // somebody told Git not to look at the changes in them
	committed bool     // the last commit has them
	rule      string   // that shows the file, see seenByGit
}

func (e exposure) reason() string {
	if len(e.added) > 0 {
		return "Git tracks this file with the access token of MCPScope in it, so MCPScope does not change it"
	}
	return "Git sees this file with the access token of MCPScope in it, because " + e.rule
}

// exposures finds the config files in a folder in which Git sees the access token. MCPScope writes no such file, but
// version 0.3 did when a rule in .gitignore shows it, and it left the files of an agent that went. And anybody can
// add a file to Git. The keys are agents, also those that the repository does not have.
func (r *reconciler) exposures(wt string) map[string]exposure {
	token := r.accessToken()
	found := map[string]exposure{}
	for _, v := range Agents {
		if !r.hasInside(filepath.Join(wt, agentFiles[v][0]), token) {
			continue
		}
		git := r.askGit(wt)
		git.open.Wait()
		e := exposure{rule: git.seen[v]}
		if slices.Contains(git.shared, agentFiles[v][0]) && !e.inIndex(wt, v, git.shared, token) {
			continue
		}
		if e.rule != "" || len(e.added) > 0 {
			found[v] = e
		}
	}
	return found
}

// accessToken is the one that is in the config files. It is "" when there is none yet.
func (r *reconciler) accessToken() string {
	token, _ := manifest.ReadLocalToken(r.StateDir, r.m.Broker.LocalTokenFile)
	return token
}

// hasInside looks into a file as it is after this pass, also when the pass writes nothing. It does not look behind a
// link: Git sees only where that leads.
func (o Options) hasInside(path, token string) bool {
	text, planned := o.texts[path]
	if fi, err := os.Lstat(path); !planned && err == nil && fi.Mode().IsRegular() {
		text, _ = os.ReadFile(path)
	}
	return token != "" && bytes.Contains(text, []byte(token))
}

// inIndex looks at the files of an agent that somebody added to Git. It returns false when no commit can take the
// token along: a person can tell Git not to look at the changes in a file, with git update-index --skip-worktree or
// --assume-unchanged, and Git has the file without the token.
func (e *exposure) inIndex(wt, v string, shared []string, token string) bool {
	ask := func(args ...string) string {
		out, _ := gitrepo.Command(wt, args...).Output()
		return string(out)
	}
	file := agentFiles[v][0]
	// The flag is S for the first of these options and a small letter for the second one.
	flag, _, _ := strings.Cut(ask("ls-files", "-v", "--", file), " ")
	if e.unwatched = flag == "S" || flag != strings.ToUpper(flag); e.unwatched && !strings.Contains(ask("cat-file", "blob", ":./"+file), token) {
		return false
	}
	e.committed = ask("cat-file", "-t", "HEAD:./"+file) != ""
	for _, file := range shared {
		if strings.HasPrefix(file+"/", hiddenFiles[v]+"/") {
			e.added = append(e.added, ShellPath(file))
		}
	}
	return true
}

// tellExposed names these files in the report. first is where the actions for the folder begin.
func (r *reconciler) tellExposed(wt string, first int) error {
	if r.clean || r.lock != "" || r.trial {
		return nil
	}
	found := r.exposures(wt)
	if r.agents != nil {
		maps.DeleteFunc(found, func(v string, _ exposure) bool { return !slices.Contains(r.agents, v) })
	}
	if len(found) == 0 {
		return r.hideAgain(wt, first)
	}
	if r.way == "" {
		r.way, r.effect = r.wayOut()
	}
	inFolder := func(a Action) bool {
		return strings.HasPrefix(a.Path, wt+"/") && (a.Vendor != "claude" || a.Path == filepath.Join(wt, ".mcp.json"))
	}
	// Below, the sentence about Git names the same file with the reason and the way out.
	r.report.Actions = append(r.report.Actions[:first], slices.DeleteFunc(r.report.Actions[first:], func(a Action) bool {
		_, ok := found[a.Vendor]
		return ok && a.TokenStays() && inFolder(a)
	})...)
	actions := r.report.Actions[first:]
	for i, a := range actions {
		e, ok := found[a.Vendor]
		if ok = ok && inFolder(a); ok && a.refused() || a.Status == "refused_tracked" { // the settings of Claude Code are another file
			if a.Repair, a.Effect, a.Exposed = r.way, r.effect, ok; ok {
				if a.Detail = e.reason(); a.Status == "refused_drift" {
					a.Detail = sentence(a.Detail, actions[i].Detail)
				}
				delete(found, a.Vendor)
			}
			actions[i] = a
		}
	}
	for _, v := range sortedKeys(found) { // MCPScope does not need these files, or their servers could not move
		r.report.Actions = append(r.report.Actions, Action{Repo: r.slug, Vendor: v, Path: filepath.Join(wt, hiddenFiles[v]),
			Status: "unchanged", Detail: found[v].reason(), Repair: r.way, Effect: r.effect, Exposed: true})
	}
	return r.hideAgain(wt, first)
}

// toldExposed reports whether tellExposed says more about a file with the access token. It does so for a repository that
// stays connected.
func (r *reconciler) toldExposed(v, key string) bool {
	_, seen := r.exposures(receipt{Vendor: v}.folder(key))[v]
	return seen && r.agents == nil
}

// hideAgain brings back a line of MCPScope in .git/info/exclude that is gone while the file still has the access
// token. Somebody can empty the file with the lines, and a new `git init` makes another one. Git tells it, because a
// line can also look like ours and hide something else. A check only says so.
func (r *reconciler) hideAgain(wt string, first int) error {
	if exclude, _, err := ExcludeFile(wt, "claude"); err != nil || LeadsOut(exclude) != "" {
		return nil
	}
	git, token := r.askGit(wt), r.accessToken()
	git.open.Wait()
	for _, v := range Agents {
		path := filepath.Join(wt, agentFiles[v][0])
		if !git.unhidden[v] || git.shares(v) || !(Options{}).hasInside(path, token) { // on the disk, not after this pass
			continue
		}
		if !r.CheckOnly && !r.DryRun {
			if err := r.hide(wt, v); err != nil {
				return err
			}
			continue
		}
		exclude, _, _ := ExcludeFile(wt, v)
		a := Action{Repo: r.slug, Vendor: v, Path: path, Status: "would_update", Exposed: true, Repair: "mcpscope render --repo " + r.slug,
			Detail: "Git sees this file with the access token of MCPScope in it, because no line in " + Tilde(exclude) + " hides it"}
		if r.CheckOnly {
			a.Status, r.report.Drifted = "drift", true
		}
		actions := r.report.Actions[first:]
		switch i := slices.IndexFunc(actions, func(a Action) bool { return a.Path == path }); {
		case ignored(wt, agentFiles[v][0]) || i >= 0 && actions[i].refused():
		case i >= 0:
			actions[i] = a
		default:
			r.report.Actions = append(r.report.Actions, a)
		}
	}
	return nil
}

// ignored reports whether Git leaves a file out as things are now. The person can have a rule of their own for it.
func ignored(wt, file string) bool {
	return gitrepo.Command(wt, append([]string{"check-ignore", "-q", "--"}, gitrepo.OnDisk(wt, file)...)...).Run() == nil
}

// rest returns the folders that only the receipts know and that belong to no repository of the manifest now.
// Version 0.3 wrote its files into the main folder and every worktree, also when only one of them was connected.
func (r *reconciler) rest(folders []string) (dirs []string) {
	if r.clean || r.agents != nil || r.New != nil {
		return nil
	}
	find := finder(folders)
	for _, key := range sortedKeys(r.files) {
		dir := r.files[key].folder(key)
		if _, err := os.Stat(key); err == nil && dir != "" && find(dir) == "" && !slices.Contains(dirs, dir) {
			dirs = append(dirs, dir)
		}
	}
	if len(dirs) == 0 {
		return nil // as nearly always
	}
	for slug := range r.m.Repos {
		if slug != r.slug {
			others := finder(Folders(r.m, slug))
			dirs = slices.DeleteFunc(dirs, func(dir string) bool { return others(dir) != "" })
		}
	}
	return dirs
}

// lookOnly looks for the access token in a folder that gets no files: see rest.
func (r *reconciler) lookOnly(dir string) ([]Action, error) {
	r.settle(dir)
	before := len(r.report.Actions)
	err := r.tellExposed(dir, before)
	return r.report.Actions[before:], err
}

// ExposedNotes names each config file of a repository in which Git sees the access token of MCPScope right now.
// A disconnect without --clean leaves the files in place, so without this nobody warns before the next commit.
func ExposedNotes(m *manifest.Manifest, slug string, opts Options) (notes []string) {
	r := lookAt(m, slug, opts)
	token := r.accessToken()
	if token == "" {
		return nil
	}
	for _, wt := range r.folders() {
		found := r.exposures(wt)
		for _, v := range sortedKeys(found) {
			path := filepath.Join(wt, agentFiles[v][0])
			if shared := r.sharedToken(v, wt); shared != "" {
				notes = append(notes, Tilde(path)+": "+shared+".")
				continue
			}
			notes = append(notes, Tilde(path)+": "+found[v].reason()+", so the entries of MCPScope stay in it. Take them out before the next commit.")
		}
		git := r.askGit(wt)
		git.open.Wait()
		for _, v := range Agents {
			if _, told := found[v]; told || !git.unhidden[v] || git.shares(v) {
				continue
			}
			path := filepath.Join(wt, agentFiles[v][0])
			if (Options{}).hasInside(path, token) {
				exclude, _, _ := ExcludeFile(wt, v)
				notes = append(notes, Tilde(path)+": Git sees this file with the access token of MCPScope in it, because no line in "+Tilde(exclude)+" hides it. Take the entries of MCPScope out before the next commit.")
			}
		}
	}
	return notes
}
