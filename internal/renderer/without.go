package renderer

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"github.com/brandonwie/mcpscope/internal/manifest"
)

// RenderWithout writes the config files of a repository after a server left all lists. Unlike
// RenderChange it also looks for an entry that an earlier change could not take out, or that is in a
// file that MCPScope does not write any more. left has each entry that stays, and why.
//
// The catalog of after still has the server, because its address there can have another word than its name.
func RenderWithout(before, after *manifest.Manifest, slug, server string, opts Options) (rep *Report, left []Action, err error) {
	found, err := entriesOf(after, slug, server, opts)
	if err != nil {
		return nil, nil, err
	}
	var agents []string
	for _, v := range after.Repos[slug].Vendors {
		has := slices.ContainsFunc(found, func(entry Action) bool { return entry.Vendor == v })
		if has || wanted(before, slug, v) != wanted(after, slug, v) {
			agents = append(agents, v)
		}
	}
	rep = &Report{Actions: []Action{}}
	if len(agents) > 0 {
		write := opts
		write.RepoFilter, write.agents = slug, agents
		if rep, err = Render(after, write); err != nil {
			return rep, nil, err
		}
	}
	for _, entry := range found {
		note, stays := rep.outcome(entry, server)
		stays = stays || entry.Detail != ""
		if stays && note.Detail == "" {
			if note.Detail, err = whyLeft(after, entry, opts); err != nil {
				return rep, nil, err
			}
		}
		if stays && !slices.ContainsFunc(left, func(a Action) bool { return a.Path == note.Path }) {
			left = append(left, note)
		}
	}
	return rep, left, nil
}

// entriesOf finds the entries of a server in the config files that a repository has for all agents:
// those that lead to it in MCPScope, and those that MCPScope wrote.
func entriesOf(m *manifest.Manifest, slug, server string, opts Options) (found []Action, err error) {
	r := lookAt(m, slug, opts)
	if _, _, err := r.loadReceipts(); err != nil {
		return nil, err
	}
	folders := r.folders()
	r.followMoves(folders)
	for _, dir := range folders {
		for _, v := range Agents {
			files := map[string]receipt{filepath.Join(dir, filepath.FromSlash(agentFiles[v][0])): {Vendor: v}}
			if v == "claude" && r.inClaudeSettings(dir) {
				files[settingsKey(ClaudeConfigPath(opts.ClaudeConfigDir), dir)] = receipt{Vendor: v, Folder: dir}
			}
			for _, key := range sortedKeys(files) {
				path, _, _ := files[key].split(key)
				for _, name := range r.holds(files[key], key, server) {
					entry := Action{Repo: slug, Vendor: v, Path: path, Status: "kept"}
					if name != server { // no render takes it out, because it works as long as the server does
						entry.Detail = "the entry " + name + " leads to it too, and MCPScope did not give it this name"
					}
					found = append(found, entry)
				}
			}
		}
	}
	return found, nil
}

// holds returns the names of the entries in a config file that MCPScope wrote for a server, or that lead to
// it in MCPScope. rec and key name the file as a receipt does.
func (r *reconciler) holds(rec receipt, key, server string) (names []string) {
	_, known := r.files[key].Servers[server]
	if entries := rec.entries(key); entries != nil {
		for _, name := range sortedKeys(entries) {
			if known && name == server || pointsHere(r.m, server, entries[name].value) {
				names = append(names, name)
			}
		}
		return names
	}
	// MCPScope cannot read the entries of this file, but its text tells enough.
	path, _, _ := rec.split(key)
	text, _ := os.ReadFile(path)
	name, id := regexp.QuoteMeta(server), regexp.QuoteMeta(r.m.Servers[server].EffectiveBrokerID(server))
	leads := `/mcp/(?:r/` + regexp.QuoteMeta(r.slug) + `/)?s/(?:` + name + `|` + id + `)["/?]|"--server",\s*"` + name + `"`
	entry := `"` + name + `"\s*:|\[mcp_servers\.(?:` + name + `|"` + name + `")[.\]]`
	if regexp.MustCompile(leads).Match(text) || known && regexp.MustCompile(entry).Match(text) {
		return []string{server}
	}
	return nil
}

// outcome tells whether an entry stays after what the report says. The reason is the one of the report,
// or empty when that says nothing about the file.
func (r *Report) outcome(entry Action, server string) (note Action, stays bool) {
	kept := regexp.MustCompile(`^kept the .* ` + regexp.QuoteMeta(server) + `(?:,| and )`)
	keeps := func(note string) bool { // a file can have more than one
		names, _, _ := strings.Cut(note, " because ")
		return kept.MatchString(names)
	}
	stays = true
	for _, a := range r.Actions {
		same := a.Vendor == entry.Vendor && SameFolder(a.Path, entry.Path) // Claude Code's settings can be a link
		// A link above the file or the plugin file beside it can be in the way too.
		near := a.Vendor == entry.Vendor && (strings.HasPrefix(entry.Path, a.Path+"/") || a.Path == filepath.Join(filepath.Dir(entry.Path), "plugin.json"))
		switch {
		case (same || near) && a.refused(), same && slices.ContainsFunc(strings.Split(a.Detail, "; "), keeps):
			return a, true
		case same && a.Status != "unchanged":
			stays = false
		}
	}
	return entry, stays
}

// whyLeft says why an entry stays in a file that MCPScope did not look at, in the words of a refusal.
func whyLeft(m *manifest.Manifest, entry Action, opts Options) (string, error) {
	opts.DryRun = true
	rep, err := CleanAgents(m, entry.Repo, []string{entry.Vendor}, opts)
	if err != nil {
		return "", err
	}
	if note, stays := rep.outcome(entry, ""); stays && note.Detail != "" {
		why, _, _ := strings.Cut(note.Detail, ", so the entries of MCPScope stay in it")
		return why, nil
	}
	return fmt.Sprintf("MCPScope does not write this file for %s any more", entry.Repo), nil
}
