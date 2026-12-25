package renderer

import (
	"bytes"
	"errors"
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
	added, err := AddExcludeLines(path, line)
	if len(added) == 0 || err != nil {
		return err
	}
	rec := r.files[path]
	rec.Path, rec.Vendor, rec.Marker = path, "git", "exclude"
	rec.Lines = append(rec.Lines, line)
	r.files[path] = rec
	return nil
}

// realFile returns the file that a link leads to, so that a write does not replace the link.
func realFile(path string) string {
	if real, err := filepath.EvalSymlinks(path); err == nil {
		return real
	}
	return path
}

// AddExcludeLines appends the lines that an exclude file does not have yet, and returns them.
func AddExcludeLines(path string, lines ...string) (added []string, err error) {
	path = realFile(path)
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
	return added, atomicWriteFile(path, []byte(text), modeOf(path, 0o644))
}

// unhide takes back the lines that hide added for the agents that were cleaned.
func (r *reconciler) unhide() error {
	others := *r.m
	others.Repos = maps.Clone(r.m.Repos)
	delete(others.Repos, r.slug)
	for _, path := range sortedKeys(r.files) {
		rec := r.files[path]
		if rec.Vendor != "git" {
			continue
		}
		var gone []string
		for _, line := range rec.Lines {
			if slices.ContainsFunc(r.agents, func(v string) bool { return strings.HasSuffix(line, "/"+hiddenFiles[v]) }) {
				gone = append(gone, line)
			}
		}
		left, err := DropExcludeLines(&others, path, r.root, gone, r.StateDir)
		if err != nil {
			return err
		}
		// A line that stays for a file keeps its record too, so that a later clean can take it back.
		rec.Lines = slices.DeleteFunc(rec.Lines, func(line string) bool { return slices.Contains(gone, line) && !slices.Contains(left, line) })
		if r.files[path] = rec; len(rec.Lines) == 0 {
			delete(r.files, path)
		}
	}
	return nil
}

// DropExcludeLines removes lines of MCPScope from an exclude file, which the main folder of a
// repository shares with all its worktrees. A line stays when one of these folders is connected and
// needs it. It also stays when it hides a file with entries of MCPScope: a disconnect can leave such
// a file, and the access token is in it. left are the lines that stay only for that. root is one of
// the folders, because Git does not list the one of a submodule.
func DropExcludeLines(m *manifest.Manifest, path, root string, lines []string, stateDir string) (left []string, err error) {
	old, err := readFile(path)
	if old == nil || err != nil || len(lines) == 0 {
		return nil, err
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
	token, _ := manifest.ReadLocalToken(stateDir, m.Broker.LocalTokenFile) // without one, no file has it
	folders := append(LinkedWorktrees(filepath.Dir(filepath.Dir(path))), root)
	for _, line := range lines {
		if !needed[line] && slices.ContainsFunc(folders, func(dir string) bool { return hides(dir, line, token) }) {
			left = append(left, line)
		}
	}
	path = realFile(path)
	kept := strings.Builder{}
	for _, line := range strings.SplitAfter(string(old), "\n") {
		if text := strings.TrimSpace(line); needed[text] || slices.Contains(left, text) || !slices.Contains(lines, text) {
			kept.WriteString(line)
		}
	}
	if kept.Len() == len(old) {
		return left, nil
	}
	return left, atomicWriteFile(path, []byte(kept.String()), modeOf(path, 0o644))
}

// hides reports whether there is a file behind an exclude line that has entries of MCPScope or its
// access token. The token can also be in an entry that the owner of the file changed.
func hides(dir, line, token string) bool {
	for _, v := range Agents {
		below, ok := strings.CutSuffix(line, hiddenFiles[v])
		if !ok {
			continue
		}
		raw, err := os.ReadFile(filepath.Join(dir, below, agentFiles[v][0]))
		if errors.Is(err, os.ErrPermission) || hasToken(raw, token) {
			return true
		}
	}
	return false
}

func hasToken(text []byte, token string) bool {
	return ownText.Match(text) || token != "" && bytes.Contains(text, []byte(token))
}
