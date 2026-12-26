package migrate

import (
	"errors"
	"fmt"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// A connect takes a link of the owner away for a moment, and when somebody kills it then, the next command puts the
// link back. In the meantime Git can have removed the empty folder around it, or the whole worktree. Then the connect,
// the disconnect and the restore all failed, and only the backup of the killed connect had the servers of the owner. Or
// somebody kills it a moment later: the unfinished file in the new folder looked like one of the owner, so the link stayed
// away, and MCPScope said that it is gone since then.
func TestALinkThatIsGoneTogetherWithItsFolder(t *testing.T) {
	both := func(agent string) func(o *AdoptOptions) {
		return func(o *AdoptOptions) { o.Vendors = []string{"claude", agent} }
	}
	if agent := os.Getenv("KILLED_CONNECT"); agent != "" { // the program that gets killed
		s := &sandbox{T: t, state: os.Getenv("MCPSCOPE_STATE_DIR"), path: os.Getenv("MCPSCOPE_MANIFEST")}
		s.connect(filepath.Join(os.Getenv("HOME"), "web-app"), with("notion"), takeover, both(agent))
		t.Fatal("nobody killed it")
	}
	git, err := exec.LookPath("git")
	if err != nil {
		t.Fatal(err)
	}
	for name, c := range map[string]struct {
		agent, link string
		remove      []string // for Git, in the main folder, or nothing for an unfinished file
		said        string   // in the report
	}{
		"the worktree":          {"codex", "web-app-login/.codex", []string{"worktree", "remove", "--force", "../web-app-login"}, "~/web-app-login is gone, so its files did not come back."},
		"the folders around it": {"agy", "web-app/.agents/plugins/mcpscope-repo", []string{"clean", "-fdq"}, ""},
		"an unfinished file":    {"codex", "web-app/.codex", nil, ""},
	} {
		for what, next := range map[string]func(s *sandbox, web string) (notes []string){
			"a connect": func(s *sandbox, web string) []string {
				rep := s.connect(web, with("notion"), takeover, both(c.agent))
				return append(rep.Notes, s.restore(rep.BackupID).Skipped...)
			},
			"a disconnect": func(s *sandbox, _ string) []string {
				rep := s.disconnect("web-app", true)
				if len(rep.Left) != 0 {
					s.Errorf("%+v", rep)
				}
				return rep.Notes
			},
			"a restore": func(s *sandbox, _ string) []string { return s.restore(s.last().ID).Skipped },
		} {
			t.Run(name+", "+what, func(t *testing.T) {
				s := newSandbox(t)
				s.save(catalog("notion"))
				web, link := s.newRepo("web-app"), s.at(c.link)
				login := s.worktree(web, "web-app-login")
				s.write(s.at("dotfiles/config.toml"), "model = \"o3\"\n")
				s.write(s.at("dotfiles/mcp_config.json"), `{"mcpServers": {`+linearEntry+`}}`)
				s.must(errors.Join(os.MkdirAll(filepath.Dir(link), 0o755), os.Symlink(s.at("dotfiles"), link)))
				s.write(filepath.Join(web, ".mcp.json"), twoServers)
				before := s.work()

				bin := t.TempDir()
				s.must(os.WriteFile(filepath.Join(bin, "git"), fmt.Appendf(nil, "#!/bin/sh\n[ -L '%s' ] || kill -9 $PPID\nexec '%s' \"$@\"\n", link, git), 0o755))
				cmd := exec.Command(os.Args[0], "-test.run=^TestALinkThatIsGoneTogetherWithItsFolder$")
				cmd.Env = append(os.Environ(), "KILLED_CONNECT="+c.agent, "PATH="+bin+":"+os.Getenv("PATH"))
				if out, err := cmd.CombinedOutput(); err == nil || !strings.Contains(err.Error(), "killed") {
					t.Fatalf("%v %s", err, out)
				}

				if c.remove == nil {
					notes := filepath.Join(s.state, "backups", s.last().ID, notesFile)
					lines := strings.Split(strings.TrimSpace(s.read(notes)), "\n") // the last one took the link away
					s.write(notes, s.read(notes)+strings.Replace(lines[len(lines)-1], link, filepath.Join(link, "config.toml"), 1))
					s.write(filepath.Join(link, ".mcpscope-17.tmp"), "Bearer 1")
				} else {
					s.git(web, c.remove...)
					if _, err := os.Stat(filepath.Dir(link)); !os.IsNotExist(err) {
						t.Fatal("the folder is still there", err)
					}
				}
				if _, err := os.Stat(login); err != nil {
					maps.DeleteFunc(before, func(path, _ string) bool { return strings.HasPrefix(path, login) })
				}
				if notes := next(s, web); !strings.Contains(strings.Join(notes, " "), c.said) {
					t.Errorf("%q", notes)
				}
				s.same("at the end", s.work(), before)
				if left := s.records(); len(left) != 0 {
					t.Errorf("MCPScope still remembers %q", left)
				}
			})
		}
	}
}
