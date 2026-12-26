package audit

import (
	"cmp"
	"fmt"
	"slices"
	"strings"

	"github.com/brandonwie/mcpscope/internal/gitrepo"
	"github.com/brandonwie/mcpscope/internal/scanner"
	"github.com/brandonwie/mcpscope/internal/words"
)

const b3Note = " B3 also manages this repository. It can write its own files again, unless you turn this repository off in B3 too."

// advise says what the folder is and what to do with it. It never recommends what connect refuses:
// a subfolder, a linked worktree, a folder outside Git, the home folder, or a connected folder again.
func (f *folder) advise() {
	f.RequiresTakeover = f.b3 || f.direct || f.own
	f.CanAdoptSafe = !f.b3 && f.shared["claude"] == "" && f.inWay == "" && f.instead == "" && f.inGitRoot()
	f.MigrationState, f.RecommendedAction, f.Explanation = f.classify()
	aboutB3 := f.b3 || f.b3Elsewhere
	switch {
	case f.InManifest:
		f.RecommendedAction, f.Explanation = "none", f.connected()
		if f.canConnect() {
			f.RecommendedAction = "verify"
		}
	case f.instead != "":
		f.RecommendedAction, f.Explanation = "none", f.instead
		if f.canOnlyLook() {
			f.RecommendedAction = "track_only"
			f.Explanation += " You can also connect this folder read only to look at its servers."
		}
	case f.inWay != "":
		f.RecommendedAction, f.Explanation = "none", "MCPScope cannot connect this folder yet. "+f.inWay
	case f.MigrationState == "foreign_managed":
		aboutB3 = false // the text says it already
	}
	if aboutB3 {
		f.Explanation += b3Note
	}
	f.Explanation += f.unread()
}

// classify judges the files of a folder as if it was not connected.
func (f *folder) classify() (state, action, text string) {
	switch {
	case len(f.twice)+len(f.project) > 0:
		state, action, text = "shadowed", "adopt_with_backup", f.twiceText()+" Connect with a backup."
		if len(f.twice) > 0 {
			text += " Remove the global copies only if no other repository needs them."
		}
	case f.b3:
		state, action = "foreign_managed", "track_only"
		text = "B3 writes these files again and again. Connect read only to look at them, or connect with a backup if you move this repository away from B3."
	case len(f.shared) > 0 && !f.direct && !f.own && !f.proxied:
		state, action = "tracked_only", "adopt"
		text = "The MCP settings are part of the repository in Git, and MCPScope does not change shared files."
		if f.shared["claude"] != "" {
			action = "track_only"
			text += " Connect read only to look at them."
		} else {
			text += " You can connect the other agents."
		}
	case f.direct || f.own:
		state, action = "unmanaged_direct", "adopt_with_backup"
		text = "There are MCP settings here already, so MCPScope makes a backup first."
	case f.proxied && f.ours:
		state, action = "proxied", "adopt"
		text = "The config files point to MCPScope, but this folder is not connected. Connect it, so that MCPScope keeps them up to date."
	default:
		state, action, text = "clean", "adopt", "Nothing is in the way. You can connect it."
	}
	return state, action, text + f.plan() + f.leftOut() + f.asideText()
}

// connected describes a folder that is in MCPScope's list. Connecting it once more is never the
// advice: that would change its agents and switches, or make it read only.
func (f *folder) connected() string {
	switch {
	case scanner.HoldsHome(f.RepoPath):
		return fmt.Sprintf("%s is your home folder. Its settings belong to all your projects, so disconnect it with: `mcpscope remove-repo %s --clean`.", f.Slug, f.Slug)
	case len(f.repo.Vendors) == 0:
		return f.Slug + " is already connected read only. MCPScope changes no files here."
	case f.GitRoot == "" && f.borrowed() != "":
		return f.Slug + " is connected, but its folder is not a repository of its own. " + f.borrowed()
	case f.GitRoot == "" && f.lostRepository() != "":
		return f.Slug + " is connected, but its repository is not in its old place any more. " + f.lostRepository()
	case f.GitRoot == "" && gitrepo.Bare(f.RepoPath) != "":
		return fmt.Sprintf("%s is connected, but its folder is a bare Git repository, so no agent works in it. Disconnect it with: `mcpscope remove-repo %s --clean`.", f.Slug, f.Slug)
	case f.GitRoot == "":
		return fmt.Sprintf("%s is connected, but its folder has no Git repository of its own, so MCPScope cannot write its files. Run `git init` there and at once `mcpscope render --repo %s`, "+
			"which hides the files with the access token from Git. Or disconnect it.", f.Slug, f.Slug)
	case !f.inGitRoot():
		return fmt.Sprintf("%s is connected, but it is only a part of the repository %s. Disconnect it and connect that folder instead.", f.Slug, words.Path(f.MainWorktree))
	}
	text := f.Slug + " is already connected. "
	switch {
	case f.inWay != "":
		text += "But MCPScope cannot update its files. " + f.inWay
	case f.linked != "":
		text += fmt.Sprintf("But %s is a link now, and MCPScope does not write through links. Let MCPScope replace it after a backup: `%s`.", f.linked, f.command())
	case len(f.stops) > 0:
		text += "But Codex does not start here because of " + strings.Join(f.stops, ", ") + "."
	case len(f.around) > 0:
		text += "But agents still go around MCPScope with " + names(f.around) + "."
	case len(f.wrong) > 0:
		text += "But these entries belong to another repository or server: " + names(f.wrong) + "."
	case len(f.lost) > 0:
		text += fmt.Sprintf("But the entries of MCPScope are missing in: %s. Write them again with `mcpscope render --repo %s`.", words.Some(f.lost), f.Slug)
	case len(f.twice)+len(f.project) > 0:
		text += f.twiceText()
	case len(f.refused) > 0:
		text += "But Codex cannot use " + strings.Join(f.refused, ", ") + " here."
	case f.proxied:
		text += allFine
	default:
		text += "None of its servers goes through MCPScope."
	}
	return text + f.leftOut() + f.asideText()
}

