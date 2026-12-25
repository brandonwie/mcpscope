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
	name  string
	off   bool   // T3 Code leaves it out. Otherwise it has one of its own with this name
	alias string // says what T3 Code calls it, when that is not its name
	users string // says who uses the one of T3 Code
	where string // says that this is so only in some projects
}

// inT3Code finds these servers. Only Claude Code and Codex are asked to leave a server out. When T3 Code
// has one of its own, Claude Code always uses that, and Codex only when both are an address or both a command.
func (s *Snapshot) inT3Code() (found []subject) {
	for _, row := range s.Catalog {
		var claude, codex, gateway bool
		for _, r := range s.Repos {
			for _, sv := range r.Servers {
				byClaude, byCodex := slices.Contains(sv.agents, "claude"), slices.Contains(sv.agents, "codex")
				switch {
				case sv.Name != row.Name || !sv.Enabled || !r.PathExists:
				case sv.Exposure == "gateway":
					gateway = gateway || byClaude || byCodex
				default:
					claude, codex = claude || byClaude, codex || byCodex
				}
			}
		}
		t := t3Server{name: row.Name, users: "Agents in T3 Code use"}
		own, has := s.t3.Own(row.Name)
		sameKind := row.byAddress() && own.Address || !row.byAddress() && own.Command
		switch {
		case has && (claude || codex && sameKind):
			if codex && !sameKind {
				t.users = "Claude Code in T3 Code uses"
			}
			if own.InProject {
				t.where = " in at least one project"
			}
		case row.Killed:
			continue
		case (claude || codex) && s.t3.Off(row.Name):
			t.off = true
		case gateway && s.t3.Off(manifest.GatewayServerName):
			t.off, t.alias = true, " It is called "+manifest.GatewayServerName+" there."
		default:
			continue
		}
		found = append(found, subject{t3: &t})
	}
	return found
}

// aboutT3Code reports whether a row is about the settings of T3 Code. The server itself works.
func (a Attention) aboutT3Code() bool { return a.Code == "off_in_t3code" || a.Code == "also_in_t3code" }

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
	return (r.trust == audit.NotTrusted || r.trust == audit.Refused) && slices.ContainsFunc(r.Servers, func(sv RepoServer) bool {
		return sv.Enabled && slices.Contains(sv.agents, "codex")
	})
}
