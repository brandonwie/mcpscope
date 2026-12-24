package renderer

import (
	"maps"
	"os"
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
	common, _ := gitrepo.CommonDir(place.Top)
	below, err := filepath.Rel(place.Top, dir)
	if err != nil {
		return "", "", err
	}
	// Lines count from the root of the worktree, and an old entry can be a folder below it.
	return filepath.Join(common, "info", "exclude"), "/" + filepath.ToSlash(filepath.Join(below, hiddenFiles[agent])), nil
}

// hide keeps the config of an agent out of Git and remembers the line that it added.
func (r *reconciler) hide(wt, v string) error {
	if !r.EnsureExclude || r.DryRun || r.CheckOnly {
		return nil
	}
	path, line, err := ExcludeFile(wt, v)
	if err != nil {
		return err
	}
	added, err := addExcludeLines(path, line)
	if len(added) == 0 || err != nil {
		return err
	}
	rec := r.files[path]
	rec.Path, rec.Vendor, rec.Marker = path, "git", "exclude"
	rec.Lines = append(rec.Lines, line)
	r.files[path] = rec
	return nil
}

// addExcludeLines appends the lines that an exclude file does not have yet, and returns them.
func addExcludeLines(path string, lines ...string) (added []string, err error) {
	old, err := readFile(path)
	if err != nil {
		return nil, err
	}
	text := string(old)
	if text != "" && !strings.HasSuffix(text, "\n") {
		text += "\n"
	}
	for _, line := range lines {
		if !slices.ContainsFunc(strings.Split(text, "\n"), func(l string) bool { return strings.TrimSpace(l) == line }) {
			text += line + "\n"
			added = append(added, line)
		}
	}
	if len(added) == 0 {
		return nil, nil
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return nil, err
	}
	return added, atomicWriteFile(path, []byte(text), 0o644)
}

// unhide takes back the lines that hide added for the agents that were cleaned.
func (r *reconciler) unhide() error {
	others := &manifest.Manifest{Repos: maps.Clone(r.m.Repos)}
	delete(others.Repos, r.slug)
	for _, path := range sortedKeys(r.files) {
		rec := r.files[path]
		if rec.Vendor != "git" {
			continue
		}
		cleaned := func(line string) bool {
			return slices.ContainsFunc(r.agents, func(v string) bool { return strings.HasSuffix(line, "/"+hiddenFiles[v]) })
		}
		var gone, left []string
		for _, line := range rec.Lines {
			if cleaned(line) {
				gone = append(gone, line)
			} else {
				left = append(left, line)
			}
		}
		if err := DropExcludeLines(others, path, gone); err != nil {
			return err
		}
		rec.Lines = left
		if r.files[path] = rec; len(left) == 0 {
			delete(r.files, path)
		}
	}
	return nil
}

// DropExcludeLines removes whole lines from an exclude file, except those that a repository in
// the manifest needs: a worktree that is connected on its own shares the file with its main
// folder. The rest stays as it is.
func DropExcludeLines(m *manifest.Manifest, path string, lines []string) error {
	old, err := readFile(path)
	if old == nil || err != nil || len(lines) == 0 {
		return err
	}
	needed := map[string]bool{}
	for _, repo := range m.Repos {
		dir, err := manifest.ExpandHome(repo.Path)
		if err != nil {
			continue
		}
		for _, v := range repo.Vendors {
			if p, line, err := ExcludeFile(dir, v); err == nil && p == path {
				needed[line] = true
			}
		}
	}
	kept := strings.Builder{}
	for _, line := range strings.SplitAfter(string(old), "\n") {
		if text := strings.TrimSpace(line); needed[text] || !slices.Contains(lines, text) {
			kept.WriteString(line)
		}
	}
	if kept.Len() == len(old) {
		return nil
	}
	return atomicWriteFile(path, []byte(kept.String()), 0o644)
}
