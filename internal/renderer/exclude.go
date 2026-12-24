package renderer

import (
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
	old, err := readFile(path)
	if err != nil {
		return err
	}
	if slices.ContainsFunc(strings.Split(string(old), "\n"), func(l string) bool { return strings.TrimSpace(l) == line }) {
		return nil
	}
	text := string(old)
	if text != "" && !strings.HasSuffix(text, "\n") {
		text += "\n"
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	if err := atomicWriteFile(path, []byte(text+line+"\n"), 0o644); err != nil {
		return err
	}
	rec := r.files[path]
	rec.Path, rec.Vendor, rec.Marker = path, "git", "exclude"
	rec.Lines = append(rec.Lines, line)
	r.files[path] = rec
	return nil
}

// unhide takes back the lines that hide added for the agents that were cleaned.
func (r *reconciler) unhide() error {
	for _, path := range sortedKeys(r.files) {
		rec := r.files[path]
		if rec.Vendor != "git" {
			continue
		}
		cleaned := func(line string) bool {
			return slices.ContainsFunc(r.agents, func(v string) bool { return strings.HasSuffix(line, "/"+hiddenFiles[v]) })
		}
		var gone []string
		for _, line := range rec.Lines {
			if cleaned(line) && !hiddenForOthers(r.m, r.slug, path, line) {
				gone = append(gone, line)
			}
		}
		if err := DropExcludeLines(path, gone); err != nil {
			return err
		}
		rec.Lines = slices.DeleteFunc(rec.Lines, cleaned)
		if r.files[path] = rec; len(rec.Lines) == 0 {
			delete(r.files, path)
		}
	}
	return nil
}

// hiddenForOthers reports whether another connected repository still needs an exclude line. A
// worktree that is connected on its own shares the exclude file with its main folder.
func hiddenForOthers(m *manifest.Manifest, slug, path, line string) bool {
	for other, repo := range m.Repos {
		if other == slug {
			continue
		}
		dir, err := manifest.ExpandHome(repo.Path)
		if err != nil {
			continue
		}
		for _, v := range repo.Vendors {
			if p, l, err := ExcludeFile(dir, v); err == nil && p == path && l == line {
				return true
			}
		}
	}
	return false
}

// DropExcludeLines removes whole lines from an exclude file and leaves the rest as it is.
func DropExcludeLines(path string, lines []string) error {
	old, err := readFile(path)
	if old == nil || err != nil || len(lines) == 0 {
		return err
	}
	kept := strings.Builder{}
	for _, line := range strings.SplitAfter(string(old), "\n") {
		if !slices.Contains(lines, strings.TrimSpace(line)) {
			kept.WriteString(line)
		}
	}
	if kept.Len() == len(old) {
		return nil
	}
	return atomicWriteFile(path, []byte(kept.String()), 0o644)
}
