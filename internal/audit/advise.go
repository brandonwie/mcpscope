package audit

import (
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
	"github.com/brandonwie/mcpscope/internal/words"
)

// findings sums up the config files of a folder and of the worktrees that connecting it changes.
type findings struct {
	b3      bool              // B3 writes a file that MCPScope needs
	own     bool              // a file of the user that MCPScope replaces only after a review
	ours    bool              // MCPScope wrote a file
	direct  bool              // a remote server of the user goes around MCPScope
	proxied bool              // a server points to MCPScope
	shared  map[string]string // agent and the file in Git that MCPScope needs for it
	blocked string            // why connecting would fail
	handled map[string]bool   // servers that connecting takes over
	kept    map[string]string // servers that stay as they are, and why
	around  map[string]bool   // servers that still go around MCPScope, and where
	wrong   map[string]bool   // entries for another repository or server, and where
	global  map[string]bool   // servers that agents also get from their global settings
	project map[string]bool   // servers that Claude Code also gets from its own entry for the folder

	directNames map[string]bool   // remote servers in the files of the folder
	directURLs  map[string]string // address and name of the same servers
}

const b3Note = " B3 also manages this repository. It can write its own files again, unless you turn this repository off in B3 too."

// advise fills in what the folder is and what to do with it. It never recommends what connect
// refuses: a subfolder, a linked worktree, a folder outside Git, or a connected folder again.
func advise(ra *RepoAudit, f findings, m *manifest.Manifest) {
	ra.RequiresTakeover = f.b3 || f.direct || f.own
	ra.CanAdoptSafe = !f.b3 && f.shared["claude"] == "" && f.blocked == ""
	ra.MigrationState, ra.RecommendedAction, ra.Explanation = f.classify()
	instead := connectInstead(ra, m)
	switch {
	case ra.InManifest:
		ra.RecommendedAction, ra.Explanation = f.connected(ra, m.Repos[ra.Slug])
		ra.CanAdoptSafe = ra.CanAdoptSafe && inGitRoot(ra)
	case instead != "":
		ra.CanAdoptSafe, ra.RecommendedAction, ra.Explanation = false, "none", instead
		if ra.GitRoot == "" && len(f.handled)+len(f.kept) > 0 {
			ra.RecommendedAction = "track_only"
			ra.Explanation += " You can also connect this folder read only to look at its servers."
		}
	case f.blocked != "":
		ra.RecommendedAction, ra.Explanation = "none", "MCPScope cannot connect this folder yet. "+f.blocked
	}
}

func inGitRoot(ra *RepoAudit) bool { return ra.GitRoot == ra.RepoPath }

// classify judges the files of a folder that is not connected.
func (f findings) classify() (state, action, text string) {
	switch {
	case len(f.global)+len(f.project) > 0:
		state, action, text = "shadowed", "adopt_with_backup", f.twice()+" Connect with a backup."
		if len(f.global) > 0 {
			text += " Remove the global copies only if no other repository needs them."
		}
		text += f.plan()
		if f.b3 {
			text += b3Note
		}
	case f.b3:
		state, action = "foreign_managed", "track_only"
		text = "B3 writes these files again and again. Connect read only to look at them, or connect with a backup if you move this repository away from B3." + f.plan()
	case len(f.shared) > 0 && !f.direct && !f.own && !f.proxied:
		state, action = "tracked_only", "adopt"
		text = "The MCP settings are part of the repository in Git, and MCPScope does not change shared files."
		if f.shared["claude"] != "" {
			action = "track_only"
			text += " Connect read only."
		} else {
			text += " You can connect the other agents." + f.plan()
		}
	case f.direct || f.own:
		state, action = "unmanaged_direct", "adopt_with_backup"
		text = "There are MCP settings here already, so MCPScope makes a backup first." + f.plan()
	case f.proxied && f.ours:
		state, action = "proxied", "adopt"
		text = "The config files point to MCPScope, but this folder is not connected. Connect it, so that MCPScope keeps them up to date." + f.plan()
	default:
		state, action, text = "clean", "adopt", "Nothing is in the way. You can connect it."+f.plan()
	}
	return state, action, text + f.leftOut()
}

