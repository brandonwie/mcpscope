package renderer

import (
	"bytes"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/brandonwie/mcpscope/internal/gitrepo"
	"github.com/brandonwie/mcpscope/internal/manifest"
	"github.com/brandonwie/mcpscope/internal/scanner"
	"github.com/brandonwie/mcpscope/internal/words"
)

// trial is a repository as it is after a command, for wayOut. A pass over it changes nothing.
type trial struct {
	reconciler
	before    *reconciler
	whole     bool                           // the command connects the main folder in the place of a part of it
	dirs      []string                       // the folders of the repository after the command
	found     map[string]map[string]exposure // by folder and agent, before the command
	committed bool                           // the last commit has one of these files
}

// wayOut finds the command after which Git sees the access token in no config file of the repository, and says what
// else it does. It is one for all folders, because connecting again changes nothing as long as one file is in the way.
// What somebody added to Git stays on the disk.
func (r *reconciler) wayOut() (command, effect string) {
	t := &trial{reconciler: *r, before: r, found: map[string]map[string]exposure{}}
	t.Options = Options{RepoFilter: r.slug, BinaryPath: r.BinaryPath, StateDir: r.StateDir, ClaudeConfigDir: r.ClaudeConfigDir, CodexHome: r.CodexHome,
		DryRun: true, EnsureExclude: true, Takeover: r.Takeover, trial: true, git: map[string]*gitAnswers{}, texts: map[string][]byte{}}
	t.dirs = t.folders()
	rest := t.rest(t.dirs)
	place, err := gitrepo.Locate(r.root)
	if t.whole = err == nil && (t.look(rest) || place.Top != r.root); t.whole && t.ownEntry(place.Main) != "" {
		t.repo.Vendors = nil // The entry of the main folder is enough.
	} else if t.whole {
		t.root, t.repo.Path, t.repo.Worktrees = place.Main, place.Main, "auto"
		t.dirs = t.folders()
	}
	t.look(t.dirs)
	find := finder(t.dirs)
	command = t.untrack(slices.Concat(t.dirs, slices.DeleteFunc(rest, func(dir string) bool { return find(dir) != "" })))
	t.leaveOut()
	refused, cleans, err := t.run()
	for _, a := range refused {
		if strings.Contains(a.Repair, " --vendors ") || strings.HasSuffix(a.Repair, " --shadow") { // MCPScope cannot edit the file
			t.repo.Vendors = slices.DeleteFunc(t.repo.Vendors, func(v string) bool { return v == a.Vendor })
		} else if strings.HasSuffix(a.Repair, "--takeover-foreign") {
			t.Takeover = true
		}
	}
	if len(refused) > 0 && err == nil { // what was in the way is not any more
		t.texts = map[string][]byte{}
		_, _, err = t.run()
	}
	says := []string{t.does()}
	if err == nil {
		says = slices.Insert(says, 0, t.byHand())
	}
	if t.committed {
		says = append(says, "Commit the removal afterwards. Git then no longer has the file for anybody.")
	}
	effect = strings.Join(slices.DeleteFunc(says, func(s string) bool { return s == "" }), " ")
	switch flags := t.flags(); {
	case len(t.repo.Vendors) == 0:
		return command + "mcpscope remove-repo " + r.slug + " --clean", effect
	case t.whole:
		return command + "mcpscope remove-repo " + r.slug + " --clean && mcpscope adopt " + ShellPath(t.root) + flags, effect
	case command+flags == "" && !cleans: // it can only look again
		return "mcpscope render --repo " + r.slug, effect
	default:
		return command + strings.TrimSpace("mcpscope adopt "+ShellPath(r.root)+" "+r.chosen(flags)+strings.TrimSpace(flags)), effect
	}
}

// look finds the exposed files in some folders, and reports whether there are any.
func (t *trial) look(dirs []string) (any bool) {
	for _, dir := range dirs {
		if t.found[dir] == nil {
			t.found[dir] = t.before.exposures(dir)
		}
		any = any || len(t.found[dir]) > 0
	}
	return any
}

// untrack returns the commands that take the exposed files out of Git. The trial has the answers of Git after them.
func (t *trial) untrack(dirs []string) (command string) {
	for _, dir := range dirs {
		var added []string
		verb := " rm --cached -f "
		for _, v := range sortedKeys(t.found[dir]) {
			e := t.found[dir][v]
			added = append(added, e.added...)
			if t.committed = t.committed || e.committed; e.unwatched {
				verb = " update-index --force-remove -- " // git rm refuses such a file
			}
		}
		if len(added) > 0 {
			command += "git -C " + ShellPath(dir) + verb + strings.Join(added, " ") + " && "
		}
		now := t.before.askGit(dir)
		now.open.Wait()
		t.git[dir] = &gitAnswers{index: now.index, asked: now.asked, sharedErr: now.sharedErr, seen: now.seen, unhidden: now.unhidden, seenErr: now.seenErr,
			shared: slices.DeleteFunc(slices.Clone(now.shared), func(file string) bool { return slices.Contains(added, ShellPath(file)) })}
	}
	return command
}

// leaveOut takes the agents out that cannot have their file in every folder. Claude Code has another place for its
// servers.
func (t *trial) leaveOut() {
	inTheWay := func(v string) bool {
		return slices.ContainsFunc(t.dirs, func(dir string) bool { return t.git[dir].seen[v] != "" || t.git[dir].shares(v) })
	}
	t.repo.ClaudeLocalFallback = t.repo.ClaudeLocalFallback || slices.Contains(t.repo.Vendors, "claude") && inTheWay("claude")
	t.repo.Vendors = slices.DeleteFunc(slices.Clone(t.repo.Vendors), func(v string) bool { return v != "claude" && inTheWay(v) })
}

