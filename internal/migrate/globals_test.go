package migrate

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/brandonwie/mcpscope/internal/renderer"
)

// Claude Code writes its settings all day. A write in the middle of an edit was gone when that happened
// more than three times in a row.
func TestAnEditOfAGlobalConfigLosesNoOtherWrite(t *testing.T) {
	s := newSandbox(t)
	path := filepath.Join(s.home, ".claude.json")
	edit := func(writes int) (reads int, err error) {
		s.write(path, "start 0")
		err = editGlobal(path, func(now []byte) ([]byte, error) {
			if reads++; reads <= writes {
				s.write(path, fmt.Sprintf("start %d", reads))
			}
			return append(now, " and MCPScope"...), nil
		})
		return reads, err
	}
	if _, err := edit(6); err != nil || s.read(path) != "start 6 and MCPScope" {
		t.Errorf("%q %v", s.read(path), err)
	}
	reads, err := edit(1000)
	if !errors.Is(err, renderer.ErrFileChanged) || s.read(path) != fmt.Sprintf("start %d", reads) {
		t.Errorf("%q after %d reads: %v", s.read(path), reads, err)
	}
	if left, _ := filepath.Glob(filepath.Join(s.home, ".mcpscope-*")); len(left) > 0 {
		t.Errorf("%v", left)
	}
}

// The settings of Claude Code can move into a folder with dotfiles after a connect. Its restore did
// nothing there, and reported nothing.
func TestARestoreReachesSettingsBehindALink(t *testing.T) {
	s := newSandbox(t)
	s.save(catalog("notion"))
	web := s.newRepo("web-app")
	s.write(filepath.Join(web, ".mcp.json"), `{"mcpServers": {}}`)
	s.git(web, "add", ".mcp.json")
	settings, dotfile := filepath.Join(s.home, ".claude.json"), filepath.Join(s.home, "dotfiles", "claude.json")
	s.write(settings, `{"numStartups": 1}`)
	id := s.connect(web, with("notion"), func(o *AdoptOptions) { o.ClaudeLocalFallback = true }).BackupID
	s.write(dotfile, s.read(settings))
	s.must(os.Remove(settings))
	s.must(os.Symlink("dotfiles/claude.json", settings))

	rep := s.restore(id)
	if text := s.read(dotfile); strings.Contains(text, "/web-app/s/") || !strings.Contains(text, `"numStartups": 1`) {
		t.Errorf("%s\n%q", text, rep.Skipped)
	}
	if target, err := os.Readlink(settings); target != "dotfiles/claude.json" {
		t.Errorf("the link of the owner is gone: %v", err)
	}
	s.restore(rep.UndoBackupID)
	if text := s.read(dotfile); !strings.Contains(text, "/web-app/s/notion") {
		t.Errorf("after the undo: %s", text)
	}
}

// Git can also share such a folder. A connect writes no access token into settings that Git shares, but the undo of a
// disconnect gave them the entries back that they had before.
func TestARestoreWritesNoTokenIntoSettingsThatGitShares(t *testing.T) {
	s := newSandbox(t)
	s.save(catalog("notion"))
	web, dotfiles := s.newRepo("web-app"), s.newRepo("dotfiles")
	s.write(filepath.Join(web, ".mcp.json"), `{"mcpServers": {}}`)
	s.git(web, "add", ".mcp.json")
	settings := filepath.Join(dotfiles, "claude.json")
	s.write(settings, `{"mcpServers": {`+postgresEntry+`}}`)
	s.must(os.Symlink("dotfiles/claude.json", filepath.Join(s.home, ".claude.json")))
	s.connect(web, with("notion"), func(o *AdoptOptions) { o.ClaudeLocalFallback = true })
	if text := s.read(settings); !renderer.HasToken([]byte(text)) {
		t.Fatalf("nothing of MCPScope in %s", text)
	}
	id := s.disconnect("web-app", true).BackupID
	s.git(dotfiles, "add", "claude.json")
	shared := s.read(settings)

	rep := s.restore(id)
	if text := s.read(settings); text != shared {
		t.Errorf("the file that Git shares is not as it was: %s", text)
	}
	if want := "~/dotfiles/claude.json: Git tracks this file, so MCPScope does not change it."; !strings.Contains(strings.Join(rep.Skipped, "\n"), want) {
		t.Errorf("no word about it: %q", rep.Skipped)
	}
	if text := s.read(filepath.Join(web, ".codex", "config.toml")); !renderer.HasToken([]byte(text)) {
		t.Errorf("the other agents have no servers: %s", text)
	}
}

// A file has other permissions while the access token is in it. The same text with those is not yet what
// the backup has.
func TestARestoreBringsThePermissionsBack(t *testing.T) {
	s := newSandbox(t)
	s.save(catalog("notion"))
	web := s.newRepo("web-app")
	file, text := filepath.Join(web, ".mcp.json"), `{"mcpServers": {`+postgresEntry+`}}`
	s.write(file, text)
	s.must(os.Chmod(file, 0o644))
	id := s.connect(web, with("notion")).BackupID
	s.write(file, text) // the owner took the entries out by hand
	s.restore(id)
	if fi, err := os.Stat(file); err != nil || fi.Mode().Perm() != 0o644 || s.read(file) != text {
		t.Errorf("%v %v: %s", fi, err, s.read(file))
	}
}

// A server that a connect took out of a global config cannot come back into a folder, or through a link that leads
// nowhere. The report called both a folder.
func TestARestoreSaysWhyAGlobalConfigCannotChange(t *testing.T) {
	for why, put := range map[string]func(path string) error{
		"a folder is in its place":            func(path string) error { return os.Mkdir(path, 0o755) },
		"it is a link to a file that is gone": func(path string) error { return os.Symlink("dotfiles/claude.json", path) },
	} {
		s := newSandbox(t)
		s.save(catalog("linear"))
		settings := filepath.Join(s.home, ".claude.json")
		s.write(settings, `{"mcpServers": {`+linearEntry+`}}`)
		id := s.connect(s.newRepo("web-app"), with("linear"), func(o *AdoptOptions) {
			o.PruneGlobal, o.Confirm = true, []string{"prune"}
		}).BackupID
		s.must(os.Remove(settings))
		s.must(put(settings))
		s.says(s.restore(id), "~/.claude.json did not come back", why)
	}
}
