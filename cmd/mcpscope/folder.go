package main

import (
	"errors"
	"flag"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"github.com/brandonwie/mcpscope/internal/gitrepo"
	"github.com/brandonwie/mcpscope/internal/manifest"
	"github.com/brandonwie/mcpscope/internal/migrate"
	"github.com/brandonwie/mcpscope/internal/reporef"
)

func unknownRepo(m *manifest.Manifest, slug string) error {
	slugs := slices.Sorted(maps.Keys(m.Repos))
	if len(slugs) == 0 {
		return errors.New("no repository is connected yet. Connect one with: mcpscope adopt <folder>")
	}
	if near := didYouMean(slug, slugs); near != "" {
		return fmt.Errorf("no connected repository is named %q%s", slug, near)
	}
	return fmt.Errorf("no connected repository is named %q (connected: %s)", slug, join(slugs))
}

func repoFlag(fs *flag.FlagSet, usage string) *string {
	return fs.String("repo", "", usage+" `repo`, by name or path (default: the one around the current folder)")
}

// findRepo returns the name of the repository that ref names, by name or path. An empty ref
// means the repository around the current folder.
func findRepo(m *manifest.Manifest, ref string) (string, error) {
	if _, ok := m.Repos[ref]; ok {
		return ref, nil
	}
	here, err := os.Getwd()
	if err != nil {
		return "", err
	}
	slug, err := reporef.Resolve(m, ref, here)
	switch {
	case err == nil:
		return slug, nil
	case !errors.Is(err, reporef.ErrNotManaged):
		return "", unknownRepo(m, ref)
	}
	dir, orName := here, ""
	if ref != "" {
		if dir, err = repoFolder(ref); err != nil {
			return "", err
		}
	} else if len(m.Repos) > 0 {
		orName = fmt.Sprintf("name one with --repo (connected: %s)", join(slices.Sorted(maps.Keys(m.Repos))))
	}
	return "", notConnected(dir, orName)
}

// notConnected says how to go on from a folder that no connected repository holds. Only a Git
// repository can be connected, and the home folder is no project. So these get no advice for that.
func notConnected(dir, orName string) error {
	goOn := ""
	if orName != "" {
		goOn = ". Go to a connected repository, or " + orName
		orName = ", or " + orName
	}
	at, err := locate(dir)
	home, _ := os.UserHomeDir()
	switch {
	case err != nil:
		return fmt.Errorf("%s is not in a Git repository%s", tilde(dir), goOn)
	case sameFolder(at.Main, home):
		return fmt.Errorf("%s is %w%s", tilde(dir), reporef.ErrNotManaged, goOn)
	}
	return fmt.Errorf("%s is %w. Connect it with: mcpscope adopt %s%s", tilde(dir), reporef.ErrNotManaged, shellPath(at.Main), orName)
}

// locate is gitrepo.Locate, but a home folder that is in Git does not count for the folders in
// it. It keeps somebody's settings there and is not the repository of their projects.
func locate(dir string) (gitrepo.Place, error) {
	at, err := gitrepo.Locate(dir)
	if home, homeErr := os.UserHomeDir(); err == nil && homeErr == nil && at.Top != dir && sameFolder(at.Top, home) {
		return at, gitrepo.ErrNotGit
	}
	return at, err
}

// sameFolder compares the folders and not their names, which can differ in links and, on a Mac, in
// the letter case.
func sameFolder(a, b string) bool {
	one, errA := os.Stat(a)
	other, errB := os.Stat(b)
	return errA == nil && errB == nil && os.SameFile(one, other)
}

// repoFolder returns the real path of a folder that a person named.
func repoFolder(arg string) (string, error) {
	dir, err := manifest.ExpandHome(arg)
	if err != nil {
		return "", err
	}
	if dir, err = filepath.Abs(dir); err != nil {
		return "", err
	}
	if real, err := filepath.EvalSymlinks(dir); err == nil {
		dir = real
	}
	if fi, err := os.Stat(dir); err != nil || !fi.IsDir() {
		return "", fmt.Errorf("%s is not a folder that MCPScope can read", tilde(dir))
	}
	return dir, nil
}

// connectedAt returns the name of the repository that is connected at dir, or "".
func connectedAt(m *manifest.Manifest, dir string) string {
	for _, slug := range slices.Sorted(maps.Keys(m.Repos)) {
		if path, err := manifest.ExpandHome(m.Repos[slug].Path); err == nil && sameFolder(path, dir) {
			return slug
		}
	}
	return ""
}

// folder is a folder that a person wants to connect.
type folder struct {
	path  string
	name  string // in MCPScope: its own one, or the one that it gets
	known bool   // it is connected
	main  string // for a linked worktree without an entry of its own: the folder to connect instead
	taken string // the folder that has the name which this one would get otherwise
}

