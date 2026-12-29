package status

import (
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/brandonwie/mcpscope/internal/failure"
	"github.com/brandonwie/mcpscope/internal/term"
)

const lineWidth = 80

var agents = []struct{ id, name string }{
	{"claude", "Claude Code"}, {"codex", "Codex"}, {"agy", "Antigravity"}, {"opencode", "OpenCode"},
}

// WriteText prints the snapshot for a person: does everything work, what needs them, and
// what each repo has. A repo slug means that s.Repos holds only that repo.
func WriteText(p *term.Printer, s *Snapshot, repo string) {
	items := s.Attention
	if repo != "" {
		items = attention(s) // the full list also has the problems and the names of other repos
	}
	p.Printf("%s\n", p.Bold(headline(p, items, repo)))
	for _, a := range items {
		mark := map[string]string{Critical: p.Red("!"), Warning: p.Yellow("!"), Info: "-"}[a.Severity]
		p.Printf("\n  %s %s\n", mark, p.Bold(a.Title))
		for _, line := range wrap(a.Detail+" "+a.Effect+" "+a.first, lineWidth-4) {
			p.Printf("    %s\n", line)
		}
		if a.Command != "" {
			p.Printf("    %s\n", p.Cyan(a.Command))
		}
	}
	var global []string
	for _, server := range s.Catalog {
		if server.Global {
			global = append(global, server.Name)
		}
	}
	if len(global) > 0 {
		p.Printf("\n%s %s\n", p.Bold("Global"), strings.Join(global, ", "))
	}
	tables := s.tables(p, items)
	for i, r := range s.Repos {
		r.writeTitle(p)
		p.Table("  ", tables[i])
		if len(r.Servers) == 0 {
			p.Printf("  %s\n", p.Dim("no servers yet"))
		}
		if repo != "" {
			r.writeWorktrees(p)
		}
	}
	if len(s.Repos) == 0 && len(global) == 0 {
		p.Printf("\nNo repository is connected yet. Connect one:\n  %s\n", p.Cyan("mcpscope adopt <folder>"))
	}
	if repo == "" {
		s.writeUnused(p)
	}
}

func headline(p *term.Printer, items []Attention, repo string) string {
	where := ""
	if repo != "" {
		where = " in " + repo
	}
	info, paused := 0, 0
	for _, a := range items {
		if a.Severity == Info {
			info++
		}
		if a.Code == "server_paused" {
			paused++
		}
	}
	switch {
	case len(items) == 0:
		return p.Green("Everything works" + where + ".")
	case items[0].Severity == Critical:
		return p.Red("MCPScope is not working.")
	case len(items) == paused:
		return p.Green("Everything works" + where + " except what you paused.")
	case len(items) == info:
		return p.Green("Everything works" + where + " except for " + count(info, "thing", "things") + ".")
	}
	line := count(len(items)-info, "thing needs", "things need") + " your attention" + where
	if paused > 0 {
		line += ", and " + count(paused, "server is", "servers are") + " paused"
	}
	return p.Yellow(line + ".")
}

func count(n int, one, many string) string {
	if n == 1 {
		return "1 " + one
	}
	return strconv.Itoa(n) + " " + many
}

func (r Repo) writeTitle(p *term.Printer) {
	title, note := p.Bold(r.Slug)+"  "+p.Dim(ShortPath(r.AbsPath)), p.Dim(r.note())
	if !r.PathExists {
		note = p.Yellow("folder not found")
	}
	p.Printf("\n%s", title)
	if term.Width(title+"  "+note) > lineWidth {
		p.Printf("\n")
	}
	p.Printf("  %s\n", note)
}

// note names the agents that get the servers, and counts the other checkouts.
func (r Repo) note() string {
	var names []string
	for _, a := range agents {
		if slices.Contains(r.Vendors, a.id) {
			names = append(names, a.name)
		}
	}
	note := strings.Join(names, ", ")
	switch len(names) {
	case 0:
		note = "read only"
	case len(agents):
		note = "all agents"
	}
	if n := len(r.Worktrees); n > 0 {
		note += "  " + count(n, "worktree", "worktrees")
	}
	return note
}