// connected describes a folder that is in MCPScope's list. Connecting it once more is never the
// advice: that would change its agents and switches, or make it read only.
func (f findings) connected(ra *RepoAudit, repo manifest.RepoConfig) (action, text string) {
	if len(repo.Vendors) == 0 {
		return "none", ra.Slug + " is already connected read only. MCPScope changes no files here."
	}
	if ra.GitRoot == "" {
		return "none", ra.Slug + " is connected, but its folder is not a Git repository, so MCPScope cannot write its files. Run `git init` there, or disconnect it."
	}
	if !inGitRoot(ra) {
		return "none", fmt.Sprintf("%s is connected, but it is only a part of the repository %s. Disconnect it and connect that folder instead.", ra.Slug, words.Path(ra.MainWorktree))
	}
	text = ra.Slug + " is already connected. "
	switch {
	case f.blocked != "":
		text += "But MCPScope cannot update its files. " + f.blocked
	case len(f.around) > 0:
		text += "But agents still go around MCPScope with " + names(f.around) + "."
	case len(f.wrong) > 0:
		text += "But these entries belong to another repository or server: " + names(f.wrong) + "."
	case len(f.global)+len(f.project) > 0:
		text += f.twice()
	case f.proxied:
		text += "Its config files point to MCPScope. Test a server to be sure."
	case !anyOn(repo):
		text += "None of its servers is on."
	default:
		text += "Its config files are missing. Write them again with `mcpscope render --repo " + ra.Slug + "`."
	}
	if f.b3 {
		text += b3Note
	}
	return "verify", text + f.leftOut()
}

func anyOn(repo manifest.RepoConfig) bool {
	for _, server := range repo.Servers {
		if server.Enabled {
			return true
		}
	}
	return false
}

// connectInstead says why a folder cannot be connected by itself and what to do, or "".
func connectInstead(ra *RepoAudit, m *manifest.Manifest) string {
	main, inRoot := words.Path(ra.MainWorktree), inGitRoot(ra)
	slug, repo := connectedAt(m, ra.MainWorktree)
	switch {
	case ra.GitRoot == "":
		return "This folder is not a Git repository. MCPScope needs Git to keep its own files out of your commits. Choose a repository, or run `git init` here first."
	case ra.WorktreeOf != "":
		return fmt.Sprintf("MCPScope already keeps this worktree of %s up to date. You do not need to connect it.", ra.WorktreeOf)
	case ra.RepoPath == ra.MainWorktree:
		return ""
	case !inRoot && slug != "":
		return fmt.Sprintf("This folder is a part of %s, which is already connected. MCPScope writes its files only in %s and its worktrees, so the files here stay as they are.", slug, main)
	case !inRoot:
		return fmt.Sprintf("This folder is a part of the repository %s. Connect that folder instead.", main)
	case slug != "" && len(repo.Vendors) == 0:
		return fmt.Sprintf("This is a worktree of %s, which is connected read only. MCPScope writes no files in either of them.", slug)
	case slug != "":
		return fmt.Sprintf("This is a worktree of %s, which is connected without its worktrees. To connect this one by itself, add --confirm worktree.", slug)
	}
	return fmt.Sprintf("This is a worktree of the repository %s. Connect that folder instead: MCPScope then keeps all its worktrees up to date.", main)
}

// twice names the servers that agents also get from somewhere else.
func (f findings) twice() string {
	text := ""
	if len(f.global) > 0 {
		text = "Also in your global agent settings: " + names(f.global) + ". "
	}
	if len(f.project) > 0 {
		text += "Also in Claude Code's own entry for this folder: " + names(f.project) + ". "
	}
	return text + "Agents could load a server twice or go around MCPScope."
}

// plan names what connecting takes over, and what it leaves alone.
func (f findings) plan() string {
	text := ""
	if len(f.handled) > 0 {
		text = " MCPScope will handle: " + names(f.handled) + "."
	}
	if len(f.kept) > 0 {
		var kept []string
		for _, name := range slices.Sorted(maps.Keys(f.kept)) {
			kept = append(kept, name+" ("+f.kept[name]+")")
		}
		text += " Stays as it is: " + strings.Join(kept, ", ") + "."
	}
	return text
}

// leftOut names the agents whose settings are shared in Git.
func (f findings) leftOut() string {
	text := ""
	for _, agent := range slices.Sorted(maps.Keys(f.shared)) {
		if agent == "claude" {
			text += fmt.Sprintf(" To connect Claude Code without changing the shared %s, add --claude-local-fallback.", f.shared[agent])
		} else {
			text += fmt.Sprintf(" %s is left out, because %s is shared in Git.", words.Agent(agent), f.shared[agent])
		}
	}
	return text
}

func names(set map[string]bool) string { return strings.Join(slices.Sorted(maps.Keys(set)), ", ") }

// addServers puts the servers of one file into the lists that people read.
func (f *findings) addServers(s ScopeSource, file string, m *manifest.Manifest) {
	for _, srv := range s.Servers {
		if srv.Disabled || srv.Overridden || srv.RoutesThroughSelf {
			continue
		}
		if srv.Name == manifest.GatewayServerName && s.Scope == "repo" {
			f.block(fmt.Sprintf("Rename the server %s in %s, because MCPScope needs that name for itself.", srv.Name, file))
		}
		reason := keepReason(srv, s.Scope, m)
		if reason == "" {
			f.handled[srv.Name] = true
			delete(f.kept, srv.Name)
		} else if !f.handled[srv.Name] && f.kept[srv.Name] == "" {
			f.kept[srv.Name] = reason
		}
	}
}

