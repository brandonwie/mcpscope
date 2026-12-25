package audit

import (
	"fmt"
	"slices"
	"strings"

	"github.com/brandonwie/mcpscope/internal/manifest"
	"github.com/brandonwie/mcpscope/internal/renderer"
	"github.com/brandonwie/mcpscope/internal/words"
)

// AddBlockedFiles adds the config files of connected repositories that MCPScope may not write any
// more, for example after a change by hand. They stop each switch that has to change them.
func AddBlockedFiles(rep *Report, m *manifest.Manifest) {
	for i := range rep.Repos {
		r := &rep.Repos[i]
		if !r.InManifest {
			continue
		}
		plan, err := renderer.Render(m, renderer.Options{RepoFilter: r.Slug, DryRun: true})
		if err != nil { // the other repositories still get their review
			rep.addBlocked(r, ShadowConflict{Message: "MCPScope could not check the config files: " + err.Error() + "."})
			continue
		}
		for _, a := range plan.Actions {
			if !a.Exposed && (!strings.HasPrefix(a.Status, "refused") || r.names(a)) {
				continue
			}
			c := ShadowConflict{Vendor: a.Vendor, RepoConfigPath: a.Path, Message: fmt.Sprintf("%s: %s.", words.Path(a.Path), a.Detail)}
			if a.Repair != "" {
				c.Remediation = "Repair it with: " + a.Repair
			}
			rep.addBlocked(r, c)
		}
	}
}

func (rep *Report) addBlocked(r *RepoAudit, c ShadowConflict) {
	c.Severity, c.Code, c.RepoPath = "critical", "blocked_file", r.RepoPath
	c.Message, c.Remediation = words.Printable(c.Message), words.Printable(c.Remediation)
	r.Conflicts = append(r.Conflicts, c)
	rep.Conflicts = append(rep.Conflicts, c)
	rep.Summary.CriticalCount++
}

// names reports whether another finding tells the same about a file already, with a way out.
func (r *RepoAudit) names(a renderer.Action) bool {
	return slices.ContainsFunc(r.Conflicts, func(c ShadowConflict) bool {
		return c.RepoConfigPath == a.Path && (c.Severity == "critical" || c.Code == "git_tracked_team_config" && a.Status == "refused_tracked")
	})
}