// tables returns the server rows of each repo. The columns line up across all repos.
func (s *Snapshot) tables(p *term.Printer, items []Attention) [][][]string {
	tools, problems := map[string]int{}, map[string]string{}
	digits := 1
	for _, row := range s.Catalog {
		tools[row.Name] = row.ToolCount
		digits = max(digits, len(strconv.Itoa(row.ToolCount)))
	}
	for _, a := range items {
		if !a.aboutT3Code() && !a.aboutCodex() {
			problems[a.Server] = a.Code
		}
	}
	tables := make([][][]string, len(s.Repos))
	for i, r := range s.Repos {
		if !r.PathExists {
			continue // no agent gets these servers
		}
		for _, sv := range r.Servers {
			row := []string{p.Green("on"), sv.Name, access(sv, r.TrackOnly), ""}
			n, problem := tools[sv.Name], problems[sv.Name]
			if !sv.throughMCPScope() || problem == "call_refused" { // A server that refused one call works.
				problem = ""
			}
			switch {
			case !sv.Enabled:
				row = []string{p.Dim("off"), p.Dim(row[1]), p.Dim(row[2]), ""}
			case r.TrackOnly:
			case problem == "server_paused":
				row[0] = p.Yellow("paused")
			case problem == "server_error":
				row[2] = p.Yellow("failing")
			case problem != "":
				row[2] = p.Yellow(row[2])
			case n == 1:
				row[3] = fmt.Sprintf("%*d tool", digits, n)
			case n > 1:
				row[3] = fmt.Sprintf("%*d tools", digits, n)
			}
			if sv.GlobalBy != "" {
				if sv.GlobalBy != sv.Name {
					row[2] = "via " + sv.GlobalBy
				}
				if problem != "server_paused" {
					row[0] = p.Cyan("global")
				}
			}
			if sv.PartialGlobalBy != "" {
				row[2] += " · Global for " + strings.Join(sv.GlobalAgents, ", ")
			}
			tables[i] = append(tables[i], row)
		}
	}
	align(tables)
	return tables
}

// align pads the cells, because term.Table lines up the columns of one table only.
func align(tables [][][]string) {
	var widths [4]int
	for _, table := range tables {
		for _, row := range table {
			for c, cell := range row {
				widths[c] = max(widths[c], term.Width(cell))
			}
		}
	}
	for _, table := range tables {
		for _, row := range table {
			for c, cell := range row {
				row[c] = cell + strings.Repeat(" ", widths[c]-term.Width(cell))
			}
		}
	}
}

// access is how agents get into a server: the sign-in of a remote one, or else its type.
// The agents of a read-only repo do not use the sign-in of MCPScope.
func access(sv RepoServer, readOnly bool) string {
	words := map[string]string{
		"authenticated": "signed in", "sign_in_required": "signed out",
		"vaulted_header": "key saved", "header_missing": "key missing",
	}
	switch word := words[sv.OAuthStatus]; {
	case word != "" && !readOnly:
		return word
	case sv.AuthTier == "vendor_managed":
		return "agent signs in"
	case sv.Transport == "stdio":
		return "local"
	}
	return "remote"
}

func (r Repo) writeWorktrees(p *term.Printer) {
	var rows [][]string
	for _, wt := range r.Worktrees {
		rows = append(rows, []string{failure.Printable(wt.Branch), p.Dim(ShortPath(wt.Path))})
	}
	if len(rows) > 0 {
		p.Printf("\n%s\n", p.Bold("Worktrees"))
		p.Table("  ", rows)
	}
}

// writeUnused names the servers that are on nowhere. A read-only repo counts here, although
// used_by leaves it out: its agents do have the server.
func (s *Snapshot) writeUnused(p *term.Printer) {
	used := map[string]bool{}
	for _, r := range s.Repos {
		for _, sv := range r.Servers {
			used[sv.Name] = used[sv.Name] || sv.Enabled
		}
	}
	var names []string
	for _, row := range s.Catalog {
		if !used[row.Name] && !row.Global && row.GlobalBy == "" {
			names = append(names, row.Name)
		}
	}
	if len(names) == 0 {
		return
	}
	p.Printf("\n")
	for _, line := range wrap("Not used in any repository: "+strings.Join(names, ", "), lineWidth) {
		p.Printf("%s\n", p.Dim(line))
	}
}

// wrap breaks a sentence into lines of at most width characters.
func wrap(text string, width int) []string {
	var lines []string
	line := ""
	for _, word := range strings.Fields(text) {
		if line != "" && term.Width(line)+1+term.Width(word) > width {
			lines = append(lines, line)
			line = ""
		}
		line = strings.TrimSpace(line + " " + word)
	}
	return append(lines, line)
}
