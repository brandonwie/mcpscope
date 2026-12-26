package migrate

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/brandonwie/mcpscope/internal/renderer"
)

// An editor can save a file right before MCPScope puts one there, and after the backup noted that there was none. The
// rename took that one away, a rollback said that nothing was changed, and an undo did not know it.
func TestAFileOfTheOwnerThatComesRightBeforeAWrite(t *testing.T) {
	const mine = `{"mcpServers": {"postgres-local": {"command": "my-postgres"}}}`
	for _, fails := range []bool{false, true} {
		s := newSandbox(t)
		s.save(catalog("notion"))
		web := s.newRepo("web-app")
		s.connect(web, with("notion"))
		login, m := s.worktree(web, "web-app-login"), s.settings()
		file, saved := filepath.Join(login, ".mcp.json"), false
		id, err := withBackup(s.state, BackupRecord{Kind: "connect", RepoSlug: "web-app", RepoPath: web, ManifestPath: s.path}, func(c *change) error {
			return errors.Join(c.save("manifest", "", s.path), c.plan(m), c.savePlaces(m, "web-app", []string{"claude"}, renderer.Options{StateDir: s.state}))
		}, func(c *change) error {
			opts := c.options()
			opts.EnsureExclude = true
			opts.Stopped = func() error {
				if ready, _ := filepath.Glob(filepath.Join(login, renderer.TempLine)); !saved && len(ready) == 1 {
					saved = true
					s.write(file, mine)
				}
				return nil
			}
			if _, err := renderer.Render(m, opts); err != nil || !fails {
				return err
			}
			return errors.New("the disk is full")
		})
		if fails {
			s.mentions(err, "the disk is full")
		} else {
			s.must(err)
			if text := s.read(file); !strings.Contains(text, "my-postgres") || !strings.Contains(text, "/s/notion") {
				t.Errorf("after the change: %s", text)
			}
			s.restore(id)
		}
		// After the restore the repository is still connected, so the file has the servers of MCPScope too.
		if text := s.read(file); !saved || fails && text != mine || !strings.Contains(text, "my-postgres") {
			t.Errorf("fails %v: the file of the owner is %q", fails, text)
		}
	}
}

// The same moment is there when a backup puts a file back where none is.
func TestAnUndoOnlyPutsAFileWhereNothingIs(t *testing.T) {
	s := newSandbox(t)
	bundle, folder := s.at("backup"), s.at("web-app")
	path, saved := filepath.Join(folder, "plugin.json"), &BackedUpItem{EntryType: "file", SnapshotRel: "saved", Mode: 0o640}
	saved.OriginalPath = path
	s.write(filepath.Join(bundle, "saved"), "saved")
	none := BackedUpItem{EntryType: "absent", OriginalPath: path}

	s.must(saved.putBack(bundle, none))
	if fi, err := os.Stat(path); err != nil || fi.Mode().Perm() != 0o640 || s.read(path) != "saved" {
		t.Errorf("%v, %v", fi, err)
	}
	for _, text := range []string{"mine", ""} {
		s.write(path, text)
		if err := saved.putBack(bundle, none); !errors.Is(err, renderer.ErrFileChanged) || s.read(path) != text {
			t.Errorf("%q is %q now, %v", text, s.read(path), err)
		}
	}
	s.must(errors.Join(os.Remove(path), os.Symlink("nowhere", path)))
	err := saved.putBack(bundle, none)
	if target, _ := os.Readlink(path); !errors.Is(err, renderer.ErrFileChanged) || target != "nowhere" {
		t.Errorf("the link leads to %q now, %v", target, err)
	}
	if entries, err := os.ReadDir(folder); err != nil || len(entries) != 1 {
		t.Errorf("the folder has %v, %v", entries, err)
	}
}
