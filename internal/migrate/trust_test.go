package migrate

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/brandonwie/mcpscope/internal/audit"
	"github.com/brandonwie/mcpscope/internal/renderer"
)

const (
	ownSettings = "model = \"gpt-5-codex\"\n"
	laterWork   = "\n[projects.\"/dev/api-server\"]\ntrust_level = \"trusted\"\n"
)

// trusting is a sandbox with a repository and global settings of Codex.
func trusting(t *testing.T, settings string) (s *sandbox, codex, web string) {
	t.Helper()
	s = newSandbox(t)
	s.save(catalog("notion"))
	codex, web = filepath.Join(s.home, ".codex", "config.toml"), s.newRepo("web-app")
	s.write(codex, strings.ReplaceAll(settings, "WEB", web))
	return s, codex, web
}

func (s *sandbox) trust(folder string) (id string) {
	s.Helper()
	state, at, err := PlanTrust(folder)
	s.must(err)
	id, err = TrustCodex(s.state, s.path, "web-app", folder, state, at)
	s.must(err)
	return id
}

// trusts fails when Codex has another answer for a folder.
func (s *sandbox) trusts(when, folder, want string) {
	s.Helper()
	if got := audit.LoadCodexTrust().In(folder); got != want {
		s.Errorf("%s: %s is %s, not %s", when, folder, got, want)
	}
}

func TestTrustComesBackWordForWord(t *testing.T) {
	for name, settings := range map[string]string{
		"an empty file":            "",
		"other settings":           ownSettings + laterWork,
		"no line break at the end": `model = "gpt-5-codex"`,
		"a no":                     "[projects.\"WEB\"] # for now\ntrust_level = 'untrusted'\n",
		"a no without a break":     "[projects.\"WEB\"]\ntrust_level = \"untrusted\"",
	} {
		t.Run(name, func(t *testing.T) {
			s, codex, web := trusting(t, settings)
			s.must(os.Chmod(codex, 0o640))
			before := s.tree(filepath.Dir(codex))
			id := s.trust(web)
			s.trusts("after the change", web, audit.Trusted)
			trusted := s.tree(filepath.Dir(codex))
			if rec := s.backup(id); rec.Kind != "trust" || rec.RepoSlug != "web-app" || rec.RepoPath != "" || !rec.Finished() {
				t.Errorf("%+v", rec)
			}

			rep := s.undo(id)
			s.same("after the restore", s.tree(filepath.Dir(codex)), before)
			if len(rep.Skipped)+len(rep.RemovedPaths) != 0 || !slices.Equal(rep.RestoredItems, []string{codex}) || s.backup(id).RestoredAt == "" {
				t.Errorf("%+v", rep)
			}
			again := s.undo(rep.UndoBackupID)
			s.same("after the undo of the restore", s.tree(filepath.Dir(codex)), trusted)
			if s.backup(id).RestoredAt != "" {
				t.Error("the list says that the backup is restored")
			}
			s.undo(again.UndoBackupID)
			s.same("after the undo of the undo", s.tree(filepath.Dir(codex)), before)
		})
	}
}

// Codex can get the answer from a person while MCPScope asks for it too.
func TestTrustThatIsThereChangesNothing(t *testing.T) {
	s, codex, web := trusting(t, "[projects.\"WEB\"]\ntrust_level = 'trusted'\n")
	before := s.read(codex)
	if id := s.trust(web); id != "" || s.read(codex) != before || len(s.backupIDs()) != 0 {
		t.Errorf("%q %q\n%s", id, s.backupIDs(), s.read(codex))
	}
}

// Codex writes its settings too. What it changed after the change of MCPScope stays.
func TestTrustGoesBackBesideLaterWork(t *testing.T) {
	s, codex, web := trusting(t, ownSettings)
	id := s.trust(web)
	s.write(codex, s.read(codex)+laterWork)
	rep := s.undo(id)
	if got := s.read(codex); got != ownSettings+laterWork || len(rep.Skipped) != 0 {
		t.Errorf("%q\n%s", rep.Skipped, got)
	}
	s.write(codex, "personality = \"friendly\"\n"+s.read(codex))
	s.undo(rep.UndoBackupID)
	s.trusts("after the undo of the restore", web, audit.Trusted)
	if got := s.read(codex); !strings.HasPrefix(got, "personality = \"friendly\"\n"+ownSettings+laterWork) {
		t.Error(got)
	}

	s.write(codex, strings.Replace(s.read(codex), "web-app\"]\ntrust_level = \"trusted\"", "web-app\"]\ntrust_level = \"untrusted\"", 1))
	now := s.read(codex)
	rep = s.undo(id)
	s.trusts("after a no", web, audit.Refused)
	s.says(rep, "~/web-app", "changed since then", "stays")
	if len(rep.RestoredItems) != 0 || s.read(codex) != now {
		t.Errorf("%+v\n%s", rep, s.read(codex))
	}
}