// run does with the files what the command does, except that it writes nothing. It returns what MCPScope may not
// write, and whether it takes something out of the files of the agents that leave.
func (t *trial) run() (refused []Action, cleans bool, err error) {
	leave := Agents // remove-repo takes out everything
	if !t.whole {
		leave = slices.DeleteFunc(slices.Clone(Agents), func(v string) bool { return slices.Contains(t.repo.Vendors, v) })
	}
	cleaned, err := CleanAgents(t.m, t.slug, leave, t.Options)
	if err != nil {
		return nil, false, err
	}
	written, err := Render(t.connected(), t.Options)
	if err != nil {
		return nil, false, err
	}
	return slices.DeleteFunc(written.Actions, func(a Action) bool { return !a.refused() }),
		slices.ContainsFunc(cleaned.Actions, func(a Action) bool { return a.Status == "would_update" }), nil
}

// connected returns the settings after connecting again. That takes in the remote servers without a key that the
// person has in the folder. MCPScope needs their names from then on, so their entries are in its way: see pickServers
// in package migrate.
func (t *trial) connected() *manifest.Manifest {
	m, repo := *t.m, t.repo
	m.Servers, repo.Servers = map[string]manifest.ServerConfig{}, map[string]manifest.ServerToggle{}
	maps.Copy(m.Servers, t.m.Servers)
	maps.Copy(repo.Servers, t.repo.Servers)
	m.Repos = maps.Clone(t.m.Repos)
	m.Repos[t.slug] = repo
	for _, v := range Agents {
		text, _ := os.ReadFile(filepath.Join(t.root, agentFiles[v][0]))
		entries, _ := scanner.Entries(v, text)
		for _, s := range scanner.ExtractJSONServerMap(entries) {
			known, there := m.Servers[s.Name]
			if s.Disabled || s.HasInlineSecrets || s.SuggestedAuthTier != "broker" || there && (!known.UsesDaemonProxy() || known.URL != s.URL) {
				continue
			}
			if !there {
				m.Servers[s.Name] = manifest.ServerConfig{Transport: "http", URL: s.URL, BrokerID: s.Name, AuthTier: "broker"}
				if m.Validate() != nil {
					delete(m.Servers, s.Name)
					continue
				}
			}
			if _, listed := repo.Servers[s.Name]; !listed {
				repo.Servers[s.Name] = manifest.ServerToggle{Enabled: true}
			}
		}
	}
	return &m
}

// byHand names the entries with the access token that stay in a file which Git still sees. MCPScope did not write
// them, or it cannot edit the file.
func (t *trial) byHand() string {
	var left []string
	token := t.accessToken()
	for _, dir := range sortedKeys(t.found) {
		for _, v := range sortedKeys(t.found[dir]) {
			path := filepath.Join(dir, agentFiles[v][0])
			if t.found[dir][v].rule == "" || !t.hasInside(path, token) {
				continue
			}
			var names []string
			for name, entry := range (receipt{Vendor: v}).entries(path) {
				if !pointsHere(t.m, name, entry.value) && bytes.Contains(encodeNoEscape(entry.value), []byte(token)) {
					names = append(names, name)
				}
			}
			if slices.Sort(names); len(names) == 0 {
				names = []string{"its entries"}
			}
			left = append(left, inWords(names)+" out of "+Tilde(path))
		}
	}
	if len(left) == 0 {
		return ""
	}
	return "MCPScope cannot take " + inWords(left) + ", so do that by hand first."
}

// does says what else the command changes.
func (t *trial) does() string {
	var gone []string
	ruled := false // a rule is the reason
	for _, v := range t.before.repo.Vendors {
		if !slices.Contains(t.repo.Vendors, v) {
			gone = append(gone, words.Agent(v))
			ruled = ruled || slices.ContainsFunc(t.dirs, func(dir string) bool { return strings.Contains(t.git[dir].seen[v], " rule ") })
		}
	}
	does := ""
	switch {
	case len(t.repo.Vendors) == 0:
		does, gone = "disconnects "+t.slug, []string{t.slug}
	case t.whole && t.root != t.before.root:
		if does = "connects all of " + Tilde(t.root) + " instead of " + Tilde(t.before.root); len(gone) > 0 {
			does += ", without " + inWords(gone)
		}
	case len(gone) > 0:
		does = "takes " + inWords(gone) + " out of " + t.slug
	}
	if t.Takeover && !t.before.Takeover {
		if does != "" {
			does += " and "
		}
		does += "replaces entries that MCPScope did not write, after a backup"
	}
	if does == "" {
		return ""
	}
	does = "The command " + does + "."
	if ruled && len(gone) > 1 {
		does += " To keep them, take the rules out instead."
	} else if ruled {
		does += " To keep it, take that rule out instead."
	}
	return does
}

// flags are for the adoption in the command.
func (t *trial) flags() (flags string) {
	on := slices.DeleteFunc(sortedKeys(t.repo.Servers), func(name string) bool { return !t.repo.Servers[name].Enabled })
	if t.whole && len(on) > 0 {
		flags += " --servers " + strings.Join(on, ",")
	}
	if t.whole || len(t.repo.Vendors) < len(t.before.repo.Vendors) {
		flags += " --vendors " + strings.Join(t.repo.Vendors, ",")
	}
	if t.Takeover {
		flags += " --takeover-foreign"
	}
	if t.repo.ClaudeLocalFallback && (t.whole || t.before.Fallback || !t.before.repo.ClaudeLocalFallback) {
		flags += " --claude-local-fallback"
	}
	return flags
}
