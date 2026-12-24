package main

import (
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/brandonwie/mcpscope/internal/manifest"
	"github.com/brandonwie/mcpscope/internal/renderer"
)

// refusalNotes are the notes of the renderer in plain words. adopt --takeover-foreign solves the
// ones with takeover, after a backup.
var refusalNotes = []struct {
	note, words string
	takeover    bool
}{
	{"git-tracked attachment", "Git tracks it", false},
	{"file modified since last MCPScope render", "it changed after MCPScope wrote it", true},
	{"modified MCPScope-managed Codex table", "its entries of MCPScope changed after MCPScope wrote them", true},
	{"receipt mismatch", "it changed after MCPScope wrote it", true},
	{"unmanaged file", "MCPScope did not write it", true},
	{"unexpected symlink", "it is a link that MCPScope did not make", true},
	{"B3 ", "B3 writes it", true},
	{"not a physical directory", "there is something else where its folder belongs", false},
	{"expected regular file", "there is something else in its place", false},
}

// explain says why the renderer did not write a file, and which command changes that. A note that
// is not in the list, such as a syntax error, speaks for itself.
func explain(m *manifest.Manifest, a renderer.Action) (reason, repair string) {
	reason, takeover := a.Detail, false
	for _, n := range refusalNotes {
		if strings.HasPrefix(a.Detail, n.note) {
			reason, takeover = n.words, n.takeover
			break
		}
	}
	repo := m.Repos[a.Repo]
	adopt := "mcpscope adopt " + shellPath(repo.Path)
	others := slices.DeleteFunc(slices.Clone(repo.Vendors), func(agent string) bool { return agent == a.Vendor })
	switch {
	case takeover:
		repair = "To let MCPScope write it, after a backup: " + adopt + " --takeover-foreign"
	case a.Status != "refused_tracked":
	case a.Vendor == "claude":
		repair = "To use your own Claude Code settings instead: " + adopt + " --claude-local-fallback"
	case len(others) == 0:
		repair = "To connect the repository read only: " + adopt + " --shadow"
	default:
		repair = fmt.Sprintf("To leave %s out: %s --vendors %s", agentName(a.Vendor), adopt, strings.Join(others, ","))
	}
	return reason, repair
}

func refused(a renderer.Action) bool { return strings.HasPrefix(a.Status, "refused") }

// refusal names each file that is in the way, with the reason and the command that repairs it.
func refusal(head string, m *manifest.Manifest, actions []renderer.Action) error {
	lines := []string{head}
	for _, a := range actions {
		if refused(a) {
			reason, repair := explain(m, a)
			lines = append(lines, strings.TrimSuffix(fmt.Sprintf("  %s: %s. %s", tilde(a.Path), reason, repair), " "))
		}
	}
	return errors.New(strings.Join(lines, "\n"))
}

const nothingChanged = "MCPScope may not write these config files, so it changed nothing:"
