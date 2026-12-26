package migrate

import (
	"github.com/brandonwie/mcpscope/internal/manifest"
	"github.com/brandonwie/mcpscope/internal/renderer"
)

// CleanAgents takes the entries of MCPScope for some agents out of a repository. lost has a sentence for each file in
// which somebody had changed one of them: they go away all the same, and then only the backup of the change has that.
func CleanAgents(m *manifest.Manifest, slug string, agents []string, opts renderer.Options) (rep *renderer.Report, lost []string, err error) {
	changed, err := renderer.ChangedEntries(m, slug, agents, opts)
	if err != nil {
		return nil, nil, err
	}
	if rep, err = renderer.CleanAgents(m, slug, agents, opts); err != nil {
		return rep, nil, err
	}
	for i := range rep.Actions {
		if nameLostChanges(&renderer.Report{Actions: rep.Actions[i : i+1]}, changed) {
			lost = append(lost, renderer.Tilde(rep.Actions[i].Path)+": "+rep.Actions[i].Detail+".")
		}
	}
	return rep, lost, nil
}
