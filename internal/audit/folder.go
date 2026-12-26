package audit

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/brandonwie/mcpscope/internal/gitrepo"
	"github.com/brandonwie/mcpscope/internal/manifest"
	"github.com/brandonwie/mcpscope/internal/renderer"
	"github.com/brandonwie/mcpscope/internal/scanner"
	"github.com/brandonwie/mcpscope/internal/words"
)

// computer is what every review on this computer needs to know.
type computer struct {
	m         *manifest.Manifest // never nil
	globals   []ScopeSource
	claude    []claudeSettings
	codexHome string
	trust     *CodexTrust
}

// claudeSettings is a settings file of Claude Code. It also keeps servers for single folders.
type claudeSettings struct {
	path, sha256 string
	projects     map[string]struct {
		MCPServers map[string]any `json:"mcpServers"`
	}
}

func readClaudeSettings(path string) claudeSettings {
	c := claudeSettings{path: path}
	raw, err := os.ReadFile(path)
	if err != nil {
		return c
	}
	sum := sha256.Sum256(raw)
	c.sha256 = hex.EncodeToString(sum[:])
	doc := struct{ Projects any }{&c.projects}
	_ = json.Unmarshal(raw, &doc) // if one entry is odd, the others still count
	return c
}

// folder is the review of one folder: what MCPScope knows about it, and what its config files say.
type folder struct {
	RepoAudit
	*computer
	repo    manifest.RepoConfig // its entry, or the one that connecting starts with: see entryBehind
	roots   []root
	catalog *manifest.Manifest // the servers of MCPScope, and those that connecting adds

	instead string            // why the folder cannot be connected by itself, and what to do then
	inWay   string            // what the user has to do before MCPScope can write its files
	linked  string            // a link in place of a file of a connected folder: only connecting again replaces it
	clash   string            // a server that would stop Codex here after a connect, and what to do first
	shared  map[string]string // agent and the file in Git that MCPScope would need for it

	b3, b3Elsewhere bool // B3 writes a file that MCPScope needs, or another one
	own             bool // something of the user that MCPScope replaces only after a review: a file, a link or an entry
	ours            bool // MCPScope wrote a file
	direct          bool // a remote server of the user goes around MCPScope
	proxied         bool // a server points to MCPScope

	handled map[string]bool   // servers that connecting takes over
	kept    map[string]string // servers that stay as they are, and why
	gone    map[string]bool   // servers of entries for MCPScope that it does not have any more
	around  map[string]bool   // servers that still go around MCPScope, and where
	wrong   map[string]bool   // entries for another repository or server, and where
	twice   map[string]bool   // servers that agents also get from their global settings
	project map[string]bool   // servers that Claude Code also gets from its own entry for the folder
	aside   map[string]bool   // servers that agents get only from there, and which agents
	lost    []string          // files that are gone, or that have no entry of MCPScope any more
	stops   []string          // servers because of which Codex does not start here
	refused []string          // servers for which Codex has another key
}

// root is a folder whose config files count: the reviewed one, or a worktree that MCPScope writes
// together with it.
type root struct {
	scope, dir string
	git        scanner.GitAnswer
}

func (c *computer) review(slug, path string, connected bool) RepoAudit {
	f := &folder{
		RepoAudit: RepoAudit{RepoPath: path, Slug: slug, InManifest: connected, Sources: []ScopeSource{}, Conflicts: []ShadowConflict{}},
		computer:  c, catalog: withServers(c.m), shared: map[string]string{},
		handled: map[string]bool{}, kept: map[string]string{}, gone: map[string]bool{}, around: map[string]bool{},
		wrong: map[string]bool{}, twice: map[string]bool{}, project: map[string]bool{}, aside: map[string]bool{},
	}
	if connected {
		f.repo = c.m.Repos[slug]
	} else {
		f.WorktreeOf = WorktreeOwner(c.m, path)
	}
	f.addRoot("repo", path)
	if !connected {
		f.repo = f.entryBehind(slices.Concat(f.Sources, f.claudeEntries(path)))
	}
	if f.GitRoot, f.MainWorktree = f.roots[0].git.Place.Top, f.roots[0].git.Place.Main; f.GitRoot != "" {
		// Connecting the main folder also writes into its linked worktrees.
		for _, dir := range CoveredWorktrees(c.m, path, f.repo) {
			f.addRoot("worktree", dir)
		}
	}
	for _, r := range f.roots {
		f.Sources = append(f.Sources, f.claudeEntries(r.dir)...)
	}

	f.findShared()
	f.sortServers()
	f.findObstacles()
	if !connected {
		f.instead = f.connectInstead()
	}
	f.findConflicts()
	f.advise()
	// The names in these texts come from files that anybody can have written.
	f.Explanation, f.InTheWay, f.Again = words.Printable(f.Explanation), words.Printable(f.inWay), f.command()
	for i := range f.Conflicts {
		conflict := &f.Conflicts[i]
		conflict.Message, conflict.Remediation = words.Printable(conflict.Message), words.Printable(conflict.Remediation)
	}
	f.PlanSHA256 = f.planHash()
	return f.RepoAudit
}