// keepReason says why connecting leaves a server alone, or "" when MCPScope takes it over.
func keepReason(srv AuditedServer, scope string, m *manifest.Manifest) string {
	switch {
	case srv.HasInlineSecrets:
		return "its key is in the file"
	case srv.Transport != "http":
		return "local server"
	case srv.SuggestedAuthTier != "broker":
		return "own sign-in"
	case scope != "repo":
		return "only in a worktree"
	}
	if m != nil {
		if known, ok := m.Servers[srv.Name]; ok && !sameAddress(known.URL, srv.URL) {
			return "MCPScope has another address for it"
		}
	}
	return ""
}

func sameAddress(a, b string) bool {
	canonA, errA := manifest.CanonicalUpstreamURL(a)
	canonB, errB := manifest.CanonicalUpstreamURL(b)
	if errA != nil || errB != nil {
		return strings.TrimRight(a, "/") == strings.TrimRight(b, "/")
	}
	return canonA == canonB
}

func (f *findings) block(reason string) {
	if f.blocked == "" {
		f.blocked = reason
	}
}

// needed reports that MCPScope writes this file when it connects the folder. Others are not in
// the way: the files of Cursor and VS Code, a plugin of somebody else, or an opencode.json, which
// MCPScope overrides from its own file.
func needed(s ScopeSource) bool {
	switch s.Vendor {
	case "claude":
		return s.Scope != "claude_project"
	case "codex":
		return true
	case "opencode":
		return strings.HasSuffix(s.ConfigPath, renderer.OpenCodeConfigRel)
	case "agy":
		plugin := filepath.Base(filepath.Dir(s.ConfigPath))
		return plugin == "mcpscope-repo" || plugin == "b3-repo-mcp"
	}
	return false
}

// unusable says what the user has to repair before MCPScope can write into a file, or "". The scan
// is more patient: it reads what it can.
func unusable(s ScopeSource, file string) string {
	if s.ParseError != "" {
		return "Repair " + file + ": " + s.ParseError + "."
	}
	if s.IsSymlink && s.Vendor != "claude" {
		return "Replace the link " + file + " with a normal file, because MCPScope does not write through links."
	}
	raw, err := os.ReadFile(s.ConfigPath)
	if err != nil {
		return ""
	}
	if s.Vendor == "codex" {
		if _, err := renderer.CodexServerText(string(raw)); err != nil {
			return "Repair " + file + ", because MCPScope cannot edit it: " + err.Error() + "."
		}
	} else if !json.Valid(raw) {
		return "Remove the comments and trailing commas from " + file + ", because MCPScope would lose them."
	}
	return ""
}

// blockedFolder names a link or a file where MCPScope needs a folder, or "".
func blockedFolder(root string, ra RepoAudit, repo manifest.RepoConfig) string {
	for _, dir := range []struct{ rel, agent string }{{".agents", "agy"}, {".agents/plugins", "agy"}, {".opencode", "opencode"}} {
		if ra.InManifest && !slices.Contains(repo.Vendors, dir.agent) {
			continue
		}
		path := filepath.Join(root, dir.rel)
		if fi, err := os.Lstat(path); err == nil && !fi.IsDir() {
			return fmt.Sprintf("Replace %s with a normal folder, because MCPScope does not write through links. Or connect without %s.", inFolder(ra.RepoPath, path), words.Agent(dir.agent))
		}
	}
	return ""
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
		root := realPath(repo.Path)
		place, err := gitrepo.Locate(root)
		if err != nil || place.Linked() || place.Top != root || root == realPath(repoAbs) || len(repo.Vendors) == 0 || repo.Worktrees == "none" {
			continue
		}
		if dir, _ := gitrepo.CommonDir(root); realPath(dir) == common {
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
	return slices.DeleteFunc(renderer.LinkedWorktrees(root), func(wt string) bool {
		slug, _ := connectedAt(m, wt)
		return slug != ""
	})
}

// connectedAt returns the connected repository whose folder is path.
func connectedAt(m *manifest.Manifest, path string) (string, manifest.RepoConfig) {
	if m != nil && path != "" {
		for _, slug := range slices.Sorted(maps.Keys(m.Repos)) {
			if realPath(m.Repos[slug].Path) == path {
				return slug, m.Repos[slug]
			}
		}
	}
	return "", manifest.RepoConfig{}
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
