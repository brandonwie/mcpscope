package renderer

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/brandonwie/mcpscope/internal/gitrepo"
	"github.com/brandonwie/mcpscope/internal/manifest"
	"github.com/brandonwie/mcpscope/internal/scanner"
)

// Place is a file, a folder or a link that MCPScope may change for a repository.
type Place struct {
	Kind  string // "receipt" | "exclude" | "repo_stub" | "global_config" | "legacy", as in a backup
	Agent string
	Path  string
	Moved bool // a config file of the repository that its owner put behind a link: see moved
}

// Places lists all that writing or cleaning the config of some agents may change for a
// repository, so that a backup can hold it. Files that Git shares are never changed.
func Places(m *manifest.Manifest, slug string, agents []string, opts Options) ([]Place, error) {
	r := lookAt(m, slug, opts)
	r.agents = agents
	receipts, _, err := r.loadReceipts()
	if err != nil {
		return nil, err
	}
	list := []Place{{Kind: "receipt", Path: receipts}}
	add := func(kind, agent, path string) {
		if p := (Place{Kind: kind, Agent: agent, Path: path}); !slices.Contains(list, p) {
			list = append(list, p)
		}
	}
	folders := r.folders()
	for _, dir := range folders {
		if path, _, err := ExcludeFile(dir, "claude"); err == nil {
			add("exclude", "", path)
		}
		shared := sharedFiles(dir)
		for _, v := range agents {
			for _, path := range touched(dir, v) {
				if !slices.ContainsFunc(shared, func(p string) bool { return p == path || strings.HasPrefix(p, path+"/") }) {
					add("repo_stub", v, path)
				}
			}
		}
		if slices.Contains(agents, "claude") && (r.repo.ClaudeLocalFallback || r.inClaudeSettings(dir)) {
			add("global_config", "claude", ClaudeConfigPath(opts.ClaudeConfigDir))
		}
	}
	find := finder(folders)
	for _, key := range sortedKeys(r.files) { // also of worktrees that are gone
		rec := r.files[key]
		dir := rec.folder(key)
		kept := find(dir) != ""
		if r.foreign(key, rec) || !kept && r.handedOver(key) {
			continue
		}
		if rec.Vendor == "git" {
			add("exclude", "", key)
		} else if path, _, settings := rec.split(key); settings && slices.Contains(agents, "claude") {
			add("global_config", "claude", path)
		} else if dir != "" && !settings && !kept && slices.Contains(agents, rec.Vendor) {
			add("repo_stub", rec.Vendor, key)
		}
		if slices.Contains(agents, rec.Vendor) && key == ConfigFile(dir, rec.Vendor) {
			if path := r.moved(dir, rec.Vendor); path != "" {
				list = append(list, Place{"global_config", rec.Vendor, path, true})
			}
		}
	}
	for _, old := range r.oldNames(find) {
		add("receipt", "", filepath.Join(filepath.Dir(receipts), old.slug+".json"))
	}
	if r.root != "" {
		legacy, err := LegacyFiles(r.root)
		if err != nil {
			return nil, err
		}
		for _, path := range sortedKeys(legacy) {
			add("legacy", "", path)
		}
	}
	return list, nil
}

// touched returns the files that MCPScope may change for an agent in a folder, and the links
// and the B3 plugin that it may replace.
func touched(dir, agent string) []string {
	var paths []string
	top := map[string]string{"codex": ".codex", "agy": pluginDir}[agent]
	if agent == "agy" {
		if _, err := os.Lstat(filepath.Join(dir, b3PluginDir)); err == nil {
			paths = append(paths, filepath.Join(dir, b3PluginDir))
		}
	}
	if fi, err := os.Lstat(filepath.Join(dir, top)); top != "" && err == nil && fi.Mode()&os.ModeSymlink != 0 {
		return append(paths, filepath.Join(dir, top))
	}
	for _, rel := range agentFiles[agent] {
		paths = append(paths, filepath.Join(dir, filepath.FromSlash(rel)))
	}
	return paths
}

