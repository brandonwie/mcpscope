package main

import (
	"errors"
	"flag"
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/brandonwie/mcpscope/internal/audit"
	"github.com/brandonwie/mcpscope/internal/manifest"
	"github.com/brandonwie/mcpscope/internal/migrate"
	"github.com/brandonwie/mcpscope/internal/renderer"
)

// agentsReport is what `agents --json` prints.
type agentsReport struct {
	Repo     string           `json:"repo"`
	Agents   []string         `json:"agents"`
	Added    []string         `json:"added"`
	Removed  []string         `json:"removed"`
	Render   *renderer.Report `json:"render"`
	BackupID string           `json:"backup_id"` // "" when the opposite command takes the change back

	before *manifest.Manifest // the settings before the change
}

func setupAgents(fs *flag.FlagSet) action {
	path := manifestFlag(fs)
	repo := repoFlag(fs, "show or change this")
	asJSON := jsonFlag(fs)
	return func(args []string) error {
		agents, err := parseAgents(args)
		if err != nil {
			return err
		}
		r := &agentsReport{Added: []string{}, Removed: []string{}, Render: &renderer.Report{Actions: []renderer.Action{}}}
		var m *manifest.Manifest
		work := func() (err error) {
			if m, err = loadManifest(*path); err != nil {
				return err
			}
			// A worktree can get or lose its own connection while this command waits for the lock.
			if r.Repo, err = findRepo(m, *repo); err != nil {
				return err
			}
			r.Agents = append([]string{}, m.Repos[r.Repo].Vendors...)
			if len(agents) == 0 {
				return nil
			}
			return r.change(m, *path, agents)
		}
		if len(agents) == 0 {
			err = work()
		} else if err = manifest.WithLock(*path, work); err == nil {
			tellServiceAfter(*path, manifest.DefaultStateDir(), r.BackupID)
		}
		if *asJSON && (err == nil || r.Render.Refused) {
			if e := printJSON(r); err == nil {
				err = e
			}
		}
		if err != nil || *asJSON {
			return err
		}
		if r.before != nil {
			if m, err = loadManifest(*path); err != nil {
				return err
			}
		}
		r.print(m, len(agents) > 0)
		if r.before == nil {
			sayUnfinished(manifest.DefaultStateDir(), *path, foldersOf(m, r.Repo)...)
		}
		return nil
	}
}

// parseAgents reads the agents of a command line. People write them with spaces or with commas.
func parseAgents(args []string) ([]string, error) {
	agents, err := agentList(strings.Join(args, " "))
	if err != nil {
		return nil, err
	}
	for _, agent := range agents {
		if slices.Contains(allAgents, agent) {
			continue
		}
		hint := didYouMean(agent, allAgents)
		for _, id := range allAgents {
			if strings.EqualFold(agent, id) || strings.EqualFold(agent, agentName(id)) {
				hint = fmt.Sprintf(". Did you mean %q?", id)
			}
		}
		if hint == "" {
			hint = "."
		}
		return nil, usagef("MCPScope writes no config files for %q%s It knows %s", agent, hint, inWords(allAgents))
	}
	slices.Sort(agents)
	return slices.Compact(agents), nil
}

// agentList splits a list of agents, which can be empty. An agent that is not in the list loses its servers. So the
// list has no gap, such as in "claude," from a script whose variable is not set.
func agentList(text string) (agents []string, err error) {
	if text == "" {
		return nil, nil
	}
	for _, part := range strings.Split(text, ",") {
		names := strings.Fields(part)
		if len(names) == 0 {
			return nil, usagef("an agent is missing in the list %q. MCPScope knows %s", text, inWords(allAgents))
		}
		agents = append(agents, names...)
	}
	return agents, nil
}

// change gives the servers of the repository to exactly these agents.
func (r *agentsReport) change(m *manifest.Manifest, path string, agents []string) error {
	repo := m.Repos[r.Repo]
	if err := noAgents(m, r.Repo); err != nil {
		return err
	}
	added, removed := except(agents, repo.Vendors), except(repo.Vendors, agents)
	if len(added)+len(removed) == 0 {
		return nil
	}
	rep, id, err := migrate.SetAgents(m, path, manifest.DefaultStateDir(), r.Repo, agents)
	if errors.Is(err, renderer.ErrRefused) && rep != nil { // without a report the change had begun, and the error says how that ended
		r.Render = rep
		return agentsInTheWay(r.Repo, repo.Path, agents, rep)
	}
	if err != nil {
		return err
	}
	r.Agents, r.Added, r.Removed, r.Render, r.BackupID, r.before = agents, added, removed, rep, id, m
	return nil
}

// except returns the words of a list that another list does not have. It is never nil, because JSON
// shows it.
func except(list, other []string) []string {
	return append([]string{}, slices.DeleteFunc(slices.Clone(list), func(word string) bool { return slices.Contains(other, word) })...)
}

