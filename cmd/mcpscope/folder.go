package main

import (
	"errors"
	"flag"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"

	"github.com/brandonwie/mcpscope/internal/gitrepo"
	"github.com/brandonwie/mcpscope/internal/manifest"
	"github.com/brandonwie/mcpscope/internal/renderer"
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
	return "", notConnected(m, dir, orName)
}

// notConnected says how to go on from a folder that no connected repository holds. Only a Git
// repository can be connected, and the home folder is no project. So these get no advice for that.
func notConnected(m *manifest.Manifest, dir, orName string) error {
	goOn := ""
	if orName != "" {
		goOn = ". Go to a connected repository, or " + orName
		orName = ", or " + orName
	}
	at, err := locate(dir)
	home, _ := os.UserHomeDir()
	bare, _ := renderer.BareRepository(m, dir)
	switch {
	case err != nil && bare != "":
		return fmt.Errorf("%s is %s%s", tilde(dir), bare, orName)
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

// checkHome refuses a folder that is in Git only because the home folder is. To connect the home
// folder instead would be wrong advice.
func checkHome(dir string) error {
	if _, err := gitrepo.Locate(dir); err != nil {
		return nil // the package below says what is wrong
	}
	if _, err := locate(dir); !errors.Is(err, gitrepo.ErrNotGit) || gitrepo.Bare(dir) != "" || renderer.LostRepository(dir) != "" {
		return nil
	}
	return fmt.Errorf("%s is not a Git repository, only your home folder is. Run `git init` in %s first", tilde(dir), filepath.Base(dir))
}

// allAgents are the agents that MCPScope writes config files for.
var allAgents = []string{"claude", "codex", "agy", "opencode"}

func vendorsFlag(fs *flag.FlagSet) *string {
	return fs.String("vendors", "", "`agents` to write config files for: "+join(allAgents)+" (default: all, or those that a connected repository has)")
}

// agentsOf returns the agents of a --vendors flag, or none.
func agentsOf(flag string) ([]string, error) {
	agents, err := agentList(flag)
	if err != nil {
		return nil, err
	}
	for _, agent := range agents {
		if !slices.Contains(allAgents, agent) {
			return nil, usagef("--vendors does not know %q. It takes: %s", agent, join(allAgents))
		}
	}
	slices.Sort(agents)
	return slices.Compact(agents), nil
}

// chosenAgents returns the agents of a --vendors flag. Without one, a connected repository keeps
// its agents, and a new one gets all.
func chosenAgents(flag string, current []string) ([]string, error) {
	agents, err := agentsOf(flag)
	if err != nil || len(agents) > 0 {
		return agents, err
	}
	if len(current) == 0 {
		current = allAgents
	}
	return slices.Sorted(slices.Values(current)), nil
}
