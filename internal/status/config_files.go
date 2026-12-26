package status

import (
	"cmp"
	"fmt"
	"slices"
	"strings"

	"github.com/brandonwie/mcpscope/internal/broker"
	"github.com/brandonwie/mcpscope/internal/failure"
	"github.com/brandonwie/mcpscope/internal/renderer"
	"github.com/brandonwie/mcpscope/internal/words"
)

// addConfigFiles hands over the files that the service found out of order. A repository gets one item for all of them,
// because the app then says nothing about config files itself. Those that another item is about are left out.
func (s *Snapshot) addConfigFiles(inCodex []subject) {
	for i := range s.Repos {
		r := &s.Repos[i]
		r.files = slices.DeleteFunc(slices.Clone(s.configFiles), func(f broker.ConfigFile) bool {
			return f.Repo != r.Slug || f.Copy != "" && f.Copy == renderer.OwnProgram() ||
				f.Agent == "codex" && !f.Gone && f.Problem == "" && offInCodex(inCodex, r.Slug)
		})
		// Another build of MCPScope can write the files in another way, and then this one cannot repair what that one finds.
		if s.DaemonOutdated || !r.PathExists || r.oldKey && r.repair != "" {
			r.files = nil
		}
	}
}

// offInCodex reports whether a row says that Codex leaves out a server of a repository until its file is written again.
func offInCodex(rows []subject, slug string) bool {
	return slices.ContainsFunc(rows, func(row subject) bool {
		c := row.inCodex
		return c.clash.Server == "" && !c.ownKey && slices.Contains(c.repos, slug)
	})
}

// leftAlone returns the files that MCPScope does not write until a person has decided about them.
func (r *Repo) leftAlone() []broker.ConfigFile {
	return slices.DeleteFunc(slices.Clone(r.files), func(f broker.ConfigFile) bool { return f.Problem == "" })
}

// filesInWords says what is wrong with the files of a repository, what their agents miss there, and what helps.
func (r *Repo) filesInWords() (title, detail, command string) {
	left, gone := r.leftAlone(), 0
	var text []string
	for i, f := range left {
		if i == 3 && len(left) > 4 { // A repository can have a hundred worktrees.
			text = append(text, fmt.Sprintf("%d more files need a look.", len(left)-i))
			break
		}
		text = append(text, ShortPath(f.Path)+": "+failure.Clean(f.Problem)+".")
	}
	// The same can be wrong in every worktree, for example after a change of the settings by hand.
	folders, ends := map[string][]string{}, []string{}
	for rest := r.files; len(rest) > 0; {
		first := rest[0]
		same := func(f broker.ConfigFile) bool {
			return f.Folder == first.Folder && f.Gone == first.Gone && (f.Problem == "") == (first.Problem == "")
		}
		here := slices.DeleteFunc(slices.Clone(rest), func(f broker.ConfigFile) bool { return !same(f) })
		if rest = slices.DeleteFunc(slices.Clone(rest), same); first.Problem != "" {
			continue
		}
		state, agents := "out of date, so ", " may not get the right servers there."
		if first.Gone {
			state, agents = "gone, so ", " cannot use the servers of MCPScope there."
			gone += len(here)
		}
		var names []string
		for _, f := range here {
			names = append(names, ShortPath(strings.TrimPrefix(f.Path, f.Folder+"/")))
		}
		end := list(names) + isOrAre(len(names)) + state + agentsOf(here) + agents
		if folders[end] == nil {
			ends = append(ends, end)
		}
		folders[end] = append(folders[end], ShortPath(first.Folder))
	}
	state := "gone"
	switch {
	case gone == 0:
		state = "out of date"
	case gone < len(r.files):
		state = "gone or out of date"
	}
	title, command = r.aConfigFile(len(r.files), isOrAre(len(r.files))+state), "mcpscope render --repo "+r.Slug
	if len(left) > 0 {
		them, need, effect := "it", " needs a look", ""
		if len(left) > 1 {
			them, need = "them", " need a look"
		}
		title, command = r.aConfigFile(len(left), need), "mcpscope doctor"
		if i := slices.IndexFunc(left, func(f broker.ConfigFile) bool { return f.Repair != "" }); i >= 0 {
			command, effect = left[i].Repair, failure.Clean(left[i].Effect)
		}
		text = append(text, "MCPScope leaves "+them+" alone, so "+agentsOf(left)+" may not get the right servers there.")
		if effect != "" {
			text = append(text, effect)
		}
		if without := r.leftOutBy(command); without != "" {
			text = append(text, "Put "+them+" right yourself, or use the command: it connects "+r.Slug+" without "+without+".")
		}
	}
	for _, end := range ends {
		text = append(text, "In "+words.Some(folders[end])+", "+end)
	}
	return title, strings.Join(text, " "), command
}

// leftOutBy names the agents that a command takes out of the repository. It is the way out for a file that MCPScope cannot
// edit, such as one with a comma too many.
func (r *Repo) leftOutBy(command string) string {
	_, flag, some := strings.Cut(command, " --vendors ")
	stay, _, _ := strings.Cut(flag, " ")
	if !some && !strings.HasSuffix(command, " --shadow") {
		return ""
	}
	var out []string
	for _, v := range r.Vendors {
		if !slices.Contains(strings.Split(stay, ","), v) {
			out = append(out, words.Agent(v))
		}
	}
	return list(out)
}

func (r *Repo) aConfigFile(n int, rest string) string {
	return count(n, "config file", "config files") + " of " + r.Slug + rest
}

func isOrAre(n int) string {
	if n == 1 {
		return " is "
	}
	return " are "
}

func agentsOf(files []broker.ConfigFile) string {
	var names []string
	for _, f := range files {
		if name := cmp.Or(words.Agent(f.Agent), "agents"); !slices.Contains(names, name) {
			names = append(names, name)
		}
	}
	return list(names)
}