// agentsInTheWay names the files that keep agents from coming, and the ways to go on: without these
// agents, or by connecting the repository again.
func agentsInTheWay(slug, folder string, agents []string, rep *renderer.Report) error {
	lines, rest, flags := []string{"MCPScope may not change these config files, so nothing changed:"}, agents, ""
	for _, a := range rep.Actions {
		if !refused(a) {
			continue
		}
		line := fmt.Sprintf("  %s: %s.", tilde(a.Path), a.Detail)
		if a.Repair != "" && !strings.HasPrefix(a.Repair, "mcpscope ") {
			line += " " + a.Advice()
		}
		lines = append(lines, line)
		rest = except(rest, []string{a.Vendor})
		for _, flag := range []string{" --takeover-foreign", " --claude-local-fallback"} {
			if strings.Contains(a.Repair, flag) && !strings.Contains(flags, flag) {
				flags += flag
			}
		}
	}
	if len(rest) > 0 {
		lines = append(lines, fmt.Sprintf("To leave %s out: mcpscope agents %s --repo %s", agentsInWords(except(agents, rest)), strings.Join(rest, " "), slug))
	}
	again := fmt.Sprintf("mcpscope adopt %s --vendors %s%s", shellPath(folder), strings.Join(agents, ","), flags)
	if strings.Contains(flags, "takeover") {
		lines = append(lines, "To let MCPScope write them, after a backup: "+again)
	} else if flags != "" {
		lines = append(lines, "To use your own Claude Code settings instead of the shared file: "+again)
	}
	return errors.New(strings.Join(lines, "\n"))
}

// print says which agents get the servers, and what a change did.
func (r *agentsReport) print(m *manifest.Manifest, asked bool) {
	changed := len(r.Added)+len(r.Removed) > 0
	switch {
	case len(r.Agents) == 0:
		say("%s\n", noAgents(m, r.Repo))
		return
	case asked && !changed:
		say("%s has exactly these agents already, so nothing changed.\n", r.Repo)
		return
	}
	say("%s %s the servers of %s.", agentsInWords(r.Agents), oneOrMany(r.Agents, "gets", "get"), r.Repo)
	if others := except(allAgents, r.Agents); len(others) > 0 {
		say(" %s %s not.", agentsInWords(others), oneOrMany(others, "does", "do"))
	}
	say("\n")
	if !changed {
		say("To choose, name all that should get them: mcpscope agents %s --repo %s\n", strings.Join(allAgents, " "), r.Repo)
		return
	}
	trust, ready := "", r.Added
	if slices.Contains(r.Added, "codex") {
		trust = audit.LoadCodexTrust().Of(m.Repos[r.Repo])
	}
	if noTrust[trust] != "" {
		ready = except(ready, []string{"codex"})
	}
	if len(ready) > 0 {
		say("  %s can use them in new sessions.\n", agentsInWords(ready))
	}
	if len(r.Removed) > 0 {
		say("  %s %s them in new sessions.", agentsInWords(r.Removed), oneOrMany(r.Removed, "loses", "lose"))
		if !slices.ContainsFunc(r.Render.Actions, func(a renderer.Action) bool { return a.Status == "lost" }) { // it names those that do not
			say(" %s own servers stay.", oneOrMany(r.Removed, "Its", "Their"))
		}
		say("\n")
	}
	repo := m.Repos[r.Repo]
	for _, agent := range r.Added {
		closed := slices.DeleteFunc(slices.Sorted(maps.Keys(repo.Servers)), func(name string) bool {
			return !repo.Servers[name].Enabled || m.Servers[name].AllowsVendor(agent)
		})
		if len(closed) > 0 {
			say("  %s does not get %s. Only other agents can use %s.\n", agentName(agent), inWords(closed), oneOrMany(closed, "it", "them"))
		}
	}
	r.printOpened(m)
	for _, a := range r.Render.Actions {
		switch {
		case a.Status == "skipped_missing" && a.Repo != r.Repo: // its folder is gone
		case a.Status == "kept" && strings.Contains(a.Detail, "so the entries of MCPScope stay in it"):
			say("  But %s still reads %s: %s.\n", agentName(a.Vendor), tilde(a.Path), a.Detail)
		case a.Detail != "":
			say("  %s: %s.\n", tilde(a.Path), a.Detail)
		case a.Repo != r.Repo && a.Status == "updated":
			say("  %s changed too, because %s can use one more server.\n", tilde(a.Path), agentName(a.Vendor))
		}
	}
	sayTrust(r.Repo, trust)
	if r.BackupID != "" {
		say("Undo with: mcpscope restore %s\n", r.BackupID)
	}
	sayStopped(m, r.Repo)
}

// printOpened names the servers that open for an agent that comes. They open in every repository, and
// the command for the opposite does not close them again.
func (r *agentsReport) printOpened(m *manifest.Manifest) {
	for _, name := range slices.Sorted(maps.Keys(m.Servers)) {
		was, now := r.before.Servers[name], m.Servers[name]
		opened := slices.DeleteFunc(slices.Clone(r.Added), func(agent string) bool { return was.AllowsVendor(agent) || !now.AllowsVendor(agent) })
		if len(opened) == 0 {
			continue
		}
		also := ""
		others := slices.DeleteFunc(slices.Sorted(maps.Keys(m.Repos)), func(slug string) bool {
			repo := m.Repos[slug]
			return slug == r.Repo || !repo.Servers[name].Enabled || len(except(opened, repo.Vendors)) == len(opened)
		})
		if len(others) > 0 {
			also = ", also in " + inWords(others)
		}
		say("  %s was only for %s. %s can use it now too%s.\n", name, agentsInWords(was.Vendors), agentsInWords(opened), also)
	}
}

// agentsInWords names agents in a sentence, in the usual order.
func agentsInWords(ids []string) string {
	var names []string
	for _, id := range allAgents {
		if slices.Contains(ids, id) {
			names = append(names, agentName(id))
		}
	}
	return inWords(names)
}

// oneOrMany picks the word that fits the number of names.
func oneOrMany(names []string, one, many string) string {
	if len(names) == 1 {
		return one
	}
	return many
}
