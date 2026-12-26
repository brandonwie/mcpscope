package audit

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"

	"github.com/brandonwie/mcpscope/internal/gitrepo"
	"github.com/brandonwie/mcpscope/internal/manifest"
	"github.com/brandonwie/mcpscope/internal/renderer"
	"github.com/brandonwie/mcpscope/internal/scanner"
	"github.com/brandonwie/mcpscope/internal/words"
)

// The functions here find what would stop a connect. The renderer refuses the same, and
// TestReviewTellsWhatConnectDoes compares the two.

// ownFiles are the files that MCPScope writes. It replaces a link at the start of a path, or in
// place of its plugin, with a file or a folder of its own, and it writes through no other link.
var ownFiles = []struct{ agent, rel, link string }{
	{"agy", ".agents/plugins/mcpscope-repo/mcp_config.json", ".agents/plugins/mcpscope-repo"},
	{"claude", ".mcp.json", ".mcp.json"},
	{"codex", ".codex/config.toml", ".codex"},
	{"opencode", renderer.OpenCodeConfigRel, renderer.OpenCodeConfigRel},
}

// agents returns the agents whose files MCPScope writes here, or would write after a connect. It
// leaves out those whose file Git shares, but not Claude Code: there the user has to choose.
func (f *folder) agents() (list []string) {
	for _, own := range ownFiles {
		if f.uses(own.agent) && (f.shared[own.agent] == "" || own.agent == "claude") {
			list = append(list, own.agent)
		}
	}
	return list
}

// uses reports whether MCPScope would write for an agent if Git did not share its file.
func (f *folder) uses(agent string) bool {
	return !f.InManifest && len(f.repo.Vendors) == 0 || slices.Contains(f.repo.Vendors, agent)
}

// findShared finds the files of agents that Git shares. A file that only a worktree shares counts for
// Claude Code, because the way out is the same one. For another agent it is in the way.
func (f *folder) findShared() {
	for _, r := range f.roots {
		for _, own := range ownFiles {
			skip := own.agent == "claude" && f.repo.ClaudeLocalFallback || own.agent != "claude" && r.scope != "repo"
			if f.uses(own.agent) && !skip && f.shared[own.agent] == "" && r.git.Err == nil && r.git.Shares(own.rel) {
				f.shared[own.agent] = inFolder(f.RepoPath, filepath.Join(r.dir, own.rel))
			}
		}
	}
}

// findObstacles looks at every file that MCPScope would write.
func (f *folder) findObstacles() {
	for _, r := range f.roots {
		if errors.Is(r.git.Err, scanner.ErrNoGit) {
			f.block("Install Git first, because MCPScope needs it to keep its files out of your commits.")
		} else if r.git.Err != nil {
			f.block(fmt.Sprintf("Git gives no answer for %s: %v.", f.folderName(r.dir), r.git.Err))
		} else {
			f.block(f.cannotHide(r.dir))
		}
		for _, own := range ownFiles {
			if !slices.Contains(f.agents(), own.agent) {
				continue
			}
			if !r.git.Shares(own.rel) {
				f.block(f.obstacle(r.dir, own.agent, own.rel, own.link))
			} else if own.agent != "claude" {
				f.block(fmt.Sprintf("%s is shared in Git, and MCPScope does not change shared files. You can %s", inFolder(f.RepoPath, filepath.Join(r.dir, own.rel)), f.leaveOut(own.agent)))
			}
		}
	}
	for _, s := range f.Sources {
		for _, srv := range s.Servers {
			if s.Scope == "repo" && srv.Name == manifest.GatewayServerName && !srv.Disabled && !srv.Overridden && !srv.RoutesThroughSelf {
				f.block(fmt.Sprintf("Rename the server %s in %s, because MCPScope needs that name for itself.", srv.Name, inFolder(f.RepoPath, s.ConfigPath)))
			}
		}
	}
	if src, why := f.ServerConflict(f.repo.ClaudeLocalFallback || f.shared["claude"] != "", f.replaces, nil); why != "" {
		f.block(why)
		f.conflict("critical", "server_name_conflict", src.Vendor, "", why, "").RepoConfigPath = src.ConfigPath
	}
	if f.clash = f.codexClash(); !f.InManifest { // a connected folder keeps working, only connecting again fails
		f.block(f.clash)
	}
	if !f.InManifest && len(f.agents()) == 0 { // the old entry of a moved folder can have only one
		f.block("Git shares the config files of all its agents, and MCPScope does not change shared files. You can " + f.leaveOut(""))
	}
}