func (f *folder) addRoot(scope, dir string) {
	configs, git := scanner.InspectFolder(dir)
	f.roots = append(f.roots, root{scope, dir, git})
	for i := range configs {
		f.Sources = append(f.Sources, toScopeSource(scope, configs[i].Format, &configs[i], f.m))
	}
	markOverriddenOpenCode(f.Sources)
}

// claudeEntries returns the servers that Claude Code keeps for a folder in its own settings.
func (c *computer) claudeEntries(dir string) (sources []ScopeSource) {
	for _, settings := range c.claude {
		entries := settings.projects[dir].MCPServers
		if len(entries) == 0 {
			continue
		}
		src := toScopeSource("claude_project", "claude", &scanner.DiscoveredConfig{
			ConfigPath: settings.path, SHA256: settings.sha256, Servers: scanner.ExtractJSONServerMap(entries),
		}, c.m)
		src.ProjectRoot, src.planDigest = dir, jsonDigest(entries)
		sources = append(sources, src)
	}
	return sources
}

// withServers copies the settings, so that a review can try out servers.
func withServers(m *manifest.Manifest) *manifest.Manifest {
	trial := *m
	if trial.Servers = maps.Clone(m.Servers); trial.Servers == nil {
		trial.Servers = map[string]manifest.ServerConfig{}
	}
	return &trial
}

// planHash stands for everything that the reader of a review agreed to: the files, what Git shares
// and what happens with each server. A connect that finds another hash asks for a new review.
func (f *folder) planHash() string {
	h := sha256.New()
	fmt.Fprintf(h, "%s\x00", f.RepoPath)
	sources := append(slices.Clone(f.Sources), f.globals...)
	slices.SortStableFunc(sources, func(a, b ScopeSource) int { return strings.Compare(a.ConfigPath, b.ConfigPath) })
	for _, s := range sources {
		digest := s.planDigest
		if digest == "" {
			digest = s.SHA256
		}
		fmt.Fprintf(h, "%s\x00%s\x00%s\x00%t\x00", s.ConfigPath, digest, s.SymlinkTarget, s.GitTracked)
	}
	fmt.Fprintf(h, "%s\x00%s", jsonDigest(f.shared), jsonDigest([]any{f.handled, f.kept, f.gone}))
	return hex.EncodeToString(h.Sum(nil))[:16]
}

// WorktreeOwner returns the connected repository that already keeps the config files of a linked
// worktree up to date, or "" when there is none. The main folder is nobody's worktree, and a
// linked worktree that is connected by itself covers no other folder.
func WorktreeOwner(m *manifest.Manifest, repoAbs string) string {
	common, linked := gitrepo.CommonDir(repoAbs)
	if m == nil || !linked {
		return ""
	}
	for _, slug := range slices.Sorted(maps.Keys(m.Repos)) {
		repo := m.Repos[slug]
		main := realPath(repo.Path)
		place, err := gitrepo.Locate(main)
		if err != nil || place.Linked() || place.Top != main || sameFolder(main, repoAbs) || len(repo.Vendors) == 0 || repo.Worktrees == "none" {
			continue
		}
		if dir, _ := gitrepo.CommonDir(main); sameFolder(dir, common) {
			return slug
		}
	}
	return ""
}

// CoveredWorktrees returns the linked worktrees whose config files MCPScope writes together with
// those of root. Only the main folder has any, and a worktree that is connected by itself has its
// own entry.
func CoveredWorktrees(m *manifest.Manifest, root string, repo manifest.RepoConfig) []string {
	if place, _ := gitrepo.Locate(root); place.Main != root || repo.Worktrees == "none" {
		return nil
	}
	return slices.DeleteFunc(renderer.LinkedWorktrees(root), func(dir string) bool {
		slug, _ := connectedAt(m, dir)
		return slug != ""
	})
}

// connectedAt returns the connected repository whose folder is path.
func connectedAt(m *manifest.Manifest, path string) (string, manifest.RepoConfig) {
	if m != nil && path != "" {
		for _, slug := range slices.Sorted(maps.Keys(m.Repos)) {
			if sameFolder(realPath(m.Repos[slug].Path), path) {
				return slug, m.Repos[slug]
			}
		}
	}
	return "", manifest.RepoConfig{}
}

// sameFolder compares the folders and not their names: on a Mac, ~/DEV/Web-App is ~/dev/web-app.
func sameFolder(a, b string) bool {
	if a == b {
		return true
	}
	one, errOne := os.Stat(a)
	other, errOther := os.Stat(b)
	return errOne == nil && errOther == nil && os.SameFile(one, other)
}

func realPath(p string) string {
	if exp, err := manifest.ExpandHome(p); err == nil {
		p = exp
	}
	if real, err := filepath.EvalSymlinks(p); err == nil {
		p = real
	}
	return filepath.Clean(p)
}
