package migrate

import (
	"fmt"

	"github.com/brandonwie/mcpscope/internal/manifest"
	"github.com/brandonwie/mcpscope/internal/renderer"
)

// DisconnectOptions says which repository MCPScope lets go.
type DisconnectOptions struct {
	ManifestPath    string
	StateDir        string
	ClaudeConfigDir string
	Slug            string
	Clean           bool // also take out what MCPScope wrote into the config files
}

// DisconnectReport says what a disconnect did.
type DisconnectReport struct {
	Removed    string           `json:"removed"`     // the name of the repository
	Cleaned    bool             `json:"cleaned"`     // nothing of MCPScope is left there, so Left is empty
	Clean      *renderer.Report `json:"clean"`       // null without Clean
	BackupID   string           `json:"backup_id"`   // a restore of it connects the repository again
	Left       []FileNote       `json:"left"`        // files that still have its entries, worktrees that are away, and links that it replaced
	WorktreeOf string           `json:"worktree_of"` // the repository that keeps this worktree up to date now, or ""
	Notes      []string         `json:"notes"`       // sentences about a change before this one that was stopped
}

// Disconnect takes a repository out of MCPScope. Connecting it again could not bring back its
// switches, and cleaning can meet files that somebody edited, so there is always a backup.
func Disconnect(opts DisconnectOptions) (*DisconnectReport, error) {
	if opts.ManifestPath == "" {
		opts.ManifestPath = manifest.DefaultManifestPath()
	}
	if opts.StateDir == "" {
		opts.StateDir = manifest.DefaultStateDir()
	}
	rep := &DisconnectReport{Removed: opts.Slug, Left: []FileNote{}, Notes: []string{}}
	err := manifest.WithLock(opts.ManifestPath, func() error { return disconnect(opts, rep) })
	if err != nil {
		return nil, err
	}
	return rep, nil
}

func disconnect(opts DisconnectOptions, rep *DisconnectReport) error {
	m, err := manifest.Load(opts.ManifestPath)
	if err != nil {
		return err
	}
	repo, ok := m.Repos[opts.Slug]
	if !ok {
		return fmt.Errorf("unknown repo %q in manifest", opts.Slug)
	}
	stops, err := stoppedChanges(opts.StateDir, opts.ManifestPath, repoFolder(repo))
	if err != nil {
		return err
	}
	if len(stops) > 0 && stops[0].as && opts.Clean {
		return stops[0].disconnect(opts, rep)
	}
	rep.Notes = append(rep.Notes, goneNotes(stops)...)
	render := renderer.Options{StateDir: opts.StateDir, ClaudeConfigDir: opts.ClaudeConfigDir}
	after := cloneManifest(m)
	delete(after.Repos, opts.Slug)
	rec := BackupRecord{Kind: "disconnect", RepoSlug: opts.Slug, RepoPath: repoFolder(repo), ManifestPath: opts.ManifestPath}
	rep.BackupID, err = withBackup(opts.StateDir, rec, func(c *change) error {
		if err := c.save("manifest", "", opts.ManifestPath); err != nil {
			return err
		}
		if err := c.plan(after); err != nil || !opts.Clean {
			return err
		}
		return c.savePlaces(m, opts.Slug, renderer.Agents, render)
	}, func() (err error) {
		if opts.Clean {
			if rep.Clean, err = renderer.CleanAgents(m, opts.Slug, renderer.Agents, render); err != nil {
				return err
			}
		}
		return manifest.Save(opts.ManifestPath, after)
	})
	if err != nil {
		return err
	}
	if opts.Clean {
		rep.Left = LeftFiles(rep.Clean)
		rep.Cleaned = len(rep.Left) == 0
	}
	rep.WorktreeOf = handBack(after, rec.RepoPath, opts.Slug, render)
	return nil
}

// handBack writes the config of a linked worktree that has no entry of its own any more, when its
// main repository is connected: the worktree belongs to that one again. The service would see that
// only after its next start. was is the name of the entry that is gone. handBack returns the name of
// the repository. A file that MCPScope may not write is no error of this change, and `mcpscope
// doctor` shows it.
func handBack(m *manifest.Manifest, folder, was string, opts renderer.Options) string {
	keeper := renderer.KeptBy(m, folder)
	if keeper != "" && renderer.ForgetOutdated(m, keeper, folder, opts) == nil && renderer.TakeReceipts(m, was, keeper, opts) == nil {
		opts.RepoFilter, opts.EnsureExclude = keeper, true
		_, _ = renderer.Render(m, opts)
	}
	return keeper
}
