package migrate

import (
	"errors"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/brandonwie/mcpscope/internal/manifest"
)

// A restore that changed nothing made a backup, and it marked the first one as taken back once more. To take that empty
// restore back took only the mark away.
func TestASecondRestoreIsNoChange(t *testing.T) {
	kinds := map[string]func(t *testing.T) (s *sandbox, id string){
		"import": func(t *testing.T) (*sandbox, string) {
			s := newSandbox(t)
			s.save(catalog("notion"))
			claude := filepath.Join(s.home, ".claude.json")
			s.write(claude, `{"mcpServers": {"sentry": {"type": "http", "url": "https://mcp.sentry.dev/mcp", "headers": {"X-Api-Key": "key-1"}}}}`)
			return s, s.importSentry(claude)
		},
		"disconnect without a clean": func(t *testing.T) (*sandbox, string) {
			s := newSandbox(t)
			s.save(catalog("notion"))
			s.connect(s.newRepo("web-app"), with("notion"))
			return s, s.disconnect("web-app", false).BackupID
		},
		"agents": func(t *testing.T) (*sandbox, string) {
			s := newSandbox(t)
			s.save(catalog("notion"))
			s.connect(s.newRepo("web-app"), with("notion"))
			s.edit("web-app/.mcp.json", `"notion": {`, `"notion": {"timeout": 30000,`)
			_, id, err := s.setAgents("web-app", "codex")
			s.must(err)
			return s, id
		},
		"removed server with a key": func(t *testing.T) (*sandbox, string) {
			s := newSandbox(t)
			s.keyed()
			return s, s.remove("sentry").BackupID
		},
		"start over": func(t *testing.T) (*sandbox, string) {
			s := newSandbox(t)
			s.save(catalog("notion"))
			s.connect(s.newRepo("web-app"), with("notion"))
			return s, s.startOver(&manifest.Manifest{SchemaVersion: 1, Broker: s.settings().Broker, Servers: map[string]manifest.ServerConfig{}, Repos: map[string]manifest.RepoConfig{}})
		},
		"trust": func(t *testing.T) (*sandbox, string) {
			s, _, web := trusting(t, ownSettings)
			return s, s.trust(web)
		},
		"lost servers": func(t *testing.T) (*sandbox, string) {
			s, web, _ := lostByGit(t)
			s.update()
			id := s.last().ID
			s.git(web, "checkout", "-q", "-")
			s.update()
			return s, id
		},
	}
	for name, change := range restorable {
		kinds[name] = func(t *testing.T) (*sandbox, string) {
			s := newSandbox(t)
			s.save(catalog("notion"))
			return s, change(s, s.newRepo("web-app"))
		}
	}
	for _, name := range slices.Sorted(maps.Keys(kinds)) {
		t.Run(name, func(t *testing.T) {
			s, id := kinds[name](t)
			work := func() map[string]string {
				files := s.work()
				delete(files, s.at(".mcpscope/vault/tokens.enc")) // each write encrypts it in another way
				return files
			}
			before := work()
			first := s.undo(id)
			mark := s.backup(id).RestoredAt
			if name != "disconnect that came back already" && (first.UndoBackupID == "" || mark == "") {
				t.Fatalf("the first restore did nothing: %+v, marked %q", first, mark)
			}
			after, ids := s.tree(s.home), s.backupIDs()
			rep := s.undo(id)
			if rep.UndoBackupID != "" || len(rep.RestoredItems)+len(rep.RemovedPaths) > 0 || rep.RestoredItems == nil || rep.RemovedPaths == nil {
				t.Errorf("the second restore: %+v", rep)
			}
			s.same("after the second restore", s.tree(s.home), after)
			if now := s.backupIDs(); !slices.Equal(now, ids) || s.backup(id).RestoredAt != mark {
				t.Errorf("the backups were %q, marked %q, and they are %q, marked %q", ids, mark, now, s.backup(id).RestoredAt)
			}
			if first.UndoBackupID != "" {
				s.undo(first.UndoBackupID) // still the way back
				s.same("after the undo", work(), before)
			}
		})
	}
}

