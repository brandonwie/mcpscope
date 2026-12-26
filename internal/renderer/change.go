package renderer

import (
	"fmt"
	"slices"

	"github.com/brandonwie/mcpscope/internal/manifest"
)

// RenderChange writes the config files that a repository needs for the step from one manifest
// to the next, and takes MCPScope's entries out of the files of agents that it no longer has.
//
// An agent whose config stays the same is not looked at. So a file that MCPScope may not
// write blocks only a change that needs this file, and most switches need none: the service
// does them. The report has no actions when there is nothing to write.
//
// Nothing is written either when the change would stop Codex in the repository: see CodexClashes.
func RenderChange(before, after *manifest.Manifest, slug string, opts Options) (*Report, error) {
	repo, ok := after.Repos[slug]
	if !ok {
		return nil, fmt.Errorf("unknown repo %q", slug)
	}
	rep := &Report{Actions: []Action{}}
	var changed, left []string
	codex, _ := codexServers(opts.forAllWork("codex"))
	for _, v := range repo.Vendors {
		if wanted(before, slug, v) != wanted(after, slug, v) || v == "codex" && codex.comesOn(before, after, slug) {
			changed = append(changed, v)
		}
	}
	for _, v := range before.Repos[slug].Vendors {
		if len(repo.Vendors) > 0 && !slices.Contains(repo.Vendors, v) {
			left = append(left, v)
		}
	}
	if slices.Contains(changed, "codex") {
		rep.Actions = append(rep.Actions, CodexClashes(before, after, slug, opts)...)
		rep.Refused = len(rep.Actions) > 0
		opts.DryRun = opts.DryRun || rep.Refused // the rest only shows what else is in the way
	}
	if len(left) > 0 {
		cleaned, err := CleanAgents(after, slug, left, opts)
		if err != nil {
			return cleaned, err
		}
		for _, a := range cleaned.Actions {
			if a.refused() { // nothing that keeps an agent from leaving
				a.Status = "kept"
			}
			rep.Actions = append(rep.Actions, a)
		}
	}
	if len(changed) == 0 {
		return rep, nil
	}
	opts.RepoFilter, opts.agents = slug, changed
	rendered, err := Render(after, opts)
	if rendered != nil {
		rendered.Actions = append(rep.Actions, rendered.Actions...)
		rendered.Refused = rendered.Refused || rep.Refused
	}
	return rendered, err
}

// wanted describes what MCPScope wants in the config of an agent, whatever the files look
// like now. The folder of a worktree and the access token do not depend on the manifest.
func wanted(m *manifest.Manifest, slug, v string) string {
	repo, ok := m.Repos[slug]
	if !ok || !slices.Contains(repo.Vendors, v) {
		return ""
	}
	r := &reconciler{Options: Options{BinaryPath: "mcpscope"}, m: m, slug: slug, repo: repo}
	servers := r.servers("", v)
	want := []any{repo.Path, repo.Worktrees, repo.ClaudeLocalFallback, servers}
	if v == "codex" {
		for _, name := range sortedKeys(repo.Servers) {
			if servers[name] != nil { // the table has more than the entry
				want = append(want, name, m.Servers[name].StartupTimeout)
			} else if offInCodex(m, repo, name) { // it keeps its table
				want = append(want, "off", name, m.Servers[name].StartupTimeout, r.entry("", v, name, m.Servers[name]))
			}
		}
	}
	return digest(encode(want))
}
