package main

import (
	"errors"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/brandonwie/mcpscope/internal/manifest"
	"github.com/brandonwie/mcpscope/internal/renderer"
	"github.com/brandonwie/mcpscope/internal/scanner"
)

// removal is what remove-repo did. JSON has it as it is.
type removal struct {
	Removed  string           `json:"removed"` // empty when the repository is still connected
	Cleaned  bool             `json:"cleaned"` // nothing that MCPScope wrote is left
	Clean    *renderer.Report `json:"clean"`
	BackupID string           `json:"backup_id"`
	Left     []leftFile       `json:"left"`

	readOnly bool
	gone     bool // the folder is not there any more
}

// leftFile is a config file that still has entries of MCPScope.
type leftFile struct {
	Agent  string `json:"agent"`
	Path   string `json:"path"`
	Reason string `json:"reason"`
	Repair string `json:"repair"`
}

func setupRemoveRepo(fs *flag.FlagSet) action {
	path := manifestFlag(fs)
	clean := fs.Bool("clean", false, "also remove what MCPScope wrote into the repository")
	asJSON := jsonFlag(fs)
	return func(args []string) error {
		r := &removal{Left: []leftFile{}}
		err := updateManifest(*path, func(m *manifest.Manifest) error { return r.run(*path, m, args[0], *clean) })
		if *asJSON && (err == nil || len(r.Left) > 0) {
			if e := printJSON(r); err == nil {
				err = e
			}
		}
		if err == nil && !*asJSON {
			r.print(*clean)
		}
		return err
	}
}

// run takes the repository out of the settings, and with clean also what MCPScope wrote into it.
// It does everything or nothing. The caller holds the lock of the manifest and saved nothing yet.
func (r *removal) run(path string, m *manifest.Manifest, slug string, clean bool) error {
	repo, ok := m.Repos[slug]
	if !ok {
		return unknownRepo(m, slug)
	}
	r.readOnly = len(repo.Vendors) == 0
	var files []string // the config files of the repository
	saved := []string{filepath.Join(manifest.ReceiptsDir(manifest.DefaultStateDir()), slug+".json")}
	if clean {
		root, err := repoFolder(repo.Path)
		if r.gone = err != nil; !r.gone {
			files = repoFiles(root)
		}
		if repo.ClaudeLocalFallback {
			saved = append(saved, renderer.ClaudeConfigPath(""))
		}
	}
	id, err := backUp(manifest.DefaultStateDir(), path, append(saved, files...), func() (err error) {
		if clean {
			if r.Clean, err = renderer.CleanRepo(m, slug); err != nil {
				return err
			}
			if r.Left = leftovers(m, slug, files, r.Clean.Actions); len(r.Left) > 0 {
				return r.leftError(slug)
			}
		}
		delete(m.Repos, slug)
		return manifest.Save(path, m)
	})
	if err != nil {
		return err
	}
	r.Removed, r.BackupID, r.Cleaned = slug, id, clean && !r.gone
	return writeNote(manifest.DefaultStateDir(), id, "repo", slug)
}

// repoFiles lists the config files of all agents in a repository and its worktrees, also those
// that do not exist.
func repoFiles(root string) (files []string) {
	for _, dir := range append([]string{root}, renderer.LinkedWorktrees(root)...) {
		files = append(files, filepath.Join(dir, ".mcp.json"), filepath.Join(dir, renderer.OpenCodeConfigRel))
		for folder, names := range map[string][]string{
			".codex":                        {"config.toml"},
			".agents/plugins/mcpscope-repo": {"plugin.json", "mcp_config.json"},
		} {
			folder = filepath.Join(dir, folder)
			if fi, err := os.Lstat(folder); err == nil && fi.Mode()&os.ModeSymlink != 0 { // version 0.2 made links
				files = append(files, folder)
				continue
			}
			for _, name := range names {
				files = append(files, filepath.Join(folder, name))
			}
		}
	}
	if old, err := renderer.LegacyFiles(root); err == nil {
		for path := range old {
			files = append(files, path)
		}
	}
	slices.Sort(files)
	return files
}

// leftovers looks into the files after a clean. The report of the renderer is not enough: it also
// refuses files in which MCPScope has nothing, and it says nothing about files that Git tracks.
// Only for Claude Code's own settings does the report have to do.
func leftovers(m *manifest.Manifest, slug string, files []string, actions []renderer.Action) []leftFile {
	left := []leftFile{}
	for _, path := range files {
		cfg, err := scanner.InspectConfigFile(filepath.Dir(path), path, configFormat(path))
		if err != nil || !slices.ContainsFunc(cfg.Servers, func(s scanner.DiscoveredServer) bool { return s.AlreadyBrokered }) {
			continue
		}
		note := renderer.Action{Repo: slug, Vendor: configFormat(path), Path: path, Status: "refused_tracked", Detail: "git-tracked attachment"}
		for _, a := range actions {
			if refused(a) && a.Path == path {
				note = a
			}
		}
		file := leftFile{Agent: note.Vendor, Path: path, Repair: "Take the entries of MCPScope out of it by hand"}
		reason, repair := explain(m, note)
		if file.Reason = reason; note.Status != "refused_tracked" && repair != "" {
			file.Repair = repair
		}
		left = append(left, file)
	}
	for _, a := range actions {
		if refused(a) && a.Path == renderer.ClaudeConfigPath("") {
			reason, repair := explain(m, a)
			left = append(left, leftFile{Agent: a.Vendor, Path: a.Path, Reason: reason, Repair: repair})
		}
	}
	return left
}

func (r *removal) leftError(slug string) error {
	lines := []string{fmt.Sprintf("MCPScope may not remove its entries from these files, so it changed nothing, and %s is still connected:", slug)}
	for _, f := range r.Left {
		lines = append(lines, fmt.Sprintf("  %s: %s. %s", tilde(f.Path), f.Reason, f.Repair))
	}
	lines = append(lines, "To disconnect it and leave the files as they are: mcpscope remove-repo "+slug)
	return errors.New(strings.Join(lines, "\n"))
}

func (r *removal) print(clean bool) {
	switch {
	case r.readOnly && !clean:
		say("Disconnected %s. It was connected read only, so its files stay as they are.\n", r.Removed)
	case r.gone:
		say("Disconnected %s. Its folder is gone, so there was nothing to remove from it.\n", r.Removed)
	case clean:
		say("Disconnected %s and removed what MCPScope wrote into it.\n", r.Removed)
	default:
		say("Disconnected %s. What MCPScope wrote into it is still there.\nTo put back the files from before it was connected, pick a backup from: mcpscope backups\n", r.Removed)
	}
	say("Connect it again as it was with: mcpscope restore %s\n", r.BackupID)
}
