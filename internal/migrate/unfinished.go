package migrate

import (
	"fmt"
	"os"
	"slices"

	"github.com/brandonwie/mcpscope/internal/manifest"
	"github.com/brandonwie/mcpscope/internal/renderer"
)

// Unfinished is a change that somebody stopped in the middle, and that still needs him: he never saw its report.
type Unfinished struct {
	RepoSlug, RepoPath string // empty for the global configs
	Note, Repair       string // what it left, and the command that helps
	Out                string // takes MCPScope out of the folder again, when it has something there although nothing is connected
}

// UnfinishedChanges finds them, the newest first. A change that is still at work looks the same, but it holds the lock
// of the settings. Then this finds none, because nobody waits for that one here: the next command can say it. So the
// caller must not have the lock.
func UnfinishedChanges(stateDir, manifestPath string) []Unfinished {
	if len(openChanges(stateDir, manifestPath)) == 0 || manifest.Locked(manifestPath) {
		return nil
	}
	return openChanges(stateDir, manifestPath) // the change that had the lock can be over by now
}

func openChanges(stateDir, manifestPath string) (list []Unfinished) {
	all, _ := ListBackups(stateDir) // `mcpscope backups` says when nobody can read them
	var named []string
	for i := range all {
		rec := &all[i]
		if !rec.canTell() || !rec.isOpen(all, manifestPath) || slices.Contains(named, rec.ID) {
			continue
		}
		if _, err := os.Stat(rec.RepoPath); rec.RepoPath != "" && err != nil {
			continue // with the whole folder, all its files are gone
		}
		s, err := lookAt(stateDir, rec, all)
		u := Unfinished{RepoSlug: rec.RepoSlug, RepoPath: rec.RepoPath, Repair: "Take it back with: mcpscope restore " + rec.ID}
		switch {
		case err != nil:
			u.Note = fmt.Sprintf("and MCPScope cannot tell what it left: %s.", err)
		case s.redo != "" && s.did:
			u.Note, u.Repair = "so a part of it can be missing.", "Finish it with: mcpscope restore "+s.redo
			named = append(named, s.redo)
		case len(s.gone)+len(s.away) > 0:
			u.Note = "and since then this is gone: " + inWords(slices.Concat(s.gone, s.away)) + "."
		case s.half && s.did:
			u.Note = "so only a part of it is done."
		default:
			continue
		}
		u.Note = "The last " + rec.words() + " was stopped in the middle, " + u.Note
		if err == nil && rec.RepoPath != "" && connectedAt(s.now, rec.RepoPath) == "" {
			if connectedAt(s.before, rec.RepoPath) == "" {
				u.Out = "mcpscope restore " + rec.ID
			} else if s.redo != "" { // it was about to take MCPScope out
				u.Out = "mcpscope restore " + s.redo
			}
		}
		list = append(list, u)
	}
	return list
}

// canTell reports whether lookAt knows what the change was about: a folder, a server, or the global configs.
func (rec *BackupRecord) canTell() bool {
	return rec.item("manifest") != nil && (rec.RepoPath != "" || rec.Server != "" || rec.isImport())
}

// words name a change for somebody who does not work in its folder at the moment.
func (rec *BackupRecord) words() string {
	what := "change"
	switch {
	case rec.RestoreOf != "":
		what = "restore"
	case rec.isImport():
		return "import"
	case rec.Server != "":
		what = "removal"
	}
	switch {
	case rec.RepoPath != "":
		return what + " of " + renderer.Tilde(rec.RepoPath)
	case rec.Server != "":
		return what + " of " + rec.Server
	}
	return what + " of an import"
}

// OnlyCopies says by the ID of a backup what its owner has nowhere else: what a change took that was stopped, and the
// servers that went away with their file.
func OnlyCopies(stateDir string) (only map[string][]string, err error) {
	all, err := ListBackups(stateDir)
	only = map[string][]string{}
	for i := range all {
		if items := all[i].onlyCopies(stateDir); len(items) > 0 {
			only[all[i].ID] = items
		}
	}
	return only, err
}

func (rec *BackupRecord) onlyCopies(stateDir string) (only []string) {
	switch {
	case rec.RestoredAt != "":
	case rec.Kind == "lost":
		for _, f := range rec.stillLost() {
			for _, server := range f.Servers {
				only = append(only, "the server "+server+" in "+renderer.Tilde(f.Path))
			}
		}
	case !rec.Finished() && rec.canTell():
		s, err := lookAt(stateDir, rec, nil)
		only = slices.Concat(s.gone, s.away)
		if err != nil {
			only = append(only, "something that MCPScope cannot read")
		}
	}
	return only
}
