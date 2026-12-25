package status

import (
	"slices"

	"github.com/brandonwie/mcpscope/internal/audit"
	"github.com/brandonwie/mcpscope/internal/manifest"
	"github.com/brandonwie/mcpscope/internal/renderer"
)

// codexServer is a server that Codex does not get as MCPScope gives it, because its own settings have one
// with the same name.
type codexServer struct {
	name  string
	clash renderer.CodexClash // why Codex does not start. It is empty when Codex only leaves the server out
	repos []string
}

// inCodex finds these servers. Each one is a single row for all repositories, because one command repairs
// them all. Where Codex does not trust the folder, it ignores the file of MCPScope and starts.
func (s *Snapshot) inCodex() (found []subject) {
	add := func(repo, name string, clash renderer.CodexClash) {
		i := slices.IndexFunc(found, func(f subject) bool { return f.inCodex.name == name && f.inCodex.clash == clash })
		if i < 0 {
			i, found = len(found), append(found, subject{inCodex: &codexServer{name: name, clash: clash}})
		}
		found[i].inCodex.repos = append(found[i].inCodex.repos, repo)
	}
	for _, r := range s.Repos {
		if r.trust != audit.Trusted {
			continue
		}
		for _, c := range r.clashes {
			add(r.Slug, c.Server, c)
		}
		if r.unwritten.Problem == "" { // else that is the reason, and its row has another command
			for _, name := range r.leftOut {
				add(r.Slug, name, renderer.CodexClash{})
			}
		}
	}
	return found
}

// aboutCodex reports whether a row is about a server in the own settings of Codex. The server itself works.
func (a Attention) aboutCodex() bool {
	return a.Code == "codex_does_not_start" || a.Code == "off_in_codex"
}

// StopCodex returns only the rows about servers that keep Codex from starting, for the health check.
func StopCodex(m *manifest.Manifest) []Attention {
	s := &Snapshot{}
	s.addServers(m, nil)
	s.addRepos(m)
	return slices.DeleteFunc(attention(s), func(a Attention) bool { return a.Code != "codex_does_not_start" })
}
