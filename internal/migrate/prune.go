package migrate

import (
	"errors"
	"fmt"
	"os"
	"slices"
	"strings"

	"github.com/brandonwie/mcpscope/internal/audit"
	"github.com/brandonwie/mcpscope/internal/manifest"
	"github.com/brandonwie/mcpscope/internal/renderer"
	"github.com/brandonwie/mcpscope/internal/words"
)

// pruning is what --prune-global takes out of one global agent config.
type pruning struct {
	path, agent string
	entries     []EntryRef
	losers      []string // other connected repositories that do not get them from MCPScope
}

// planPrune finds the remote servers that the connected agents also get from their global
// settings, although MCPScope answers for them in this repository. Only these are removed, and
// the report and the question name every one of them.
func (c *connection) planPrune() error {
	if !c.PruneGlobal || c.ShadowOnly {
		return nil
	}
	c.m.Repos[c.folder.Name] = c.repo
	folders := renderer.Folders(c.m, c.folder.Name)
	seen := map[string]bool{}
	for _, src := range c.found.GlobalSources {
		file := realPath(src.ConfigPath) // one agent can have two paths to the same file
		if seen[file] || !slices.Contains(c.repo.Vendors, src.Vendor) {
			continue
		}
		seen[file] = true
		raw, err := os.ReadFile(src.ConfigPath)
		if err != nil {
			return c.cannotPrune(src, err)
		}
		g, err := parseGlobal(src.ConfigPath, raw)
		if err != nil {
			return c.cannotPrune(src, err)
		}
		p := pruning{path: src.ConfigPath, agent: src.Vendor}
		var twice []string
		for _, e := range g.entries() {
			ownFolder := len(e.Object) == 1 || slices.Contains(folders, e.Object[1])
			if !ownFolder || !c.answersFor(e, src.Vendor) {
				continue
			}
			if g.twice(e.EntryRef) {
				twice = append(twice, e.Name)
				continue
			}
			p.entries = append(p.entries, e.EntryRef)
			c.rep.PrunedGlobal = append(c.rep.PrunedGlobal, p.label(e.EntryRef))
			if options := e.server().Options; len(options) > 0 {
				c.rep.Notes = append(c.rep.Notes, words.LostSettings(e.Name, src.ConfigPath, options))
			}
			if len(e.Object) == 1 {
				p.losers = append(p.losers, c.losers(e, src.Vendor)...)
			}
		}
		if len(p.entries) > 0 {
			c.prune = append(c.prune, p)
		}
		if len(twice) > 0 {
			c.rep.Notes = append(c.rep.Notes, fmt.Sprintf("%s: %s. Until then they stay.", renderer.Tilde(src.ConfigPath), renderer.TwiceReason(twice)))
		}
	}
	slices.Sort(c.rep.PrunedGlobal)
	return nil
}

// cannotPrune names a global config that MCPScope cannot take servers out of, and the ways on.
func (c *connection) cannotPrune(src audit.ScopeSource, err error) error {
	file := renderer.Action{Vendor: src.Vendor, Path: src.ConfigPath, Status: "refused_foreign"}
	switch {
	case errors.Is(err, os.ErrPermission):
		file.Detail, file.Repair = "MCPScope may not read this file", renderer.OpenCommand(src.ConfigPath)
	case src.ParseError != "":
		file.Detail = "it has a mistake (" + src.ParseError + ")"
	default: // Codex reads forms that MCPScope cannot edit
		file.Detail = "Write each server below its own line [mcp_servers.<name>], because MCPScope cannot edit another form (" + err.Error() + ")"
	}
	c.rep.BlockedFiles = append(c.rep.BlockedFiles, fileNote(file))
	refused := renderer.Report{Actions: []renderer.Action{file}}
	return fmt.Errorf("%w\nOr connect without --prune-global. Then the servers in that file stay", refused.RefusedError())
}

// answersFor reports whether a global entry is a remote server that MCPScope gives this agent in
// the repository.
func (c *connection) answersFor(e globalEntry, agent string) bool {
	s := e.server()
	return s.Transport == "http" && !s.Disabled && !s.AlreadyBrokered &&
		c.gives(c.repo, agent, e, func(manifest.ServerToggle) bool { return true })
}