// SharedInGit returns the place for the config of an agent when Git shares it, or would see the
// access token in it, and says why. The path is also "" when Git gives no answer: then writing there
// is refused, and that says why.
func SharedInGit(dir, agent string) (path, why string) {
	rel := hiddenFiles[agent]
	if fi, err := os.Lstat(filepath.Join(dir, ".codex")); agent == "codex" && err == nil && fi.Mode()&os.ModeSymlink != 0 {
		rel = ".codex" // Git knows only the link
	}
	if tracked, _ := GitTracked(dir, rel); tracked {
		return filepath.Join(dir, rel), "Git shares this file, so MCPScope does not change it"
	}
	if plugin := filepath.Join(dir, b3PluginDir); agent == "agy" {
		if _, err := os.Lstat(plugin); err == nil {
			if tracked, _ := GitTracked(dir, b3PluginDir); tracked {
				return plugin, sharedPluginReason
			}
		}
	}
	if seen, _, _ := seenByGit(dir); seen[agent] != "" {
		return filepath.Join(dir, rel), seenReason(seen[agent])
	}
	return "", ""
}

// UsesClaudeSettings reports whether the entries for a folder of a repository are in Claude Code's
// own settings, because Git sees the .mcp.json there. Without the line that hides it, MCPScope writes none: see hidesOther.
func UsesClaudeSettings(repo manifest.RepoConfig, dir string) bool {
	if !repo.ClaudeLocalFallback {
		return false
	}
	if shared, _ := SharedInGit(dir, "claude"); shared != "" {
		return true
	}
	path, line, err := ExcludeFile(dir, "claude")
	text, _ := os.ReadFile(ConfigFile(dir, "claude"))
	return err == nil && len(linesIn(path, []string{line})) == 0 && !HasToken(text)
}

// HidesOther returns a function that says why MCPScope cannot write the config of an agent into a folder of a repository,
// although Git does not share or see it there: see hidesOther.
func HidesOther(m *manifest.Manifest, slug string) (why func(dir, agent string) string) {
	return lookAt(m, slug, Options{}).otherReason
}

// sharedFiles returns the config files of all agents that Git shares in a folder.
func sharedFiles(dir string) []string {
	var paths []string
	for _, v := range Agents {
		paths = append(paths, agentFiles[v]...)
	}
	shared, _ := gitrepo.Shared(dir, paths...) // nothing is shared without Git
	for i, rel := range shared {
		shared[i] = filepath.Join(dir, filepath.FromSlash(rel))
	}
	return shared
}

// inClaudeSettings reports whether Claude Code's own settings have servers for a folder.
func (r *reconciler) inClaudeSettings(dir string) bool {
	if r.settings == nil { // read it once, because it can be big and a repository can have many worktrees
		raw, _ := os.ReadFile(ClaudeConfigPath(r.ClaudeConfigDir))
		doc, err := ParseJSON(raw)
		if err != nil {
			doc, _ = ParseJSON(nil)
		}
		r.settings = doc
	}
	names, _, _ := r.settings.Entries("projects", dir, "mcpServers")
	return len(names) > 0
}

// ClaudeServers returns the text of the servers that Claude Code's own settings have for each folder.
func ClaudeServers() map[string]string {
	var settings struct {
		Projects map[string]struct{ MCPServers json.RawMessage }
	}
	raw, _ := os.ReadFile(ClaudeConfigPath(""))
	_ = json.Unmarshal(scanner.WithoutMark(raw), &settings) // what nobody can read has none
	servers := map[string]string{}
	for dir, project := range settings.Projects {
		servers[dir] = string(project.MCPServers)
	}
	return servers
}

// ErrRecord reports that nobody can read the receipts of a repository. Without them, MCPScope goes by
// what is in the config files.
var ErrRecord = errors.New("MCPScope cannot read its record")

// loadReceipts reads what MCPScope wrote for the repository. It returns the path and the text of
// the file too.
func (r *reconciler) loadReceipts() (path string, raw []byte, err error) {
	path = filepath.Join(manifest.ReceiptsDir(r.StateDir), r.slug+".json")
	r.files = map[string]receipt{}
	raw, err = readFile(path)
	switch {
	case errors.Is(err, os.ErrPermission):
		return path, nil, fmt.Errorf("%w of the files that it wrote for %s. Allow it with `%s`, and try again", ErrRecord, r.slug, OpenCommand(path))
	case raw == nil || err != nil:
		return path, nil, err
	}
	if err := json.Unmarshal(raw, &r.files); err != nil || r.files == nil {
		return path, nil, fmt.Errorf("%w of the files that it wrote for %s. Set it aside with `mv %s %s`, and try again. MCPScope finds its entries without it", ErrRecord, r.slug, ShellPath(path), ShellPath(path+"-old"))
	}
	for key, rec := range r.files {
		if rec = rec.settled(key); rec.whole(key) {
			rec.Servers = nil // version 0.3 carries the hashes along that a newer one noted before it
		}
		r.files[key] = rec
	}
	return path, raw, nil
}