// ServerNames checks the entries that an import would put under one name.
// The global import groups identical accounts before checking their names.
type ServerNames map[string]struct {
	file   string
	server AuditedServer
}

// Conflict says why two settings need separate names, without printing their addresses or keys.
func (seen ServerNames) Conflict(file string, srv AuditedServer) string {
	prev, ok := seen[srv.Name]
	if !ok {
		prev.file, prev.server = file, srv
		seen[srv.Name] = prev
		return ""
	}
	other := prev.server
	what := "different servers"
	if other.Transport == srv.Transport && srv.CommandID == other.CommandID && srv.Transport == "stdio" {
		return ""
	}
	if other.Transport == "http" && srv.Transport == "http" && sameAddress(other.URL, srv.URL) {
		if !srv.HasInlineSecrets && !other.HasInlineSecrets && srv.SuggestedAuthTier == other.SuggestedAuthTier {
			return ""
		}
		what = "different accounts"
	}
	return fmt.Sprintf("%s and %s use %s for %s. Give them different names before connecting.",
		words.Path(prev.file), words.Path(file), words.Printable(srv.Name), what)
}

// ServerConflict checks every destination. Choosing where to read servers from
// does not change which entries a connect would replace.
func (r *RepoAudit) ServerConflict(fallback bool, replaces func(name, agent string) bool, imported *scanner.DiscoveredConfig) (ScopeSource, string) {
	seen := ServerNames{}
	var keyed ScopeSource
	var account string
	if imported != nil {
		for _, srv := range toScopeSource("repo", imported.Format, imported, nil).Servers {
			if !srv.Disabled && !srv.RoutesThroughSelf && !srv.HasInlineSecrets {
				seen.Conflict(imported.ConfigPath, srv)
			}
		}
	}
	for _, src := range r.Sources {
		if src.Scope != "repo" && !(fallback && src.Scope == "claude_project" && src.ProjectRoot == r.RepoPath) {
			continue
		}
		for _, srv := range src.Servers {
			if srv.Disabled || srv.Overridden || srv.RoutesThroughSelf || !replaces(srv.Name, src.Vendor) {
				continue
			}
			if why := seen.Conflict(src.ConfigPath, srv); why != "" {
				return src, why
			}
			// An explicitly selected catalog server can displace the only entry too.
			if srv.HasInlineSecrets && account == "" {
				keyed = src
				account = fmt.Sprintf("%s in %s uses its own key. The server in MCPScope may use a different account. Give them different names before connecting.",
					words.Printable(srv.Name), words.Path(src.ConfigPath))
			}
		}
	}
	return keyed, account
}

// codexClash finds a server for which Codex has a command in its own settings, while connecting
// writes an address into the folder, or the other way round. Codex puts the two together, and then it
// does not start in that folder at all.
func (f *folder) codexClash() string {
	for _, s := range f.globals {
		for _, own := range s.Servers {
			srv := f.catalog.Servers[own.Name]
			toggle, listed := f.repo.Servers[own.Name]
			hasCommand, getsCommand := own.Transport == "stdio", srv.Transport == "stdio" && !srv.UsesDaemonStdio()
			// A server that is off has its entry too, because the service does the switching.
			written := f.replaces(own.Name, "codex")
			if own.Name == manifest.GatewayServerName { // MCPScope writes its own address under this name
				listed = true
				written = slices.Contains(f.agents(), "codex") && (f.repo.Gateway == nil || *f.repo.Gateway)
			}
			if s.Vendor != "codex" || listed && f.InManifest || toggle.EffectiveExposure() != "native" ||
				!written || hasCommand == getsCommand {
				continue
			}
			has, gets := "an address", "a command"
			if hasCommand {
				has, gets = gets, has
			}
			return fmt.Sprintf("Codex has %s for %s in %s, and MCPScope would give it %s. Codex does not start in a folder with both. Remove it there with `codex mcp remove %s`, or %s",
				has, own.Name, words.Path(s.ConfigPath), gets, own.Name, f.leaveOut("codex"))
		}
	}
	return ""
}

