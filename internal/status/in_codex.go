package status

import (
	"slices"

	"github.com/brandonwie/mcpscope/internal/audit"
	"github.com/brandonwie/mcpscope/internal/gitrepo"
	"github.com/brandonwie/mcpscope/internal/manifest"
	"github.com/brandonwie/mcpscope/internal/renderer"
)

// codexRow is what the own settings of Codex do to the servers of a repository.
type codexRow struct {
	refusedTrees []string              // worktrees with a decision of their own despite trust in the main folder
	clashes      []renderer.CodexClash // because of these Codex does not start in the folder, as soon as it trusts it
	stops        []renderer.CodexClash // because of these it does not start now, in the folder or in a worktree
	worktree     bool                  // the stops are about a worktree
	ownKeys      []string              // the servers for which Codex has another key
	leftOut      []string              // the servers that are on, and off there
}

func (r *Repo) askCodex(m *manifest.Manifest, trust *audit.CodexTrust) {
	repo, own := m.Repos[r.Slug], trust.Servers()
	r.trust = trust.Of(repo)
	r.clashes = own.Clashes(m, r.Slug, r.AbsPath)
	r.ownKeys = own.WithOwnKey(m, r.Slug, r.AbsPath)
	r.leftOut = own.LeftOut(m, r.Slug, r.AbsPath)
	folders := []string{r.AbsPath}
	// Only the main folder answers for its worktrees.
	if place, _ := gitrepo.Locate(r.AbsPath); repo.Worktrees != "none" && place.Main == realPath(r.AbsPath) {
		for _, wt := range r.Worktrees {
			folders = append(folders, wt.Path)
			if r.trust == audit.Trusted && trust.In(wt.Path) == audit.Refused {
				r.refusedTrees = append(r.refusedTrees, wt.Path)
			}
		}
	}
	dir, stops := trust.Stopped(m, r.Slug, folders...)
	r.stops, r.worktree = stops, dir != r.AbsPath
}

// codexServer is a server that Codex does not get as MCPScope gives it, because its own settings have one
// with the same name.
type codexServer struct {
	name   string
	clash  renderer.CodexClash // why Codex does not start. It is empty when Codex starts without the server
	ownKey bool                // Codex has another key for it. Else it only leaves the server out
	repos  []string
	places []string // the repos in words, because it can be about a worktree
	stayed []string // the commands for those where the file of Codex only stayed
}

// inCodex finds these servers. Each one is a single row for all repositories, because one command repairs
// them all.
func (s *Snapshot) inCodex() (found []subject) {
	add := func(r Repo, name string, clash renderer.CodexClash, ownKey bool) *codexServer {
		i := slices.IndexFunc(found, func(f subject) bool {
			return f.inCodex.name == name && f.inCodex.clash == clash && f.inCodex.ownKey == ownKey
		})
		if i < 0 {
			i, found = len(found), append(found, subject{inCodex: &codexServer{name: name, clash: clash, ownKey: ownKey}})
		}
		row, place := found[i].inCodex, r.Slug
		if clash.Server != "" && r.worktree {
			place = "a worktree of " + r.Slug
		}
		row.repos, row.places = append(row.repos, r.Slug), append(row.places, place)
		return row
	}
	for _, r := range s.Repos {
		for _, c := range r.stops {
			row := add(r, c.Server, c, false)
			if audit.CodexFileStayed(manifest.RepoConfig{Vendors: r.Vendors}) {
				row.stayed = append(row.stayed, "mcpscope adopt "+renderer.ShellPath(r.AbsPath))
			}
		}
		if r.trust != audit.Trusted {
			continue // Codex ignores the file of MCPScope
		}
		for _, name := range r.ownKeys {
			add(r, name, renderer.CodexClash{}, true)
		}
		if !r.unwritten.Codex { // else that is the reason, and its row has another command
			for _, name := range r.leftOut {
				add(r, name, renderer.CodexClash{}, false)
			}
		}
	}
	return found
}

// aboutCodex reports whether a row is about a server in the own settings of Codex. The server itself works.
func (a Attention) aboutCodex() bool {
	return a.Code == "codex_does_not_start" || a.Code == "own_key_in_codex" || a.Code == "off_in_codex"
}

// ForCodex returns only the rows about servers that keep Codex from starting, or that it cannot use, for the
// health check. What Codex only leaves out until MCPScope writes the files again is a matter of these files.
func ForCodex(m *manifest.Manifest) []Attention {
	s := &Snapshot{}
	s.addRepos(m)
	return slices.DeleteFunc(attention(s), func(a Attention) bool { return !a.aboutCodex() || a.Code == "off_in_codex" })
}
