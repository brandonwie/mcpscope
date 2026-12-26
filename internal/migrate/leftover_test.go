package migrate

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"testing"
)

// Nobody knows of a backup that has no receipt yet, or none any more. It kept copies of config files with keys for ever,
// also after its owner had deleted all backups.
func TestWhatAStopLeavesOfABackup(t *testing.T) {
	s := newSandbox(t)
	s.save(catalog("notion"))
	web := s.newRepo("web-app")
	backups := filepath.Join(s.state, "backups")
	rec := BackupRecord{Kind: "connect", RepoSlug: "web-app", RepoPath: web, ManifestPath: s.path}
	left := func() (id string) {
		t.Helper()
		defer func() {
			if cause := recover(); cause != any(stop{}) {
				t.Fatal(cause)
			}
		}()
		_, _ = withBackup(s.state, rec, func(c *change) error {
			id = c.ID
			s.must(c.save("manifest", "", s.path))
			gone, err := dropLeftovers(s.state) // of a command that works with other settings at the same time
			if len(gone) > 0 || err != nil || IsLeftover(s.state, id) {
				t.Errorf("a change that is at work lost its backup: %q %v", gone, err)
			}
			panic(stop{})
		}, func(*change) error { return nil })
		return id
	}
	there := func(id string) bool {
		_, err := os.Stat(filepath.Join(backups, id))
		return !errors.Is(err, os.ErrNotExist)
	}
	s.write(filepath.Join(backups, "my-own", "notes.txt"), "mine")

	first := left()
	if !there(first) || !IsLeftover(s.state, first) || len(s.backupIDs()) != 0 {
		t.Fatalf("nothing is left of it: %v", s.backupIDs())
	}
	id := s.connect(web, with("notion")).BackupID
	if there(first) || !slices.Equal(s.backupIDs(), []string{id}) {
		t.Errorf("the next change did not delete it: %v", s.backupIDs())
	}

	second := left()
	if gone, err := DeleteBackups(s.state, []string{second}); err != nil || !slices.Equal(gone, []string{second}) || there(second) {
		t.Errorf("%q %v", gone, err)
	}
	third := left()
	s.must(os.Remove(filepath.Join(backups, id, "receipt.json"))) // a delete was stopped behind its first step
	if gone, err := DeleteBackups(s.state, nil); err != nil || len(gone) > 0 || there(third) || there(id) || !there("my-own") {
		t.Errorf("%q %v", gone, err)
	}
}