// block notes what is in the way. The first one is enough: people do one thing after the other.
func (f *folder) block(reason string) {
	if f.inWay == "" {
		f.inWay = reason
	}
}

// cannotHide says that MCPScope may not write the lines that hide its files from Git, or "". A connected folder has them.
func (f *folder) cannotHide(dir string) string {
	path, line, err := renderer.ExcludeFile(dir, "claude")
	if err != nil || f.InManifest {
		return ""
	}
	if outside := renderer.LeadsOut(path); outside != "" {
		var agents []string
		for _, agent := range renderer.Agents {
			if slices.Contains(f.agents(), agent) && !(agent == "claude" && f.repo.ClaudeLocalFallback) && f.shared[agent] == "" {
				agents = append(agents, agent)
			}
		}
		need := renderer.UnhiddenByGit(dir, agents)
		if len(need) == 0 {
			return ""
		}
		return fmt.Sprintf("%s leads out of the Git folder to %s, and MCPScope does not change that file. Add these lines to it or to .gitignore yourself: %s.",
			words.Path(path), words.Path(outside), words.List(append([]string{renderer.TempLine}, need...)))
	}
	text, _ := os.ReadFile(path)
	open := renderer.OpenFolder(path)
	if open == "" || renderer.WithLines(string(text), line) == string(text) {
		return ""
	}
	return fmt.Sprintf("MCPScope may not write into %s, where it hides its files from Git. Allow it with: `%s`.", words.Path(path), open)
}

func (f *folder) folderName(dir string) string {
	if dir == f.RepoPath {
		return "it"
	}
	return words.Path(dir)
}

// obstacle says what the user has to do before MCPScope can write one of its files, or "".
func (f *folder) obstacle(dir, agent, rel, replaced string) string {
	parts := strings.Split(rel, "/")
	for i := range parts {
		here, last := filepath.Join(parts[:i+1]...), i == len(parts)-1
		path := filepath.Join(dir, here)
		info, err := os.Lstat(path)
		if inside := filepath.Dir(path); errors.Is(err, os.ErrNotExist) || err == nil && last {
			if syscall.Access(inside, 2) != nil { // 2 asks for the right to write
				return fmt.Sprintf("Give your user the right to write in %s.", words.Path(inside))
			}
		}
		if err != nil {
			return "" // MCPScope makes it
		}
		name, wanted := inFolder(f.RepoPath, path), "folder"
		if last {
			wanted = "file"
		}
		switch isLink := info.Mode()&os.ModeSymlink != 0; {
		case isLink && here == replaced:
			if target, _ := os.Readlink(path); scanner.DetectForeignManager("", target, "") == "mcpscope" {
				// An old version made this link, and MCPScope replaces it without a question.
			} else if f.InManifest {
				f.linked = name
			} else {
				f.own = true
			}
			// MCPScope keeps what stands behind the link, so that has to be fine too.
			return f.unusable(filepath.Join(dir, rel), agent)
		case isLink:
			return fmt.Sprintf("Replace the link %s with a normal %s, because MCPScope does not write through links. Or %s", name, wanted, f.leaveOut(agent))
		case last && !info.Mode().IsRegular() || !last && !info.IsDir():
			return fmt.Sprintf("Remove %s, because MCPScope needs a %s with that name.", name, wanted)
		}
	}
	return f.unusable(filepath.Join(dir, rel), agent)
}

