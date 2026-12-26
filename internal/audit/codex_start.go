package audit

import (
	"fmt"
	"path/filepath"
	"slices"

	"github.com/brandonwie/mcpscope/internal/gitrepo"
	"github.com/brandonwie/mcpscope/internal/manifest"
	"github.com/brandonwie/mcpscope/internal/renderer"
	"github.com/brandonwie/mcpscope/internal/words"
)

// codexRoot returns the folder whose level Codex takes for a working tree without one. For a linked worktree
// that is the folder around the Git folder that all of them share, when the .git there leads to it: the main
// folder, and also web-app when web-app/.git names a bare web-app/.bare.
func codexRoot(top string) string {
	common, linked := gitrepo.CommonDir(top)
	around := filepath.Dir(common)
	if there, _ := gitrepo.CommonDir(around); linked && there != "" && sameFolder(there, common) {
		return around
	}
	return top
}

// Stopped looks for the first folder of a repository in which Codex does not start, and returns the servers
// because of which it does not. Where Codex does not trust the folder, it ignores the file of MCPScope and
// starts. A worktree that is connected by itself has its own answer.
func (t *CodexTrust) Stopped(m *manifest.Manifest, slug string, folders ...string) (string, []renderer.CodexClash) {
	for i, dir := range folders {
		clashes := t.Servers().Clashes(m, slug, dir)
		if len(clashes) == 0 || t.In(dir) != Trusted {
			continue
		}
		if i > 0 { // This looks at every repository, so only a worktree is worth it.
			if own, _ := connectedAt(m, dir); own != "" {
				continue
			}
		}
		return dir, clashes
	}
	return "", nil
}

// CodexFileStayed reports whether a file of Codex in a repository is only there because nobody took it away:
// the other agents get their servers, and Codex does not any more. Connecting the folder once more takes the
// file away. That is no way for a repository that is connected read only.
func CodexFileStayed(repo manifest.RepoConfig) bool {
	return len(repo.Vendors) > 0 && !slices.Contains(repo.Vendors, "codex")
}

// addCodexServers reports what the own settings of Codex do to the servers of a connected folder. MCPScope
// refuses a change that would end like that, but an older version did not know it, and the person can add a
// server to the settings of Codex at any time. One command repairs all folders, so each server counts once.
func (f *folder) addCodexServers(dir string) {
	if !f.InManifest || f.trust.In(dir) != Trusted {
		return
	}
	settings, own := filepath.Join(f.codexHome, "config.toml"), f.trust.Servers()
	add := func(severity, code, server, message, remediation string) {
		if !slices.ContainsFunc(f.Conflicts, func(c ShadowConflict) bool {
			return c.Vendor == "codex" && c.Server == server && c.GlobalConfigPath == settings
		}) {
			f.conflict(severity, code, "codex", server, message, remediation).GlobalConfigPath = settings
		}
	}
	for _, c := range own.Clashes(f.m, f.Slug, dir) {
		has, remediation := "has "+c.Ours+" for it", "Take "+renderer.OutOfCodex(c)+": "+renderer.RemoveFromCodex(c)
		if CodexFileStayed(f.repo) {
			has, remediation = "left "+c.Ours+" for it there", "Take away what MCPScope left: mcpscope adopt "+words.ShellPath(f.RepoPath)
		}
		add("critical", "codex_does_not_start", c.Server,
			fmt.Sprintf("Codex does not start in %s, because %s has %s for %s and MCPScope %s.", words.Path(dir), words.Path(settings), c.Own, c.Server, has), remediation)
		if !slices.Contains(f.stops, c.Server) {
			f.stops = append(f.stops, c.Server)
		}
	}
	for _, name := range own.WithOwnKey(f.m, f.Slug, dir) {
		add("critical", "own_key_in_codex", name,
			fmt.Sprintf("Codex cannot use %s in %s, because %s has another key for it.", name, words.Path(dir), words.Path(settings)),
			"Take "+renderer.OutOfCodex(renderer.CodexClash{Server: name})+": "+renderer.RemoveFromCodex(renderer.CodexClash{Server: name}))
		if !slices.Contains(f.refused, name) {
			f.refused = append(f.refused, name)
		}
	}
	for _, name := range own.LeftOut(f.m, f.Slug, dir) {
		add("warning", "off_in_codex", name,
			fmt.Sprintf("Codex leaves %s out in %s, because %s turns it off and the file there does not say yet that it is on.", name, words.Path(dir), words.Path(settings)),
			"Write the files again: mcpscope render --repo "+f.Slug)
	}
}

// BeforeTrust says what has to happen before Codex trusts a folder, because it would not start there. It is
// empty when nothing is in the way.
func BeforeTrust(clashes []renderer.CodexClash) string {
	if len(clashes) == 0 {
		return ""
	}
	return "First run `" + renderer.RemoveFromCodex(clashes...) + "`, because Codex would not start there otherwise. That takes " +
		renderer.OutOfCodex(clashes...) + ". "
}
