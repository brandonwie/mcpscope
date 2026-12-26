package doctor

import (
	"github.com/brandonwie/mcpscope/internal/manifest"
	"github.com/brandonwie/mcpscope/internal/status"
)

// checkCodexServers finds servers because of which Codex does not start in a repository, or that it cannot
// use there, in the words of mcpscope status. Without one there is nothing to say: the next check is about
// Codex too.
func (r *Report) checkCodexServers(m *manifest.Manifest) {
	for _, a := range status.ForCodex(m) {
		r.add(CheckResult{"codex.servers", "fail", a.Code + ": " + a.Server, a.Detail + " " + a.Effect, "Repair it with: " + a.Command})
	}
}
