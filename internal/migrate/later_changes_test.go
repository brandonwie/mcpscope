package migrate

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

const (
	ownLinear = `"linear": {"type": "http", "url": "https://mcp.linear.app/mcp", "headers": {"X-Own": "key-1"}}`
	tookLater = "A later change took this from you, and it did not come back: "
)

// aboutLater returns the sentences about what later changes took.
func aboutLater(notes []string) []string {
	return slices.DeleteFunc(slices.Clone(notes), func(note string) bool { return !strings.HasPrefix(note, tookLater) })
}

// between makes a connected repository in which the owner worked since then: he has a server with a key under the name of one
// of MCPScope, a link to his settings of Codex, and the same server for all his work.
func between(t *testing.T) (s *sandbox, web, first string) {
	t.Helper()
	s = newSandbox(t)
	s.save(catalog("notion", "linear"))
	web = s.newRepo("web-app")
	s.write(filepath.Join(web, ".mcp.json"), `{"mcpServers": {`+notionEntry+`, `+postgresEntry+`}}`)
	first = s.connect(web, with("notion"), takeover).BackupID
	s.edit("web-app/.mcp.json", `"postgres-local"`, ownLinear+`, "postgres-local"`)
	s.write(s.at(".claude.json"), `{"mcpServers": {`+linearEntry+`}}`)
	s.write(s.at("dotfiles/codex/config.toml"), "model = \"o3\"\n")
	s.must(errors.Join(os.RemoveAll(filepath.Join(web, ".codex")), os.Symlink(s.at("dotfiles/codex"), filepath.Join(web, ".codex"))))
	return s, web, first
}

// A restore takes one change back. What a later one had taken from the owner was gone then, and only the backup of that
// one had it. Nobody would look there.
func TestARestoreNamesWhatALaterChangeTook(t *testing.T) {
	s, web, first := between(t)
	mine := s.work()
	second := s.connect(web, with("linear"), takeover, pruned).BackupID
	notes := aboutLater(s.restore(first).Skipped)
	if len(notes) != 1 || !strings.HasSuffix(notes[0], ". Bring it back with: mcpscope restore "+second) {
		t.Fatalf("%q", notes)
	}
	for _, want := range []string{"the server linear in ~/web-app/.mcp.json", "the link ~/web-app/.codex to ~/dotfiles/codex", "the server linear in ~/.claude.json"} {
		if !strings.Contains(notes[0], want) {
			t.Errorf("it does not name %s: %q", want, notes)
		}
	}
	if s.restore(second); !strings.Contains(s.read(filepath.Join(web, ".mcp.json")), "key-1") {
		t.Errorf("the server did not come back: %s", s.read(filepath.Join(web, ".mcp.json")))
	}
	now := s.work()
	for _, path := range []string{filepath.Join(web, ".codex"), s.at(".claude.json")} {
		if now[path] != mine[path] {
			t.Errorf("%s: %q, want %q", path, now[path], mine[path])
		}
	}
	s.hidden("after both", web)
}

// Most changes take nothing from the owner, and what MCPScope still answers for is not gone.
func TestARestoreNamesOnlyWhatIsGone(t *testing.T) {
	s := newSandbox(t)
	s.save(catalog("notion", "linear", "sentry"))
	web := s.newRepo("web-app")
	s.write(filepath.Join(web, ".mcp.json"), `{"mcpServers": {`+notionEntry+`}}`)
	first := s.connect(web, with("notion"), takeover).BackupID
	middle := s.connect(web, with("linear")).BackupID
	s.restore(s.restore(first).UndoBackupID)
	s.edit("web-app/.mcp.json", `"mcpServers": {`, `"mcpServers": {`+strings.Replace(ownLinear, "linear", "sentry", 1)+`, `)
	last := s.connect(web, with("sentry"), takeover).BackupID
	if rep := s.restore(middle); len(aboutLater(rep.Skipped)) != 0 || !strings.Contains(s.read(filepath.Join(web, ".mcp.json")), "/s/sentry") {
		t.Errorf("sentry is still there through MCPScope: %q", rep.Skipped)
	}
	if notes := aboutLater(s.restore(first).Skipped); len(notes) != 1 || !strings.Contains(notes[0], "the server sentry in ~/web-app/.mcp.json. ") || !strings.HasSuffix(notes[0], last) {
		t.Errorf("%q", notes)
	}
}

