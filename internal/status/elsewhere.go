package status

import (
	"slices"

	"github.com/brandonwie/mcpscope/internal/audit"
	"github.com/brandonwie/mcpscope/internal/manifest"
)

// Other apps start agents too, and they decide with their own settings which servers these get. The rows
// about that are separate from the problems of a server or a repo, so that none of them hides another.

// t3Server is a server that agents in T3 Code do not get as MCPScope gives it to them.
type t3Server struct {
	repos []string
	name  string
	off   bool   // T3 Code leaves it out. Otherwise it has one of its own with this name
	alias string // says what T3 Code calls it, when that is not its name
	users string // says who uses the one of T3 Code
	where string // says that this is so only in some projects
}

// inT3Code checks the two names independently. A server can be native in one repo and Live in another.
func (s *Snapshot) inT3Code() (found []subject) {
	type entry struct {
		name            string
		address, paused bool
		claude, codex   []string
	}
	for _, row := range s.Catalog {
		native := entry{name: row.Name, address: row.byAddress()}
		live := entry{name: manifest.GatewayServerName, address: true}
		for _, r := range s.Repos {
			for _, sv := range r.Servers {
				if sv.Name != row.Name || !sv.Enabled || !r.PathExists {
					continue
				}
				e := &native
				if sv.Exposure == "gateway" {
					if !r.GatewayEnabled {
						continue
					}
					e = &live
				}
				e.paused = sv.Killed
				if slices.Contains(sv.agents, "claude") {
					e.claude = append(e.claude, r.Slug)
				}
				if slices.Contains(sv.agents, "codex") {
					e.codex = append(e.codex, r.Slug)
				}
			}
		}
		var off *t3Server
		for _, e := range []entry{native, live} {
			if len(e.claude)+len(e.codex) == 0 {
				continue
			}
			t := &t3Server{name: row.Name, repos: slices.Concat(e.claude, e.codex), users: "Agents in T3 Code use"}
			own, has := s.t3.Own(e.name)
			// Claude Code always uses T3 Code's entry. Codex does so only for the same transport.
			sameKind := e.address && own.Address || !e.address && own.Command
			switch {
			case has && (len(e.claude) > 0 || sameKind):
				if len(e.codex) > 0 && !sameKind {
					t.repos = e.claude
					t.users = "Claude Code in T3 Code uses"
				}
				if own.InProject {
					t.where = " in at least one project"
				}
				if e.name == manifest.GatewayServerName {
					t.alias = e.name
				}
			case !e.paused && s.t3.Off(e.name):
				if off != nil {
					off.repos = append(off.repos, t.repos...)
					off.alias = " Turn on both " + row.Name + " and " + e.name + " there."
					continue
				}
				off, t.off = t, true
				if e.name == manifest.GatewayServerName {
					t.alias = " It is called " + e.name + " there."
				}
			default:
				continue
			}
			found = append(found, subject{t3: t})
		}
	}
	for _, sub := range found {
		slices.Sort(sub.t3.repos)
		sub.t3.repos = slices.Compact(sub.t3.repos)
	}
	return found
}

// aboutT3Code reports whether a row is about the settings of T3 Code. The server itself works.
func (a Attention) aboutT3Code() bool {
	return a.Code == "off_in_t3code" || a.Code == "also_in_t3code" || a.Code == "gateway_in_t3code"
}

// InT3Code returns only the rows about T3 Code, for the health check.
func InT3Code(m *manifest.Manifest) []Attention {
	s := &Snapshot{}
	s.addServers(m, nil)
	s.addRepos(m)
	return slices.DeleteFunc(attention(s), func(a Attention) bool { return !a.aboutT3Code() })
}

// byAddress reports whether the entries of the agents lead to an address, and do not start a command.
func (sv ServerInfo) byAddress() bool {
	return sv.Transport != "stdio" || sv.StdioMode == "daemon_managed"
}

// agentsWith names the agents of a repo that get a server from MCPScope.
func agentsWith(r manifest.RepoConfig, srv manifest.ServerConfig) []string {
	if srv.Transport != "stdio" && !srv.UsesDaemonProxy() {
		return nil // they connect to it by themselves
	}
	return slices.DeleteFunc(slices.Clone(r.Vendors), func(agent string) bool { return !srv.AllowsVendor(agent) })
}

// ignoredByCodex reports whether Codex misses servers that are on, because it does not trust the folder.
func (r *Repo) ignoredByCodex() bool {
	return (r.trust == audit.NotTrusted || r.trust == audit.Refused || len(r.refusedTrees) > 0) && slices.ContainsFunc(r.Servers, func(sv RepoServer) bool {
		return sv.Enabled && slices.Contains(sv.agents, "codex")
	})
}