// gives reports whether an agent has a server of MCPScope in a repository that stands for a global
// entry. Only a project entry is replaced by name when the folder connects.
// A global entry with the same name can lead to a different server.
func (c *connection) gives(repo manifest.RepoConfig, agent string, e globalEntry, counts func(manifest.ServerToggle) bool) bool {
	address := e.server().URL
	for name, toggle := range repo.Servers {
		srv := c.m.Servers[name]
		if srv.UsesDaemonProxy() && srv.AllowsVendor(agent) && counts(toggle) &&
			(len(e.Object) > 1 && name == e.Name || urlsEquivalent(srv.URL, address)) {
			return true
		}
	}
	return false
}

// losers returns the other connected repositories where an agent has a server only from its global
// config.
func (c *connection) losers(e globalEntry, agent string) (slugs []string) {
	on := func(toggle manifest.ServerToggle) bool { return toggle.Enabled }
	for _, slug := range sortedKeys(c.before.Repos) {
		repo := c.before.Repos[slug]
		if slug != c.folder.Name && !(slices.Contains(repo.Vendors, agent) && c.gives(repo, agent, e, on)) {
			slugs = append(slugs, slug)
		}
	}
	return slugs
}

func (p pruning) label(e EntryRef) string {
	if len(e.Object) > 1 {
		return p.path + "#project:" + e.Name
	}
	return p.path + ":" + e.Name
}

// pruneRisk names every server and file that --prune-global changes, and who else loses the servers.
func (c *connection) pruneRisk() Risk {
	var everywhere, here, losers []string
	servers := 0
	for _, p := range c.prune {
		var global, own []string
		for _, e := range p.entries {
			if len(e.Object) == 1 {
				global = append(global, e.Name)
			} else if !slices.Contains(own, e.Name) { // a worktree can have the same one
				own = append(own, e.Name)
			}
		}
		if servers += len(global); len(global) > 0 {
			everywhere = append(everywhere, inWords(global)+" from "+renderer.Tilde(p.path))
		}
		losers = append(losers, p.losers...)
		if len(own) > 0 {
			here = append(here, inWords(own)+" from Claude Code's own entry for this folder in "+renderer.Tilde(p.path))
		}
	}
	text := ""
	if len(everywhere) > 0 {
		text = "This removes " + inWords(everywhere) + ". Every other repository loses that too, unless it is on there in MCPScope."
		if slices.Sort(losers); len(losers) > 0 {
			text += map[bool]string{true: " It is not on in ", false: " Not all of them are on in "}[servers == 1] + inWords(slices.Compact(losers)) + "."
		}
	}
	if len(here) > 0 {
		text = strings.TrimSpace(text + map[bool]string{true: " It also removes ", false: "This removes "}[text != ""] + inWords(here) + ".")
	}
	return Risk{"prune", text}
}

// inWords joins names for a sentence.
func inWords(names []string) string {
	if len(names) < 2 {
		return strings.Join(names, "")
	}
	return strings.Join(names[:len(names)-1], ", ") + " and " + names[len(names)-1]
}

// pruneGlobals removes the entries of the plan. One that changed since the plan stays.
func (c *connection) pruneGlobals() error {
	pruned := []string{}
	for _, p := range c.prune {
		var gone []string
		err := c.backup.editGlobal(p.path, func(now []byte) ([]byte, error) {
			gone = nil
			g, err := parseGlobal(p.path, now)
			if err != nil {
				return nil, err
			}
			there := g.byKey()
			for _, e := range p.entries {
				now := there[e.key()]
				if now.leadsToMCPScope() { // writeFiles put the one of MCPScope in its place
					gone = append(gone, p.label(e))
				}
				if now.SHA256 != e.SHA256 || g.twice(e) {
					continue
				}
				if err := g.drop(e); err != nil {
					return nil, err
				}
				gone = append(gone, p.label(e))
			}
			return g.bytes(), nil
		})
		if err != nil {
			return renderer.FileError(p.path, err)
		}
		pruned = append(pruned, gone...)
	}
	slices.Sort(pruned)
	c.rep.PrunedGlobal = pruned
	return nil
}