func TestTrustGoesBackBehindALink(t *testing.T) {
	s, codex, web := trusting(t, ownSettings)
	id, dotfile := s.trust(web), filepath.Join(s.home, "dotfiles", "codex.toml")
	s.write(dotfile, s.read(codex)+laterWork)
	s.must(os.Remove(codex))
	s.must(os.Symlink(dotfile, codex))
	rep := s.undo(id)
	if got := s.read(dotfile); got != ownSettings+laterWork || !slices.Equal(rep.RestoredItems, []string{dotfile}) {
		t.Errorf("%+v\n%s", rep, got)
	}
	s.undo(rep.UndoBackupID)
	s.trusts("after the undo of the restore", web, audit.Trusted)
	if target, err := os.Readlink(codex); target != dotfile {
		t.Errorf("the link of the owner is gone: %v", err)
	}
}

func TestTrustCannotGoBack(t *testing.T) {
	s, codex, web := trusting(t, ownSettings)
	id := s.trust(web)
	refuses := func(words ...string) {
		t.Helper()
		now := s.read(codex)
		_, err := Undo(s.state, id)
		s.mentions(err, append(words, "~/.codex/config.toml")...)
		if s.read(codex) != now || len(s.backupIDs()) != 1 || s.backup(id).RestoredAt != "" {
			t.Errorf("%q\n%s", s.backupIDs(), s.read(codex))
		}
	}
	trusted := s.read(codex)
	s.write(codex, trusted+"[tui\n")
	refuses("line 5")
	s.write(codex, "projects = { \""+web+"\" = { trust_level = \"trusted\" } }\n")
	refuses("in another form than Codex does")
	s.must(os.Remove(codex))
	refuses("no such file")
}

// during makes a change while Codex writes its settings, right before one of the steps. That step fails
// when there is an error for it.
func (s *sandbox) during(step int, codex string, fail error, change func()) {
	old := atStep
	defer func() { atStep = old }()
	atStep = func(n int) error {
		if n != step {
			return nil
		}
		atStep = old
		s.write(codex, s.read(codex)+laterWork)
		return fail
	}
	change()
}

func TestTrustLosesNoWriteOfCodex(t *testing.T) {
	s, codex, web := trusting(t, ownSettings)
	var id string
	s.during(0, codex, nil, func() { id = s.trust(web) })
	s.trusts("after the change", web, audit.Trusted)
	rep := s.undo(id)
	if got := s.read(codex); got != ownSettings+laterWork {
		t.Errorf("after the restore:\n%s", got)
	}
	s.write(codex, ownSettings)
	s.during(0, codex, nil, func() { rep = s.undo(rep.UndoBackupID) })
	s.trusts("after the undo of the restore", web, audit.Trusted)
	s.trusts("after the undo of the restore", "/dev/api-server", audit.Trusted)
}

func TestATrustThatStopsCanBeTakenBack(t *testing.T) {
	s, codex, web := trusting(t, ownSettings)
	stopped := s.stopAt(0, func() { s.trust(web) })
	stop := s.last()
	if !stopped || stop.Finished() || s.read(codex) != ownSettings {
		t.Fatalf("it did not stop before the change: %+v\n%s", stop, s.read(codex))
	}
	s.undo(stop.ID)
	if got := s.read(codex); got != ownSettings {
		t.Errorf("stopped before the change:\n%s", got)
	}
	trusted, err := renderer.SetCodexTrust(ownSettings, web, "trusted")
	s.must(err)
	s.write(codex, trusted) // its owner does it, so it is not the change that never came
	if rep := s.undo(stop.ID); s.read(codex) != trusted || !slices.Equal(rep.Skipped, []string{"Whether Codex trusts ~/web-app changed since then, so it stays as it is."}) {
		t.Errorf("trusted by its owner: %q\n%s", rep.Skipped, s.read(codex))
	}
	s.write(codex, ownSettings)
	after := s.trust(web)
	s.editBackup(after, unfinished)
	s.undo(after)
	if got := s.read(codex); got != ownSettings {
		t.Errorf("stopped right after the change:\n%s", got)
	}

	id := s.trust(web)
	stopped = s.stopAt(0, func() { s.undo(id) })
	undo := s.last()
	if !stopped || undo.RestoreOf != id || undo.Finished() {
		t.Errorf("%+v", undo)
	}
	if rep := s.undo(undo.ID); len(rep.Skipped) != 0 || s.read(codex) != trusted {
		t.Errorf("%q\n%s", rep.Skipped, s.read(codex))
	}
}

// Everything goes back after an error, but what Codex wrote in the same moment stays.
func TestATrustThatFailsLeavesNothing(t *testing.T) {
	s, codex, web := trusting(t, ownSettings)
	full := errors.New("the disk is full")
	s.during(0, codex, full, func() {
		_, err := TrustCodex(s.state, s.path, "web-app", web, audit.NotTrusted, web)
		s.mentions(err, "nothing was changed", "the disk is full")
	})
	if s.read(codex) != ownSettings+laterWork || len(s.backupIDs()) != 0 {
		t.Errorf("%q\n%s", s.backupIDs(), s.read(codex))
	}
	s.write(codex, ownSettings)
	id := s.trust(web)
	s.during(0, codex, full, func() {
		_, err := Undo(s.state, id)
		s.mentions(err, "nothing was changed", "the disk is full")
	})
	s.trusts("after the error", web, audit.Trusted)
	if !strings.Contains(s.read(codex), laterWork) || s.last().ID != id || s.last().RestoredAt != "" {
		t.Errorf("%+v\n%s", s.last(), s.read(codex))
	}
}
