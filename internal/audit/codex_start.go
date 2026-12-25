package audit

import (
	"fmt"
	"path/filepath"
	"slices"

	"github.com/brandonwie/mcpscope/internal/renderer"
	"github.com/brandonwie/mcpscope/internal/words"
)

// addClashes reports the servers because of which Codex does not start in a connected folder. MCPScope
// refuses a change that would end like that, but an older version did not know it, and the person can add a
// server to the settings of Codex at any time. One command repairs all folders, so each server counts once.
func (f *folder) addClashes(dir string) {
	if !f.InManifest || f.trust.In(dir) != Trusted {
		return
	}
	settings := filepath.Join(f.codexHome, "config.toml")
	for _, c := range f.trust.Servers().Clashes(f.m, f.Slug, dir) {
		if slices.Contains(f.stops, c.Server) {
			continue
		}
		f.stops = append(f.stops, c.Server)
		f.conflict("critical", "codex_does_not_start", "codex", c.Server,
			fmt.Sprintf("Codex does not start in %s, because %s has %s for %s and MCPScope has %s for it.", words.Path(dir), words.Path(settings), c.Own, c.Server, c.Ours),
			"Take it out there: "+renderer.RemoveFromCodex(c)).GlobalConfigPath = settings
	}
}

// BeforeTrust says what has to happen before Codex trusts a folder, because it would not start there. It is
// empty when nothing is in the way.
func BeforeTrust(clashes []renderer.CodexClash) string {
	if len(clashes) == 0 {
		return ""
	}
	return "First run `" + renderer.RemoveFromCodex(clashes...) + "`, because Codex would not start there otherwise. "
}
