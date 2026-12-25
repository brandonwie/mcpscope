package migrate

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// failingLast makes the last step of a change fail, and calls later before each step of the rollback.
func (s *sandbox) failingLast(last int, atFailure func(), later func(step int), change func() error) error {
	s.Helper()
	old := atStep
	defer func() { atStep = old }()
	atStep = func(n int) error {
		if n != last {
			return nil
		}
		atStep = func(step int) error { later(step); return nil }
		atFailure()
		return errors.New("the disk is full")
	}
	return change()
}

// A rollback can fail too. The error said which file was the first in its way, and not which files are
// different now.
func TestARollbackNamesWhatDidNotGoBack(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root can write everywhere")
	}
	s := newSandbox(t)
	s.save(catalog("notion"))
	web := s.newRepo("web-app")
	codex, claude := filepath.Join(web, ".codex", "config.toml"), filepath.Join(web, ".mcp.json")
	s.write(codex, "model = \"o3\"\n")
	s.write(claude, `{"mcpServers": {`+postgresEntry+`}}`)
	before := s.work()
	closed := filepath.Dir(codex)
	t.Cleanup(func() { _ = os.Chmod(closed, 0o700) })

	err := s.failingLast(4, func() { s.must(os.Chmod(closed, 0o500)) }, func(int) {}, func() error {
		_, err := Adopt(s.options(web, with("notion")))
		return err
	})
	id := s.last().ID
	s.mentions(err, "the disk is full", "~/web-app/.codex/config.toml", "permission denied", id, "mcpscope restore "+id)
	if text := err.Error(); strings.Contains(text, "nothing was changed") || strings.Contains(text, ".mcp.json") {
		t.Errorf("the error is not exact: %v", err)
	}
	if text := s.read(claude); strings.Contains(text, "127.0.0.1") {
		t.Errorf("the other files did not go back: %s", text)
	}

	s.must(os.Chmod(closed, 0o700))
	if rep := s.restore(id); len(rep.Skipped) != 0 {
		t.Errorf("%q", rep.Skipped)
	}
	s.same("after the restore", s.work(), before)
}

// Nobody looked whether everything was as before. The error said that nothing was changed, and the only
// copy of the files went away.
func TestARollbackLooksAtTheResult(t *testing.T) {
	s := newSandbox(t)
	s.save(catalog("notion"))
	web := s.newRepo("web-app")
	claude := filepath.Join(web, ".mcp.json")
	s.write(claude, `{"mcpServers": {`+postgresEntry+`}}`)
	err := s.failingLast(4, func() {}, func(int) {
		s.write(claude, "{}\n") // another program writes it all the time
	}, func() error {
		_, err := Adopt(s.options(web, with("notion")))
		return err
	})
	s.mentions(err, "the disk is full", "~/web-app/.mcp.json: somebody else changed it at the same time, so it stays as it is now. What was there before is in ~/.mcpscope/backups/"+s.last().ID+"/objects/")
	if strings.Contains(err.Error(), "nothing was changed") || strings.Contains(err.Error(), "mcpscope restore") {
		t.Errorf("the error is not exact: %v", err)
	}
	_, copied, _ := strings.Cut(err.Error(), "What was there before is in ~")
	if text := s.read(s.home + copied); !strings.Contains(text, "postgres-mcp") || s.read(claude) != "{}\n" {
		t.Errorf("%q, and the copy is %q", s.read(claude), text)
	}
}

// A file of the owner can be in the place of one that MCPScope made: the folder is a link now.
func TestARollbackNeverWritesThroughANewLink(t *testing.T) {
	s := newSandbox(t)
	s.save(catalog("notion"))
	web := s.newRepo("web-app")
	mine := filepath.Join(s.home, "shared", "opencode")
	s.write(filepath.Join(mine, "opencode.json"), `{"theme": "mine"}`)
	shared, folder := s.tree(mine), filepath.Join(web, ".opencode")
	err := s.failingLast(4, func() {
		s.must(os.RemoveAll(folder))
		s.must(os.Symlink(mine, folder))
	}, func(int) {}, func() error {
		_, err := Adopt(s.options(web, with("notion")))
		return err
	})
	s.mentions(err, "the disk is full", "~/web-app/.opencode/opencode.json")
	s.same("the folder of the owner", s.tree(mine), shared)
}
