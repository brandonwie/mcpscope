package migrate

import (
	"strings"
	"testing"

	"github.com/brandonwie/mcpscope/internal/manifest"
)

// withDirect returns settings with a remote server and one that each agent starts itself. The entry of that
// one is a plain command, so only the records of MCPScope tell that it is its own.
func withDirect() *manifest.Manifest {
	m := catalog("notion")
	m.Servers["postgres-local"] = manifest.ServerConfig{Transport: "stdio", Command: "postgres-mcp", StdioMode: "direct"}
	return m
}

// knowsItsOwn connects a repository again and disconnects it. Then nothing of MCPScope may be left in these
// folders, or it does not know its own entries any more.
func (s *sandbox) knowsItsOwn(repo string, folders ...string) {
	s.Helper()
	s.connect(repo)
	if rep := s.disconnect(connectedAt(s.settings(), repo), true); !rep.Cleaned {
		s.Errorf("not clean: %+v", rep.Left)
	}
	for path, text := range s.tree(append(folders, repo)...) {
		if strings.Contains(text, "127.0.0.1") || strings.Contains(text, "postgres-mcp") {
			s.Errorf("an entry of MCPScope is left in %s: %s", path, text)
		}
	}
}

// Taking a change back cleaned the config files of every agent, also those that the change did not touch. So
// the restore of a disconnect that left the files alone deleted them, when the repository had been read only.
func TestARestoreTouchesOnlyWhatItsChangeTouched(t *testing.T) {
	only := func(agents ...string) func(*AdoptOptions) { return func(o *AdoptOptions) { o.Vendors = agents } }
	readOnly := func(o *AdoptOptions) { o.ShadowOnly, o.Confirm = true, []string{"untrack"} }
	for name, tc := range map[string]struct {
		before func(s *sandbox, web string)
		change func(s *sandbox, web string) (id string)
	}{
		"a disconnect of a repository that was read only": {
			func(s *sandbox, web string) {
				s.connect(web, with("notion", "postgres-local"))
				s.connect(web, readOnly)
			},
			func(s *sandbox, web string) string { return s.disconnect("web-app", false).BackupID },
		},
		"a disconnect that left a file without the access token": { // Git hides that one too
			func(s *sandbox, web string) {
				s.connect(web, only("codex"), with("postgres-local"))
				m, off := s.settings(), false
				repo := m.Repos["web-app"]
				repo.Gateway = &off
				m.Repos["web-app"] = repo
				s.save(m)
				s.update()
				s.connect(web, readOnly)
			},
			func(s *sandbox, web string) string { return s.disconnect("web-app", false).BackupID },
		},
		"a connect for one agent, over the files that a disconnect left": {
			func(s *sandbox, web string) {
				s.connect(web, with("notion", "postgres-local"))
				s.disconnect("web-app", false)
			},
			func(s *sandbox, web string) string { return s.connect(web, only("claude"), with("notion")).BackupID },
		},
	} {
		t.Run(name, func(t *testing.T) {
			s := newSandbox(t)
			s.save(withDirect())
			web := s.newRepo("web-app")
			tc.before(s, web)
			before := s.work()
			id := tc.change(s, web)
			after := s.work()

			rep := s.restore(id)
			s.same("after the restore", s.work(), before)
			if rep = s.restore(rep.UndoBackupID); len(rep.Skipped) != 0 {
				t.Errorf("%q", rep.Skipped)
			}
			s.same("after the undo", s.work(), after)
			s.knowsItsOwn(web)
		})
	}
}
