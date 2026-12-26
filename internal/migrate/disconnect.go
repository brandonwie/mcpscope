package migrate

import (
	"fmt"
	"slices"
	"strings"

	"github.com/brandonwie/mcpscope/internal/manifest"
	"github.com/brandonwie/mcpscope/internal/renderer"
	"github.com/brandonwie/mcpscope/internal/words"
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
	Notes      []string         `json:"notes"`       // sentences about what went away, and about a change before this one that was stopped

	// Files of this worktree that WorktreeOf could not write, so their agents have none of its servers.
	BlockedFiles []FileNote `json:"blocked_files"`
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
	rep := &DisconnectReport{Removed: opts.Slug, Left: []FileNote{}, Notes: []string{}, BlockedFiles: []FileNote{}}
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
	keeper, agents := renderer.KeptBy(after, repoFolder(repo)), renderer.Agents // agents are those whose files get clean
	if !opts.Clean {
		agents = leaveWith(repo, after.Repos[keeper])
	}
	changed, err := renderer.ChangedEntries(m, opts.Slug, agents, render)
	if err != nil {
		return err
	}
	cleaned := &renderer.Report{}
	rec := BackupRecord{Kind: "disconnect", RepoSlug: opts.Slug, RepoPath: repoFolder(repo), ManifestPath: opts.ManifestPath}
	rep.BackupID, err = withBackup(opts.StateDir, rec, func(c *change) error {
		if err := c.save("manifest", "", opts.ManifestPath); err != nil {
			return err
		}
		if err := c.plan(after); err != nil || len(agents) == 0 {
			return err
		}
		return c.savePlaces(m, opts.Slug, agents, render)
	}, func(c *change) (err error) {
		if len(agents) > 0 {
			clean := render
			clean.Writing = c.writing
			if cleaned, err = renderer.CleanAgents(m, opts.Slug, agents, clean); err != nil {
				return err
			}
		}
		return manifest.Save(opts.ManifestPath, after)
	})
	if err != nil {
		return err
	}
	rep.Left = LeftFiles(cleaned)
	if opts.Clean {
		rep.Clean, rep.Cleaned, keeper = cleaned, len(rep.Left) == 0, ""
	}
	rep.Notes = append(rep.Notes, wentOut(cleaned, changed, keeper)...)
	var blocked []FileNote
	rep.WorktreeOf, blocked = handBack(after, rec.RepoPath, opts.Slug, render)
	rep.BlockedFiles = append(rep.BlockedFiles, blocked...)
	return nil
}

// leaveWith returns the agents that lose their servers with the entry of a worktree, because the main repository is not
// connected for them. Nobody would keep their files up to date, and the entries in them lead to a name that is gone.
func leaveWith(worktree, keeper manifest.RepoConfig) []string {
	if len(keeper.Vendors) == 0 { // nobody keeps the files up to date
		return nil
	}
	return slices.DeleteFunc(slices.Clone(worktree.Vendors), func(v string) bool { return slices.Contains(keeper.Vendors, v) })
}

// wentOut says what the cleaning took away. keeper is the main repository that is not connected for these agents, or "" when
// somebody asked for the cleaning: then only the changed entries count. See ChangedEntries.
func wentOut(cleaned *renderer.Report, changed map[string]string, keeper string) (notes []string) {
	nameLostChanges(cleaned, changed)
	var files, agents []string
	for _, a := range cleaned.Actions {
		if a.Status != "removed" && a.Status != "updated" {
			continue
		}
		files, agents = append(files, renderer.Tilde(a.Path)), append(agents, words.Agent(a.Vendor))
		if changed[a.Path] != "" {
			notes = append(notes, renderer.Tilde(a.Path)+": "+a.Detail+".")
		}
	}
	if keeper == "" || len(files) == 0 {
		return notes
	}
	why := fmt.Sprintf("The entries of MCPScope went out of %s, because %s has no servers for %s.", words.List(files), keeper, words.List(slices.Compact(agents)))
	return append([]string{why}, notes...)
}

// handBack writes the config of a linked worktree that has no entry of its own any more, when its
// main repository is connected: the worktree belongs to that one again. The service would see that
// only after its next start. was is the name of the entry that is gone. handBack returns the name of
// the repository, and the files of the worktree that it could not write. That is no error of this change.
func handBack(m *manifest.Manifest, folder, was string, opts renderer.Options) (keeper string, blocked []FileNote) {
	if keeper = renderer.KeptBy(m, folder); keeper == "" {
		return "", nil
	}
	err := renderer.ForgetOutdated(m, keeper, folder, opts)
	if err == nil {
		err = renderer.TakeReceipts(m, was, keeper, opts)
	}
	if err == nil {
		opts.RepoFilter, opts.EnsureExclude = keeper, true
		var rep *renderer.Report
		rep, err = renderer.Render(m, opts)
		if rep != nil {
			others := slices.DeleteFunc(renderer.Folders(m, keeper), func(dir string) bool { return renderer.SameFolder(dir, folder) })
			for _, a := range rep.Actions {
				if strings.HasPrefix(a.Status, "refused") && (within([]string{folder}, a.Path) || !within(others, a.Path)) {
					blocked = append(blocked, fileNote(a))
				}
			}
		}
	}
	if err != nil {
		blocked = append(blocked, FileNote{Path: folder, Reason: err.Error()})
	}
	return keeper, blocked
}
