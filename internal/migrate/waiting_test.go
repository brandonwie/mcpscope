package migrate

import (
	"bytes"
	"path/filepath"
	"runtime"
	"testing"
	"time"
)

// waiting starts work right before a step of the next change, and lets the change go on as soon as work waits for the
// lock of the settings. The channel gets what came of it.
func (s *sandbox) waiting(step int, work func() error) <-chan error {
	s.Helper()
	old, done, ended := atStep, make(chan error, 1), make(chan struct{})
	s.Cleanup(func() { atStep = old })
	atStep = func(n int) error {
		if n != step {
			return nil
		}
		atStep = old
		go func() { done <- work(); close(ended) }()
		for stacks := make([]byte, 1<<20); !bytes.Contains(stacks[:runtime.Stack(stacks, true)], []byte("manifest.waitForLock(")); {
			select {
			case <-ended:
				s.Error("it did not wait for the change")
				return nil
			case <-time.After(time.Millisecond):
			}
		}
		return nil
	}
	return done
}

// Somebody can ask for the restore of a change that is still at work. The restore waited, but it went by the backup as
// it was before that: the server of the owner was lost, and the backup said that the change had not finished.
func TestARestoreThatWaitedForItsChange(t *testing.T) {
	s := newSandbox(t)
	s.save(catalog("linear"))
	web := s.newRepo("web-app")
	s.write(filepath.Join(web, ".mcp.json"), `{"mcpServers": {"linear": {"command": "my-linear"}}}`)
	before := s.tree(web)

	var rep *RestoreReport
	done := s.waiting(2, func() (err error) { rep, err = Undo(s.state, s.last().ID); return err })
	id := s.connect(web, with("linear"), takeover).BackupID
	s.must(<-done)
	if len(rep.Skipped) > 0 {
		t.Errorf("%q", rep.Skipped)
	}
	s.same("after the restore", s.tree(web), before)
	if rec := s.backup(id); rec.CompletedAt == "" || rec.RestoredAt == "" || len(s.settings().Repos) > 0 {
		t.Errorf("the backup says finished %q, restored %q, and connected is %v", rec.CompletedAt, rec.RestoredAt, s.settings().Repos)
	}
	s.takeBack(rep.UndoBackupID)
	if _, connected := s.settings().Repos["web-app"]; !connected {
		t.Error("nobody can take the restore back")
	}
}
