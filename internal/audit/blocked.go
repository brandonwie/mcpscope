package audit

import (
	"fmt"
	"slices"
	"strings"

	"github.com/brandonwie/mcpscope/internal/manifest"
	"github.com/brandonwie/mcpscope/internal/renderer"
	"github.com/brandonwie/mcpscope/internal/words"
)

// allFine ends the text about a connected folder as long as nothing below it says something else.
const allFine = "Its config files point to MCPScope. Test a server to be sure."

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
		exposed := 0
		var refused, old []string
		for _, a := range plan.Actions {
			if strings.HasPrefix(a.Status, "refused") {
				refused = append(refused, words.Path(a.Path))
			} else if a.Status == "would_update" {
				old = append(old, words.Path(a.Path))
			}
			if !a.Exposed && (!strings.HasPrefix(a.Status, "refused") || r.names(a)) {
				continue
			}
			c := ShadowConflict{Vendor: a.Vendor, RepoConfigPath: a.Path, Message: fmt.Sprintf("%s: %s.", words.Path(a.Path), a.Detail)}
			c.Remediation = a.Advice()
			rep.addBlocked(r, c)
			if a.Exposed {
				exposed++
				r.correct(a, rep.Conflicts)
			}
		}
		if note, repair := renderer.Published(m, r.Slug, renderer.Options{}); note != "" {
			c := ShadowConflict{Severity: "warning", Code: "npm_package", RepoPath: r.RepoPath, Message: note, Remediation: repair}
			r.Conflicts, rep.Conflicts = append(r.Conflicts, c), append(rep.Conflicts, c)
			rep.Summary.WarningCount++
		}
		if exposed == 1 {
			r.Explanation = strings.Replace(r.Explanation, allFine, "But Git sees the access token of MCPScope in one of its files.", 1)
		} else if exposed > 1 {
			r.Explanation = strings.Replace(r.Explanation, allFine, fmt.Sprintf("But Git sees the access token of MCPScope in %d of its files.", exposed), 1)
		} else if len(refused) > 0 {
			r.Explanation = strings.Replace(r.Explanation, allFine, fmt.Sprintf("But MCPScope cannot change %s.", words.Printable(words.Some(refused))), 1)
		} else if len(old) > 0 {
			r.Explanation = strings.Replace(r.Explanation, allFine, fmt.Sprintf("But not all of its config files are up to date: %s. Write them again with `mcpscope render --repo %s`.",
				words.Printable(words.Some(old)), r.Slug), 1)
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

// correct also gives the way out for a file with the access token to the finding about a file that is shared in Git.
// The usual one gives the agent its servers in another way, and then the token stays in Git.
func (r *RepoAudit) correct(a renderer.Action, all []ShadowConflict) {
	advice, command := words.Printable(a.Advice()), words.Printable(a.Repair)
	inText := strings.TrimSuffix(advice, command) + "`" + command + "`." // more sentences follow
	for _, list := range [][]ShadowConflict{r.Conflicts, all} {
		for i, c := range list {
			if c.Code == "git_tracked_team_config" && c.RepoConfigPath == a.Path {
				r.Explanation = strings.Replace(r.Explanation, c.Remediation, inText, 1)
				list[i].Remediation = advice
			}
		}
	}
}

// names reports whether another finding tells the same about a file already, with a way out.
func (r *RepoAudit) names(a renderer.Action) bool {
	return slices.ContainsFunc(r.Conflicts, func(c ShadowConflict) bool {
		return c.RepoConfigPath == a.Path && (c.Severity == "critical" || c.Code == "git_tracked_team_config" && a.Status == "refused_tracked")
	})
}
