package migrate

import (
	"fmt"
	"slices"
	"strings"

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
	Notes      []string         `json:"notes"`       // sentences about a change before this one that was stopped, about servers of the owner, and about changed entries that went away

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
	rec := BackupRecord{Kind: "disconnect", RepoSlug: opts.Slug, RepoPath: repoFolder(repo), ManifestPath: opts.ManifestPath}
	var notes []string
	back := newHandBack(after, opts.Slug, rec.RepoPath, renderer.Folders(m, opts.Slug), render)
	rep.BackupID, err = withBackup(opts.StateDir, rec, func(c *change) error {
		if err := c.save("manifest", "", opts.ManifestPath); err != nil {
			return err
		}
		if err := c.plan(after); err != nil {
			return err
		}
		if opts.Clean {
			if err := c.savePlaces(m, opts.Slug, renderer.Agents, render); err != nil {
				return err
			}
		}
		back.save(c)
		return nil
	}, func(c *change) (err error) {
		if opts.Clean {
			clean := render
			clean.Writing, clean.Links = c.writing, linksBefore(opts.StateDir, rec.RepoPath)
			var lost []string
			if rep.Clean, lost, err = CleanAgents(m, opts.Slug, renderer.Agents, clean); err != nil {
				return err
			}
			rep.Notes = append(rep.Notes, lost...)
		}
		if opts.Clean && back.keeper == "" { // else its main repository goes on there
			given, err := c.giveBack(inFolders(renderer.Folders(m, opts.Slug), renderer.Agents))
			if err != nil {
				return err
			}
			notes = backNotes(given)
		}
		notes = append(notes, whereabouts(m, after, opts.StateDir, opts.Slug)...)
		if !opts.Clean && back.keeper == "" {
			notes = append(notes, renderer.ExposedNotes(m, opts.Slug, render)...)
		}
		if err := manifest.Save(opts.ManifestPath, after); err != nil {
			return err
		}
		back.write(c)
		return nil
	})
	if err != nil {
		return err
	}
	if opts.Clean {
		rep.Left = LeftFiles(rep.Clean)
		rep.Cleaned = len(rep.Left) == 0
	}
	rep.Notes = append(rep.Notes, notes...)
	rep.WorktreeOf, rep.BlockedFiles = back.keeper, append(rep.BlockedFiles, back.blocked...)
	if rep.WorktreeOf == "" {
		rep.Notes = append(rep.Notes, hiddenNotes(rep.Clean)...)
	}
	return nil
}

// handBack gives a linked worktree back to its main repository when its own entry goes away. The service would see only
// after its next start that the worktree belongs to that one again. The entries of the main repository take the place of
// those of the worktree, together with what the owner had written into them. So this is a part of the change that takes the
// entry away, and it leaves all other worktrees alone.
type handBack struct {
	m       *manifest.Manifest // without the entry
	was     string             // the name of the entry
	folder  string
	folders []string // that the entry kept up to date
	keeper  string   // the main repository, "" when it is not connected
	opts    renderer.Options
	blocked []FileNote // the files that the main repository cannot write, or the folder. That is no error of the change
}

func newHandBack(m *manifest.Manifest, was, folder string, folders []string, opts renderer.Options) *handBack {
	return &handBack{m: m, was: was, folder: folder, folders: folders, keeper: renderer.KeptBy(m, folder), opts: opts}
}

// save puts everything into the backup that write can change.
func (h *handBack) save(c *change) {
	if h.keeper != "" {
		h.failed(c.savePlaces(h.m, h.keeper, h.m.Repos[h.keeper].Vendors, h.opts, h.folders...))
	}
}

func (h *handBack) failed(err error) {
	if err != nil {
		h.blocked = append(h.blocked, FileNote{Path: h.folder, Reason: err.Error()})
	}
}

// write writes the config of the worktree for its main repository. Without a backup of it, everything stays as it is.
func (h *handBack) write(c *change) {
	if h.keeper == "" || len(h.blocked) > 0 {
		return
	}
	opts := h.opts
	opts.Writing, opts.RepoFilter, opts.EnsureExclude = c.writing, h.keeper, true
	opts.EachFolder = func(dir string, write func() ([]renderer.Action, error)) (err error) {
		if slices.Contains(h.folders, dir) {
			_, err = write()
		}
		return err
	}
	err := renderer.ForgetOutdated(h.m, h.keeper, h.folder, opts)
	if err == nil {
		err = renderer.TakeReceipts(h.m, h.was, h.keeper, opts)
	}
	if err == nil {
		var rep *renderer.Report
		if rep, err = renderer.Render(h.m, opts); rep != nil {
			for _, a := range rep.Actions {
				if strings.HasPrefix(a.Status, "refused") {
					h.blocked = append(h.blocked, fileNote(a))
				}
			}
		}
	}
	h.failed(err)
}