// A later change advances the time of the next backup, even on a fast machine.
func TestRepeatedRestoreKeepsTheFirstDate(t *testing.T) {
	s := newSandbox(t)
	s.save(catalog("notion"))
	id := s.connect(s.newRepo("web-app"), with("notion")).BackupID
	s.restore(id)
	first := s.backup(id).RestoredAt
	s.connect(s.newRepo("api-server"), with("notion"))
	if rep := s.restore(id); rep.UndoBackupID != "" || first == "" || s.backup(id).RestoredAt != first {
		t.Fatalf("repeating the restore changed its date or made an empty undo: %+v", rep)
	}
}

// The restore is over then, so nobody has to look at the change any more, although nothing was left to restore.
func TestAStopBeforeTheFirstWriteGetsItsMark(t *testing.T) {
	s := newSandbox(t)
	s.save(catalog("notion"))
	web := s.newRepo("web-app")
	if !s.stopAt(0, func() { s.connect(web, with("notion")) }) {
		t.Fatal("it did not stop")
	}
	stop := s.last()
	if rep := s.restore(stop.ID); rep.UndoBackupID != "" || s.backup(stop.ID).RestoredAt == "" {
		t.Errorf("%+v, %+v", rep, s.backup(stop.ID))
	}
}

// What somebody wrote into an entry of MCPScope went away without a word, and only "agents" named it.
func TestEachChangeNamesWhatAPersonWroteIntoAnEntry(t *testing.T) {
	const why = "~/web-app/.mcp.json: somebody changed the entry notion after MCPScope wrote it. Only the backup"
	for name, change := range map[string]func(s *sandbox, web, connect string) (said []string, id string){
		"disconnect": func(s *sandbox, _, _ string) ([]string, string) {
			rep := s.disconnect("web-app", true)
			return rep.Notes, rep.BackupID
		},
		"restore of the connect": func(s *sandbox, _, connect string) ([]string, string) {
			rep := s.restore(connect)
			return rep.Skipped, rep.UndoBackupID
		},
		"another connect without the agent": func(s *sandbox, web, _ string) ([]string, string) {
			rep := s.connect(web, func(o *AdoptOptions) { o.Vendors = []string{"codex"} })
			return rep.Notes, rep.BackupID
		},
	} {
		t.Run(name, func(t *testing.T) {
			s := newSandbox(t)
			s.save(catalog("notion"))
			web := s.newRepo("web-app")
			connect := s.connect(web, with("notion")).BackupID
			s.edit("web-app/.mcp.json", `"notion": {`, `"notion": {"timeout": 30000,`)
			mine := s.read(s.at("web-app/.mcp.json"))
			said, id := change(s, web, connect)
			named := slices.DeleteFunc(slices.Clone(said), func(line string) bool { return !strings.HasPrefix(line, why) })
			if len(named) != 1 || strings.Contains(named[0], id) != (name == "restore of the connect") {
				t.Errorf("backup %s, %q", id, said)
			}
			if text, _ := os.ReadFile(s.at("web-app/.mcp.json")); strings.Contains(string(text), "30000") {
				t.Errorf("the entry is still there: %s", text)
			}
			if s.undo(id); s.read(s.at("web-app/.mcp.json")) != mine {
				t.Errorf("after the undo: %s", s.read(s.at("web-app/.mcp.json")))
			}
		})
	}
}

// `git init` made a second repository in a bare one.
func TestABareRepositoryNamesItsWorktree(t *testing.T) {
	s := newSandbox(t)
	s.save(catalog("notion"))
	web := s.newRepo("web-app")
	s.git(web, "commit", "-q", "--allow-empty", "-m", "first")
	bare := s.at("bare.git")
	s.git(web, "clone", "-q", "--bare", ".", bare)
	refuses := func(words ...string) {
		t.Helper()
		_, err := Adopt(s.options(bare))
		s.mentions(err, append(words, "~/bare.git is a bare Git repository, so no agent works in it. ")...)
		if !errors.Is(err, ErrWrongFolder) || strings.Contains(err.Error(), "git init") {
			t.Errorf("%v", err)
		}
	}
	refuses("Make a worktree of it with `git worktree add`")
	work := s.at("bare-work")
	s.git(bare, "worktree", "add", "-q", "-b", "work", work)
	refuses("Connect one of its worktrees with: `mcpscope adopt ~/bare-work`")
	s.connect(work, with("notion"), func(o *AdoptOptions) { o.Confirm = []string{"worktree"} })
	refuses("Use one of its worktrees, which are connected as bare-work")
}