// The owner changed a server after MCPScope had taken the first one of this name. The first one comes back with its change,
// so the restore of the later change would leave it there.
func TestARestoreNamesANewerEntry(t *testing.T) {
	s := newSandbox(t)
	s.save(catalog("linear"))
	web := s.newRepo("web-app")
	file := filepath.Join(web, ".mcp.json")
	s.write(file, `{"mcpServers": {`+ownLinear+`}}`)
	first := s.connect(web, with("linear"), takeover).BackupID
	newer := `{"mcpServers": {` + strings.Replace(ownLinear, "key-1", "key-2", 1) + `}}`
	s.write(file, newer)
	s.connect(web, takeover)
	rep := s.restore(first)
	if !strings.Contains(s.read(file), "key-1") || len(rep.Skipped) != 1 {
		t.Fatalf("%q %s", rep.Skipped, s.read(file))
	}
	said, path, _ := strings.Cut(strings.TrimSuffix(rep.Skipped[0], "."), "The backup has a copy in ~/")
	if !strings.HasPrefix(said, "linear in ~/web-app/.mcp.json is as it was before this change.") || s.read(s.at(path)) != newer {
		t.Errorf("%q", rep.Skipped)
	}
}

// Nobody saw the report of a later change that was stopped. The restore of an earlier one puts it behind it, so this one
// has to say what is missing.
func TestARestoreNamesWhatALaterStopTook(t *testing.T) {
	told := 0
	for step := 0; ; step++ {
		s, web, first := between(t)
		mine := s.work()
		if !s.stopAt(step, func() { s.connect(web, with("linear"), takeover, pruned) }) {
			break
		}
		stop := s.last().ID
		rep := s.restore(first)
		notes := aboutStops(rep.Skipped)
		link, _ := os.Readlink(filepath.Join(web, ".codex"))
		gone := !strings.Contains(s.read(filepath.Join(web, ".mcp.json")), "key-1") || link == "" || !strings.Contains(s.read(s.at(".claude.json")), "linear")
		if len(aboutLater(rep.Skipped)) != 0 || gone != (len(notes) == 1) || gone && !slices.Equal(namedBackups(notes), []string{stop}) {
			t.Errorf("gone: %v, %q", gone, rep.Skipped)
		}
		if s.restore(rep.UndoBackupID); gone {
			s.restore(stop)
			s.same("after the undo and the restore of the stopped one", s.work(), mine)
			told++
		}
		if t.Failed() {
			t.Fatalf("stopped before step %d", step)
		}
	}
	if told == 0 {
		t.Error("no stop took anything")
	}
}

// In a folder that is closed at this moment, nobody can tell what is gone. The report says that instead of nothing.
func TestARestoreNamesALaterStopThatItCannotRead(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root can read everything")
	}
	s, web, first := between(t)
	s.write(s.at(".codex/config.toml"), "[mcp_servers.linear]\nurl = \"https://mcp.linear.app/mcp\"\n")
	s.stopAt(4, func() { s.connect(web, with("linear"), takeover, pruned) })
	stop := s.last().ID
	open := func() error { return os.Chmod(s.at(".codex"), 0o700) }
	t.Cleanup(func() { _ = open() })
	s.must(os.Chmod(s.at(".codex"), 0))
	rep := s.restore(first)
	s.must(open())
	notes := aboutStops(rep.Skipped)
	if len(notes) != 1 || !strings.Contains(notes[0], "MCPScope cannot tell what it took: ") || !slices.Equal(namedBackups(notes), []string{stop}) {
		t.Fatalf("%q", rep.Skipped)
	}
	s.restore(rep.UndoBackupID)
	if s.restore(stop); !strings.Contains(s.read(filepath.Join(web, ".mcp.json")), "key-1") {
		t.Errorf("the server did not come back: %s", s.read(filepath.Join(web, ".mcp.json")))
	}
}