// unusable says what the user has to repair in a file before MCPScope can change it, or "".
func (f *folder) unusable(path, agent string) string {
	i := slices.IndexFunc(f.Sources, func(s ScopeSource) bool { return s.ConfigPath == path })
	raw, err := os.ReadFile(path)
	if i < 0 || errors.Is(err, os.ErrNotExist) || err == nil && len(bytes.TrimSpace(raw)) == 0 {
		return ""
	}
	file, mistake := inFolder(f.RepoPath, path), f.Sources[i].ParseError
	if agent == "codex" && err == nil {
		// The renderer changes a file line by line, so it can live with a mistake such as a name
		// that is set twice.
		_, err := renderer.CodexServerText(string(raw))
		if err == nil {
			return ""
		} else if mistake == "" {
			return fmt.Sprintf("Write each server in %s below its own line [mcp_servers.<name>], because MCPScope cannot edit another form (%v).", file, err)
		}
	}
	switch {
	case mistake != "" && f.InManifest:
		return fmt.Sprintf("Repair %s: %s. If you need nothing else in it, you can also delete it and run `mcpscope render --repo %s`.", file, mistake, f.Slug)
	case mistake != "":
		return fmt.Sprintf("Repair %s: %s.", file, mistake)
	case agent == "opencode" && !json.Valid(scanner.WithoutMark(raw)):
		return "Remove the comments and trailing commas from " + file + ", because MCPScope would lose them."
	}
	return ""
}

// connectInstead says why a folder cannot be connected by itself and what to do, or "".
func (f *folder) connectInstead() string {
	main, inRoot := words.Path(f.MainWorktree), f.inGitRoot()
	slug, repo := connectedAt(f.m, f.MainWorktree)
	bare := ""
	if f.GitRoot == "" && f.borrowed() == "" {
		bare, _ = renderer.BareRepository(f.m, f.RepoPath)
	}
	switch {
	case bare != "":
		return "This folder is " + bare + "."
	case scanner.HoldsHome(f.RepoPath):
		return "This is your home folder. Its settings belong to all your projects."
	case f.GitRoot == "" && f.borrowed() != "":
		return "This folder is not a repository of its own. " + f.borrowed()
	case f.GitRoot == "" && f.lostRepository() != "":
		return "This folder belongs to a repository that is not in its old place any more. " + f.lostRepository()
	case f.GitRoot == "":
		return "This folder has no Git repository of its own. MCPScope needs Git to keep its own files out of your commits. Choose a repository, or run `git init` here first."
	case f.WorktreeOf != "":
		return fmt.Sprintf("MCPScope already keeps this worktree of %s up to date. You do not need to connect it.", f.WorktreeOf)
	case f.RepoPath == f.MainWorktree:
		return ""
	case !inRoot && slug != "":
		return fmt.Sprintf("This folder is a part of %s, which is already connected. MCPScope writes its files only in %s and its worktrees, so the files here stay as they are.", slug, main)
	case !inRoot:
		return fmt.Sprintf("This folder is a part of the repository %s. Connect that folder instead.", main)
	case slug != "" && len(repo.Vendors) == 0:
		return fmt.Sprintf("This is a worktree of %s, which is connected read only. MCPScope writes no files in either of them.", slug)
	case slug != "":
		return fmt.Sprintf("This is a worktree of %s, which is connected without its worktrees. To connect this one by itself, use: `%s`.", slug, f.command("--confirm worktree"))
	}
	return fmt.Sprintf("This is a worktree of the repository %s. Connect that folder instead: MCPScope then keeps all its worktrees up to date.", main)
}

func (f *folder) inGitRoot() bool { return f.GitRoot == f.RepoPath }

// borrowed says to which repository the folder leads whose .git is not its own, and what to do, or "".
func (f *folder) borrowed() string {
	var other *gitrepo.Borrowed
	if _, err := gitrepo.Locate(f.RepoPath); !errors.As(err, &other) {
		return ""
	}
	return fmt.Sprintf("Its .git leads into the Git folder of %s, and MCPScope does not write into another repository. To connect this folder itself, remove its .git and run `git init` there.", words.Path(other.Folder))
}

// lostRepository says how to bring a worktree back whose repository somebody moved, or "".
func (f *folder) lostRepository() string { return renderer.LostRepository(f.RepoPath) }

// canOnlyLook reports whether a folder outside Git has servers that a read-only connect would show.
// Below a home folder that is in Git, a connect takes the folder for a part of that one.
func (f *folder) canOnlyLook() bool {
	_, err := gitrepo.Locate(f.RepoPath)
	return errors.Is(err, gitrepo.ErrNotGit) && !scanner.HoldsHome(f.RepoPath) && len(f.handled)+len(f.kept) > 0
}