// checkFolder tells whether a folder can be connected and under which name. MCPScope writes its
// files into the main folder of a repository and into all worktrees, so it takes only whole
// repositories. Read only, it writes nothing, and the folder does not have to be in Git.
func checkFolder(m *manifest.Manifest, dir, name string, readOnly bool) (folder, error) {
	f := folder{path: dir, name: connectedAt(m, dir)}
	f.known = f.name != ""
	at, err := locate(dir)
	switch {
	case errors.Is(err, gitrepo.ErrNotGit) && !readOnly:
		return f, fmt.Errorf("%s is not a Git repository. MCPScope needs Git to keep its access token out of your commits. Run `git init` there first, or connect it read only with: mcpscope adopt %s --shadow", tilde(dir), shellPath(dir))
	case err != nil && !errors.Is(err, gitrepo.ErrNotGit):
		return f, err
	case err == nil && at.Top != dir:
		return f, fmt.Errorf("%s is only a part of the repository %s. Connect the whole repository with: mcpscope adopt %s", tilde(dir), tilde(at.Main), shellPath(at.Main))
	case err == nil && at.Linked() && !f.known:
		f.main = at.Main
	}
	return f, f.chooseName(m, strings.TrimSpace(name))
}

// chooseName keeps the name of a connected folder. A new one gets the name of the folder, or the
// next free one like it, because two folders can have the same name.
func (f *folder) chooseName(m *manifest.Manifest, wanted string) error {
	if wanted != "" {
		wanted = slugFromPath(wanted)
	}
	switch other, taken := m.Repos[wanted]; {
	case f.known && (wanted == "" || strings.EqualFold(wanted, f.name)):
		return nil
	case f.known:
		return fmt.Errorf("%s is already connected as %s. To give it another name, disconnect it first with: mcpscope remove-repo %s", tilde(f.path), f.name, f.name)
	case taken:
		return fmt.Errorf("the name %s belongs to %s. Choose another one with --slug", wanted, tilde(other.Path))
	case wanted != "":
		f.name = wanted
		return nil
	}
	base := slugFromPath(f.path)
	f.name = base
	for n := 2; ; n++ {
		other, taken := m.Repos[f.name]
		if !taken {
			return nil
		}
		if f.taken == "" {
			f.taken = other.Path
		}
		suffix := fmt.Sprintf("-%d", n)
		f.name = base[:min(len(base), 64-len(suffix))] + suffix
	}
}

// worktreeError says what is better than a linked worktree with an entry of its own.
func (f folder) worktreeError(m *manifest.Manifest) error {
	name, better := filepath.Base(f.path), fmt.Sprintf("Connect %s instead, and MCPScope keeps all its worktrees up to date: mcpscope adopt %s", tilde(f.main), shellPath(f.main))
	if keeper := connectedAt(m, f.main); keeper != "" {
		better = fmt.Sprintf("It belongs to %s, and MCPScope already keeps its config files up to date", keeper)
	}
	return fmt.Errorf("%s is a linked worktree. %s. To connect only this worktree, with its own switches, add --confirm worktree", name, better)
}

// addRisk puts what worktreeError asks for into the report of a dry run.
func (f folder) addRisk(rep *migrate.AdoptReport) {
	if f.main != "" && !slices.ContainsFunc(rep.Risks, func(r migrate.Risk) bool { return r.Code == "worktree" }) {
		rep.Risks = append(rep.Risks, migrate.Risk{Code: "worktree", Message: fmt.Sprintf("This is a linked worktree of %s, and it would get its own switches.", tilde(f.main))})
	}
}

// printName tells a person about a name that they did not expect.
func (f folder) printName() {
	if f.taken != "" {
		say("  its name is %s, because %s has the other one. Choose another name with --slug\n", f.name, tilde(f.taken))
	}
}

var nonSlugRe = regexp.MustCompile(`[^a-zA-Z0-9._-]+`)

func slugFromPath(p string) string {
	slug := strings.Trim(nonSlugRe.ReplaceAllString(filepath.Base(filepath.Clean(p)), "-"), "-._")
	if slug == "" {
		return "repo"
	}
	return strings.ToLower(slug[:min(len(slug), 64)])
}

// allAgents are the agents that MCPScope writes config files for.
var allAgents = []string{"claude", "codex", "agy", "opencode"}

func vendorsFlag(fs *flag.FlagSet) *string {
	return fs.String("vendors", "", "`agents` to write config files for: "+join(allAgents)+" (default: all, or those that a connected repository has)")
}

// chosenAgents returns the agents of a --vendors flag. Without one, a connected repository keeps
// its agents, and a new one gets all.
func chosenAgents(flag string, current []string) ([]string, error) {
	agents := splitList(flag)
	for _, agent := range agents {
		if !slices.Contains(allAgents, agent) {
			return nil, usagef("--vendors does not know %q. It takes: %s", agent, join(allAgents))
		}
	}
	if len(agents) == 0 {
		agents = slices.Clone(current)
	}
	if len(agents) == 0 {
		agents = slices.Clone(allAgents)
	}
	slices.Sort(agents)
	return slices.Compact(agents), nil
}
