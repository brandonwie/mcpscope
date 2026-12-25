package renderer

import (
	"bytes"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/brandonwie/mcpscope/internal/manifest"
)

// exposure says how Git sees a config file with the access token in it.
type exposure struct {
	added []string // the files that somebody added to Git
	rule  string   // that shows the file, see seenByGit
}

func (e exposure) reason() string {
	if len(e.added) > 0 {
		return "Git tracks this file with the access token of MCPScope in it, so MCPScope does not change it"
	}
	return "Git sees this file with the access token of MCPScope in it, because " + e.rule
}

// exposures finds the config files in a folder in which Git sees the access token. MCPScope writes no such file, but
// version 0.3 did when a rule in .gitignore shows it, and it left the files of an agent that went. And anybody can
// add a file to Git. The keys are agents, also those that the repository does not have.
func (r *reconciler) exposures(wt string) map[string]exposure {
	token, _ := manifest.ReadLocalToken(r.StateDir, r.m.Broker.LocalTokenFile)
	found := map[string]exposure{}
	for _, v := range Agents {
		if token == "" || !hasInside(filepath.Join(wt, agentFiles[v][0]), token) {
			continue
		}
		git := r.askGit(wt)
		git.open.Wait()
		e := exposure{rule: git.seen[v]}
		if slices.Contains(git.shared, agentFiles[v][0]) {
			for _, file := range git.shared {
				if strings.HasPrefix(file+"/", hiddenFiles[v]+"/") {
					e.added = append(e.added, ShellPath(file))
				}
			}
		} else if v == "claude" && r.repo.ClaudeLocalFallback && slices.Contains(r.repo.Vendors, v) {
			continue // Its settings have the servers, so the token leaves this file now.
		}
		if e.rule != "" || len(e.added) > 0 {
			found[v] = e
		}
	}
	return found
}

// hasInside looks into a file, but not behind a link: Git sees only where that leads.
func hasInside(path, token string) bool {
	if fi, err := os.Lstat(path); err != nil || !fi.Mode().IsRegular() {
		return false
	}
	text, _ := os.ReadFile(path)
	return bytes.Contains(text, []byte(token))
}

// tellExposed names these files in the report. first is where the actions for the folder begin.
func (r *reconciler) tellExposed(wt string, first int) {
	if r.clean || r.lock != "" {
		return
	}
	found := r.exposures(wt)
	if r.agents != nil {
		maps.DeleteFunc(found, func(v string, _ exposure) bool { return !slices.Contains(r.agents, v) })
	}
	if len(found) == 0 {
		return
	}
	if r.way == "" {
		r.way = r.wayOut()
	}
	actions := r.report.Actions[first:]
	for i, a := range actions {
		if e, ok := found[a.Vendor]; a.Status == "refused_tracked" {
			if a.Repair, a.Exposed = r.way, ok; ok {
				a.Detail = e.reason()
			}
			actions[i] = a
			delete(found, a.Vendor)
		}
	}
	for _, v := range sortedKeys(found) { // MCPScope does not need these files
		r.report.Actions = append(r.report.Actions, Action{Repo: r.slug, Vendor: v, Path: filepath.Join(wt, hiddenFiles[v]),
			Status: "unchanged", Detail: found[v].reason(), Repair: r.way, Exposed: true})
	}
}

// wayOut returns the command after which Git sees the access token in no config file of the repository. It is one
// for all folders, because connecting again changes nothing as long as one file is in the way. What somebody added
// to Git stays on the disk.
func (r *reconciler) wayOut() string {
	command, without := "", []string{} // the agents that cannot have their file in every folder
	for _, dir := range r.folders() {
		found, git, added := r.exposures(dir), r.askGit(dir), ""
		git.open.Wait()
		for _, v := range sortedKeys(found) {
			for _, file := range found[v].added {
				added += " " + file
			}
		}
		if added != "" {
			command += "git -C " + ShellPath(dir) + " rm --cached -f" + added + " && "
		}
		for _, v := range r.repo.Vendors {
			if git.seen[v] != "" || git.shares(v) && len(found[v].added) == 0 {
				without = append(without, v)
			}
		}
	}
	rest := slices.DeleteFunc(slices.Clone(r.repo.Vendors), func(v string) bool { return v != "claude" && slices.Contains(without, v) })
	if len(rest) == 0 {
		return command + "mcpscope remove-repo " + r.slug + " --clean"
	}
	command += "mcpscope adopt " + ShellPath(r.root)
	if len(rest) < len(r.repo.Vendors) {
		command += " --vendors " + strings.Join(rest, ",")
	}
	if slices.Contains(without, "claude") && !r.repo.ClaudeLocalFallback {
		command += " --claude-local-fallback"
	}
	return command
}