// twiceText names the servers that agents also get from somewhere else.
func (f *folder) twiceText() string {
	text := ""
	if len(f.twice) > 0 {
		text = "Also in your global agent settings: " + names(f.twice) + ". "
	}
	if len(f.project) > 0 {
		text += "Also in Claude Code's own entry for this folder: " + names(f.project) + ". "
	}
	return text + "Agents could load a server twice or go around MCPScope."
}

// asideText names the servers that agents get only from somewhere else.
func (f *folder) asideText() string {
	if len(f.aside) == 0 {
		return ""
	}
	return " Agents also get servers around MCPScope, from their own settings: " + names(f.aside) + "."
}

// plan names what connecting takes over, and what it leaves alone.
func (f *folder) plan() string {
	text := ""
	if len(f.handled) > 0 {
		text = " MCPScope will handle: " + names(f.handled) + "."
	}
	if len(f.kept) > 0 {
		var kept []string
		for _, name := range sortedNames(f.kept) {
			kept = append(kept, name+" ("+f.kept[name]+")")
		}
		text += " Stays as it is: " + strings.Join(kept, ", ") + "."
	}
	if len(f.gone) > 0 {
		text += " MCPScope does not have these servers any more, so connecting removes their entries: " + names(f.gone) + "."
	}
	return text
}

// leftOut names the agents whose settings are shared in Git, and the choice for Claude Code.
func (f *folder) leftOut() string {
	text := ""
	for _, agent := range sortedNames(f.shared) {
		if agent == "claude" {
			text += fmt.Sprintf(" MCPScope does not change %s, because it is shared in Git. %s", f.shared[agent], f.chooseForClaude())
		} else {
			text += fmt.Sprintf(" %s is left out, because %s is shared in Git.", words.Agent(agent), f.shared[agent])
		}
	}
	return text
}

// unread names the files that nobody can read and that are not in the way. Their servers are
// missing in the review.
func (f *folder) unread() string {
	var files []string
	for _, s := range append(slices.Clone(f.Sources), f.globals...) {
		file := inFolder(f.RepoPath, s.ConfigPath)
		if s.ParseError != "" && !strings.Contains(f.inWay, file) {
			files = append(files, fmt.Sprintf("%s (%s)", file, s.ParseError))
		}
	}
	if len(files) == 0 {
		return ""
	}
	return " MCPScope cannot read " + words.Some(files) + ", so the servers in there are missing here."
}

func names[V any](set map[string]V) string { return strings.Join(sortedNames(set), ", ") }

// canConnect reports whether connecting this folder, now or again, changes its files.
func (f *folder) canConnect() bool {
	if f.InManifest {
		return len(f.repo.Vendors) > 0 && f.inGitRoot() && !scanner.HoldsHome(f.RepoPath)
	}
	return f.instead == ""
}

// command connects the folder, or connects it again to repair it. It always allows to replace
// files, because the reader has just seen the review, and there is a backup. It has every option
// without which it would fail, or would add an agent that the user left out.
func (f *folder) command(flags ...string) string {
	if f.shared["claude"] != "" || f.repo.ClaudeLocalFallback {
		flags = append(flags, "--claude-local-fallback")
	}
	if n := len(f.repo.Vendors); n > 0 && n < len(ownFiles) {
		flags = append(flags, "--vendors "+strings.Join(f.repo.Vendors, ","))
	}
	return strings.Join(append([]string{"mcpscope adopt", words.ShellPath(f.RepoPath), "--takeover-foreign"}, flags...), " ")
}

// repair says how MCPScope repairs something in this folder. Where it writes nothing, only the
// user can do that.
func (f *folder) repair(what string, flags ...string) string {
	if !f.canConnect() {
		return "Remove the entry by hand if you do not need it."
	}
	if first := cmp.Or(f.inWay, f.clash); first != "" {
		what = first + " Then: " + what
	}
	return what + f.command(flags...)
}

// leaveOut is the way to connect without an agent whose file is in the way.
func (f *folder) leaveOut(agent string) string {
	others := slices.DeleteFunc(f.agents(), func(a string) bool { return a == agent })
	command := "mcpscope adopt " + words.ShellPath(f.RepoPath)
	if len(others) == 0 {
		return "connect read only: `" + command + " --shadow`."
	}
	command += " --takeover-foreign --vendors " + strings.Join(others, ",")
	if f.shared["claude"] != "" && agent != "claude" {
		command += " --claude-local-fallback"
	}
	return fmt.Sprintf("connect without %s: `%s`.", words.Agent(agent), command)
}

// chooseForClaude explains the two ways to connect while Git shares the file of Claude Code.
func (f *folder) chooseForClaude() string {
	return fmt.Sprintf("Give Claude Code its servers through your own settings: `%s`. Or %s", f.command(), f.leaveOut("claude"))
}
