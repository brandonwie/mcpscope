package migrate

import (
	"slices"

	"github.com/brandonwie/mcpscope/internal/manifest"
	"github.com/brandonwie/mcpscope/internal/renderer"
)

// Confirm returns an error that says what a person has to accept before this folder is connected.
// codes are what they accepted already. Adopt asks by itself.
func (f Folder) Confirm(codes []string) error {
	if f.Risk == nil {
		return nil
	}
	return unconfirmed([]Risk{*f.Risk}, codes)
}

// PlannedFiles returns the config files that Adopt would write with these options, for a person to
// look at first. Every worktree has files of its own. It writes nothing, and it does not ask.
func PlannedFiles(opts AdoptOptions) (*renderer.Report, error) {
	if opts.ManifestPath == "" {
		opts.ManifestPath = manifest.DefaultManifestPath()
	}
	if opts.StateDir == "" {
		opts.StateDir = manifest.DefaultStateDir()
	}
	c := &connection{AdoptOptions: opts, rep: &AdoptReport{}}
	for _, step := range []func() error{c.review, c.pickAgents, c.pickServers} {
		if err := step(); err != nil {
			return nil, err
		}
	}
	c.m.Repos[c.folder.Name] = c.repo
	how := c.renderOptions()
	how.DryRun = true
	plan, err := renderer.Render(c.m, how)
	if err != nil || opts.ShadowOnly { // read only, the old files stay as they are
		return plan, err
	}
	leaving := slices.DeleteFunc(slices.Clone(c.was.Vendors), func(agent string) bool { return slices.Contains(c.repo.Vendors, agent) })
	if len(leaving) == 0 {
		return plan, nil
	}
	cleaned, err := renderer.CleanAgents(c.m, c.folder.Name, leaving, how)
	if err == nil {
		plan.Actions = append(plan.Actions, cleaned.Actions...)
	}
	return plan, err
}
