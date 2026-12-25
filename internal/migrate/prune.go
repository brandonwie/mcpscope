package migrate

import (
	"fmt"
	"os"
	"slices"
	"strings"

	"github.com/brandonwie/mcpscope/internal/renderer"
)

// pruning is what --prune-global takes out of one global agent config.
type pruning struct {
	path, agent string
	entries     []EntryRef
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
			return err
		}
		g, err := parseGlobal(src.ConfigPath, raw)
		if err != nil {
			return fmt.Errorf("--prune-global cannot change %s: %w", renderer.Tilde(src.ConfigPath), err)
		}
		p := pruning{path: src.ConfigPath, agent: src.Vendor}
		for _, e := range g.entries() {
			ownFolder := len(e.Object) == 1 || slices.Contains(folders, e.Object[1])
			if ownFolder && c.answersFor(e, src.Vendor) {
				p.entries = append(p.entries, e.EntryRef)
				c.rep.PrunedGlobal = append(c.rep.PrunedGlobal, p.label(e.EntryRef))
			}
		}
		if len(p.entries) > 0 {
			c.prune = append(c.prune, p)
		}
	}
	slices.Sort(c.rep.PrunedGlobal)
	return nil
}

// answersFor reports whether a global entry is a remote server that MCPScope gives this agent in
// the repository, under the same name or the same address.
func (c *connection) answersFor(e globalEntry, agent string) bool {
	s := e.server()
	if s.Transport != "http" || s.Disabled || s.AlreadyBrokered {
		return false
	}
	for name := range c.repo.Servers {
		srv := c.m.Servers[name]
		if srv.UsesDaemonProxy() && srv.AllowsVendor(agent) && (name == e.Name || urlsEquivalent(srv.URL, s.URL)) {
			return true
		}
	}
	return false
}

func (p pruning) label(e EntryRef) string {
	if len(e.Object) > 1 {
		return p.path + "#project:" + e.Name
	}
	return p.path + ":" + e.Name
}

// pruneRisk names every server and file that --prune-global changes.
func (c *connection) pruneRisk() Risk {
	var everywhere, here []string
	for _, p := range c.prune {
		var global, own []string
		for _, e := range p.entries {
			if len(e.Object) == 1 {
				global = append(global, e.Name)
			} else if !slices.Contains(own, e.Name) { // a worktree can have the same one
				own = append(own, e.Name)
			}
		}
		if len(global) > 0 {
			everywhere = append(everywhere, inWords(global)+" from "+renderer.Tilde(p.path))
		}
		if len(own) > 0 {
			here = append(here, inWords(own)+" from Claude Code's own entry for this folder in "+renderer.Tilde(p.path))
		}
	}
	text := ""
	if len(everywhere) > 0 {
		text = "This removes " + inWords(everywhere) + ". Repositories that are not connected lose them too."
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
		err := editGlobal(p.path, func(now []byte) ([]byte, error) {
			gone = nil
			g, err := parseGlobal(p.path, now)
			if err != nil {
				return nil, err
			}
			there := g.byKey()
			for _, e := range p.entries {
				if there[e.key()].SHA256 != e.SHA256 {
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
