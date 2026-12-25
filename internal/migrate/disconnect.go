package migrate

import (
	"fmt"

	"github.com/brandonwie/mcpscope/internal/gitrepo"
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
	Cleaned    bool             `json:"cleaned"`     // all its entries are out of the files
	Clean      *renderer.Report `json:"clean"`       // null without Clean
	BackupID   string           `json:"backup_id"`   // a restore of it connects the repository again
	Left       []FileNote       `json:"left"`        // files that still have such entries
	WorktreeOf string           `json:"worktree_of"` // the repository that keeps this worktree up to date now, or ""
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
	rep := &DisconnectReport{Removed: opts.Slug, Left: []FileNote{}}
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
	render := renderer.Options{StateDir: opts.StateDir, ClaudeConfigDir: opts.ClaudeConfigDir}
	rec := BackupRecord{Kind: "disconnect", RepoSlug: opts.Slug, RepoPath: repoFolder(repo), ManifestPath: opts.ManifestPath}
	rep.BackupID, err = withBackup(opts.StateDir, rec, func(c *change) error {
		if err := c.save("manifest", "", opts.ManifestPath); err != nil || !opts.Clean {
			return err
		}
		return c.savePlaces(m, opts.Slug, renderer.Agents, render)
	}, func() (err error) {
		if opts.Clean {
			if rep.Clean, err = renderer.CleanAgents(m, opts.Slug, renderer.Agents, render); err != nil {
				return err
			}
		}
		delete(m.Repos, opts.Slug)
		return manifest.Save(opts.ManifestPath, m)
	})
	if err != nil {
		return err
	}
	if opts.Clean {
		rep.Left = leftFiles(rep.Clean)
		rep.Cleaned = len(rep.Left) == 0
	}
	rep.WorktreeOf = handBack(m, rec.RepoPath, render)
	return nil
}

// handBack writes the config of a linked worktree that has no entry of its own any more, when its
// main repository is connected: the worktree belongs to that one again. The service would see that
// only after its next start. It returns the name of the repository. A file that MCPScope may not
// write is no error of this change, and `mcpscope doctor` shows it.
func handBack(m *manifest.Manifest, folder string, opts renderer.Options) string {
	place, err := gitrepo.Locate(folder)
	if err != nil || place.Top != folder || !place.Linked() {
		return ""
	}
	keeper := keeperOf(m, folder, place.Main)
	if keeper != "" {
		opts.RepoFilter, opts.EnsureExclude = keeper, true
		_, _ = renderer.Render(m, opts)
	}
	return keeper
}
