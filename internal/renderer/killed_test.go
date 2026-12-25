package renderer

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/brandonwie/mcpscope/internal/manifest"
)

// Somebody can kill the program at any moment, also right after it wrote a file. ErrGivenUp does the same to the
// files: nothing comes after it, not even the receipts. The next command has to know all the same what is from
// MCPScope, also when a server of the owner looks like one of MCPScope.
func TestKilledAtEachStep(t *testing.T) {
	r := newSharedRepo(t)
	r.direct(".")
	r.write(".codex/config.toml", "model = \"gpt\"\n[mcp_servers.figma]\ncommand = \"figma\"\n")
	r.write(".git/info/exclude", "/.mcp.json\n")
	before := r.files()
	for _, between := range []bool{true, false} {
		for step, done := 1, false; !done; step++ {
			asked := 0
			_, err := Render(r.m, Options{EnsureExclude: true, Stopped: func() error {
				if asked++; asked < step {
					return nil
				}
				return ErrGivenUp
			}})
			done = err == nil
			if between {
				r.render(Options{})
			}
			r.clean()
			if r.same(fmt.Sprintf("a render between: %v, killed at step %d", between, step), r.files(), before); t.Failed() {
				return
			}
			if step > 500 {
				t.Fatal("it never gets to the end")
			}
		}
	}
}

// killed renders until something is true, and leaves everything there as if somebody had killed the program.
func (r *sharedRepo) killed(o Options, when func() bool) {
	r.t.Helper()
	dead := false
	o.EnsureExclude, o.Stopped = true, func() error {
		if dead = dead || when(); dead {
			return ErrGivenUp
		}
		return nil
	}
	if _, err := Render(r.m, o); !dead || err != nil && !errors.Is(err, ErrGivenUp) { // after the last file it is no error
		r.t.Fatal(dead, err)
	}
}

// record returns what MCPScope knows about its files, "" when that is nothing.
func (r *sharedRepo) record() string {
	raw, _ := os.ReadFile(filepath.Join(manifest.ReceiptsDir(filepath.Join(r.home, "state")), "web-app.json"))
	return string(raw)
}

// Before MCPScope writes a file it notes what comes. Whether it came, the file tells later, also when somebody
// changed it in between.
func TestWhatCameAfterAKill(t *testing.T) {
	announced := func(r *sharedRepo) func() bool {
		return func() bool { return strings.Contains(r.record(), `"next"`) }
	}
	add := func(r *sharedRepo, rel, group, entry string) { // as the owner does it
		r.write(rel, strings.Replace(r.read(rel), group, group+entry, 1))
	}
	t.Run("the file", func(t *testing.T) {
		r := newSharedRepo(t)
		r.direct()
		r.onlyDirect()
		r.killed(Options{}, func() bool { return r.files()[filepath.Join(r.dir, OpenCodeConfigRel)] != "" })
		add(r, OpenCodeConfigRel, `"servers": {`, `"linear": {"type": "local", "command": ["linear"]},`)
		r.clean()
		if text := r.read(OpenCodeConfigRel); !strings.Contains(text, "linear") || strings.Contains(text, "playwright") || strings.Contains(text, "postgres-local") {
			t.Error(text)
		}
	})
	t.Run("the folder is away for a while", func(t *testing.T) {
		r := newSharedRepo(t)
		r.direct()
		r.onlyDirect()
		before := r.files()
		r.killed(Options{}, func() bool { return r.files()[filepath.Join(r.dir, OpenCodeConfigRel)] != "" })
		r.must(os.Rename(r.dir, r.dir+"-away"))
		r.render(Options{}) // now nothing tells whether the file came
		r.must(os.Rename(r.dir+"-away", r.dir))
		r.clean()
		r.same("after the disconnect", r.files(), before)
	})
	t.Run("no takeover", func(t *testing.T) {
		r := newSharedRepo(t)
		r.direct(".")
		before := r.files()
		r.killed(Options{Takeover: true}, announced(r))
		r.clean()
		r.same("after the disconnect", r.files(), before)
	})
	t.Run("no takeover of a file that MCPScope wrote before", func(t *testing.T) {
		r := newSharedRepo(t)
		r.direct(".")
		text := r.read(".mcp.json")
		add(r, ".mcp.json", `"mcpServers": {`, `"linear": {"command": "linear"}, `)
		before := r.files()
		r.write(".mcp.json", text)
		r.m.Repos["web-app"].Servers["playwright"] = manifest.ServerToggle{}
		r.render(Options{})
		add(r, ".mcp.json", `"mcpServers": {`, `"linear": {"command": "linear"}, `)
		r.m.Repos["web-app"].Servers["playwright"] = manifest.ServerToggle{Enabled: true}
		r.killed(Options{Takeover: true}, announced(r))
		r.clean()
		r.same("after the disconnect", r.files(), before)
	})
	t.Run("a file without servers", func(t *testing.T) {
		r := newSharedRepo(t)
		plugin := filepath.Join(r.dir, pluginDir)
		r.killed(Options{}, func() bool { return r.files()[filepath.Join(plugin, "plugin.json")] != "" })
		if !Wrote(filepath.Join(r.home, "state"), plugin, func(string) []string { return []string{digest(nil)} }) {
			t.Error("the plugin counts as one of somebody else")
		}
	})
}

// A change that was stopped goes back by itself only when nobody else worked on the files since then. MCPScope writes
// them again and again, so it has to remember the last text that somebody else left there.
func TestWhoWorkedOnAFile(t *testing.T) {
	r := newSharedRepo(t)
	state, file := filepath.Join(r.home, "state"), filepath.Join(r.dir, ".mcp.json")
	check := func(when string, want bool, text string) {
		t.Helper()
		if got := Wrote(state, file, func(string) []string { return []string{"", digest(nil), digest([]byte(text))} }); got != want {
			t.Errorf("%s: %v", when, got)
		}
	}
	turn := func(on bool) {
		r.m.Repos["web-app"].Servers["notion"] = manifest.ServerToggle{Enabled: on}
		r.render(Options{})
	}
	first := `{"mcpServers": {"figma": {"command": "my-figma"}}}`
	r.write(".mcp.json", first)
	turn(true)
	turn(false)
	check("only MCPScope wrote it since then", true, first)

	second := strings.Replace(r.read(".mcp.json"), `"mcpServers"`, `"inputs": [], "mcpServers"`, 1)
	r.write(".mcp.json", second)
	check("the owner wrote it last", false, second)
	r.render(Options{}) // it has nothing to change there
	check("the owner wrote it before MCPScope looked", false, first)
	turn(true)
	check("the owner wrote it before MCPScope did", false, first)
	check("only MCPScope wrote it since the owner", true, second)

	record := filepath.Join(manifest.ReceiptsDir(state), "web-app.json")
	r.must(os.WriteFile(record, []byte(strings.ReplaceAll(r.record(), "from_sha256", "unknown")), 0o600))
	check("an older version wrote it", false, second)
	r.render(Options{})
	check("the text that it left", true, r.read(".mcp.json"))
}

// Another program can write a file while MCPScope works on it. Then MCPScope starts again from the new text.
func TestAFileThatChangesAtTheSameTime(t *testing.T) {
	r := newSharedRepo(t)
	const group = `"mcpServers": {`
	r.write(".mcp.json", "{"+group+`"figma": {"command": "figma"}}}`)
	names := []string{"figma", "notion"}
	r.render(Options{Stopped: func() error {
		if n := len(names); n < 8 {
			names = append(names, fmt.Sprintf("other-%d", n))
			r.write(".mcp.json", strings.Replace(r.read(".mcp.json"), group, group+`"`+names[n]+`": {"command": "other"}, `, 1))
		}
		return nil
	}})
	for _, name := range names {
		if text := r.read(".mcp.json"); !strings.Contains(text, `"`+name+`"`) {
			t.Errorf("%s got lost: %s", name, text)
		}
	}
	if text := r.record(); strings.Contains(text, `"next"`) || strings.Contains(text, `"was_sha256"`) {
		t.Errorf("the record still waits for a change: %s", text)
	}
}

// linkedAgents are those whose folder can be a link to one of the owner.
var linkedAgents = []struct{ agent, link, file, text string }{
	{"codex", ".codex", "config.toml", "model = \"gpt\"\n[mcp_servers.figma]\ncommand = \"figma\"\n"},
	{"agy", pluginDir, "mcp_config.json", `{"mcpServers": {"figma": {"command": "figma"}}}`},
}

// linked makes a repository with such a link, and returns a PATH with a git that does something as soon as the
// link is gone. MCPScope asks Git then whether it sees the files there.
func linked(t *testing.T, agent, link, file, text, then string) (r *sharedRepo, path string) {
	t.Helper()
	r = newSharedRepo(t)
	r.write("../dotfiles/"+file, text)
	r.link(filepath.Join(r.home, "dotfiles"), link)
	repo := r.m.Repos["web-app"]
	repo.Vendors = []string{agent}
	r.m.Repos["web-app"] = repo
	git, err := exec.LookPath("git")
	r.must(err)
	tools := t.TempDir()
	script := fmt.Sprintf("#!/bin/sh\nlink='%s'\n[ -L \"$link\" ] || %s\nexec %s \"$@\"\n", filepath.Join(r.dir, link), then, git)
	r.must(os.WriteFile(filepath.Join(tools, "git"), []byte(script), 0o755))
	return r, tools + ":" + os.Getenv("PATH")
}

// The folder of an agent can be a link to a folder of the owner. MCPScope has to take the link away before
// Git says whether it sees the files there. When somebody killed it then, the next command found no link and no
// file, and the servers behind the link were gone without a word.
func TestKilledWhenALinkIsGone(t *testing.T) {
	if path := os.Getenv("KILLED_RENDER"); path != "" { // the program that gets killed
		m, err := manifest.Load(path)
		if err == nil {
			_, err = Render(m, Options{EnsureExclude: true, Takeover: true})
		}
		t.Fatalf("nobody killed it: %v", err)
	}
	for _, tc := range linkedAgents {
		back := func(r *sharedRepo) {
			t.Helper()
			if target, err := os.Readlink(filepath.Join(r.dir, tc.link)); target != filepath.Join(r.home, "dotfiles") {
				r.t.Fatalf("the link did not come back: %q %v", target, err)
			}
		}
		for name, next := range map[string]func(r *sharedRepo){
			"a render": func(r *sharedRepo) {
				rep, err := Render(r.m, Options{EnsureExclude: true})
				if err != nil || !rep.Refused {
					r.t.Fatalf("%+v %v", rep, err)
				}
				if a := r.about(rep, tc.link); a.Detail != "a command that was stopped had taken the link to ~/dotfiles away, so it comes back" {
					r.t.Errorf("%+v", a)
				}
				back(r)
			},
			"another connect": func(r *sharedRepo) {
				r.render(Options{Takeover: true})
				if text := r.read(tc.link + "/" + tc.file); !strings.Contains(text, "figma") || !strings.Contains(text, "/mcp/r/") {
					r.t.Errorf("the servers of the owner did not come: %s", text)
				}
				if rep := r.clean(); r.about(rep, tc.link).Status != "replaced_link" {
					r.t.Errorf("%+v", rep)
				}
				r.must(os.RemoveAll(filepath.Join(r.dir, tc.link)))
				r.link(filepath.Join(r.home, "dotfiles"), tc.link)
			},
			"a disconnect": func(r *sharedRepo) {},
			"a check": func(r *sharedRepo) {
				for status, how := range map[string]Options{"drift": {CheckOnly: true}, "would_update": {DryRun: true}} {
					rep, err := Render(r.m, how)
					if a := r.about(rep, tc.link); err != nil || a.Status != status || !rep.Refused {
						r.t.Errorf("%+v %v", rep, err)
					}
				}
			},
			"an empty folder": func(r *sharedRepo) { // it came before the file
				r.must(os.Mkdir(filepath.Join(r.dir, tc.link), 0o755))
			},
			"the owner put the link back, and took it away again": func(r *sharedRepo) {
				r.link(filepath.Join(r.home, "dotfiles"), tc.link)
				if rep, err := Render(r.m, Options{EnsureExclude: true}); err != nil || r.about(rep, tc.link).Status != "refused_foreign" {
					r.t.Errorf("%+v %v", rep, err)
				}
				r.must(os.Remove(filepath.Join(r.dir, tc.link)))
				r.render(Options{})
				r.clean()
				if _, err := os.Lstat(filepath.Join(r.dir, tc.link)); !os.IsNotExist(err) {
					r.t.Errorf("a link that the owner removed came back: %v", err)
				}
				r.link(filepath.Join(r.home, "dotfiles"), tc.link)
			},
			"the owner put the link back, and another connect": func(r *sharedRepo) {
				r.link(filepath.Join(r.home, "dotfiles"), tc.link)
				r.render(Options{Takeover: true})
				r.clean()
				r.must(os.RemoveAll(filepath.Join(r.dir, tc.link)))
				r.link(filepath.Join(r.home, "dotfiles"), tc.link)
			},
			"a new folder of the owner": func(r *sharedRepo) {
				text := strings.ReplaceAll(tc.text, "figma", "notion") // a name that MCPScope needs too
				r.write(tc.link+"/"+tc.file, text)
				for _, want := range []string{"replaced_link", ""} { // it says it once
					rep, err := Render(r.m, Options{EnsureExclude: true})
					if a := r.about(rep, tc.link); err != nil || !rep.Refused || a.Status != want {
						r.t.Errorf("%+v %v", rep, err)
					}
				}
				if rep := r.clean(); r.about(rep, tc.link).Status != "replaced_link" || r.read(tc.link+"/"+tc.file) != text { // and at the end
					r.t.Errorf("%+v", rep)
				}
				r.must(os.RemoveAll(filepath.Join(r.dir, tc.link)))
				r.link(filepath.Join(r.home, "dotfiles"), tc.link)
			},
		} {
			t.Run(tc.agent+", "+name, func(t *testing.T) {
				r, path := linked(t, tc.agent, tc.link, tc.file, tc.text, "kill -9 $PPID")
				before, settings := r.files(), filepath.Join(r.home, "state", "manifest.json")
				r.must(manifest.Save(settings, r.m))
				cmd := exec.Command(os.Args[0], "-test.run=^TestKilledWhenALinkIsGone$")
				cmd.Env = append(os.Environ(), "KILLED_RENDER="+settings, "PATH="+path)
				if out, err := cmd.CombinedOutput(); err == nil || !strings.Contains(err.Error(), "killed") {
					t.Fatalf("%v %s", err, out)
				}
				if _, err := os.Lstat(filepath.Join(r.dir, tc.link)); !os.IsNotExist(err) {
					t.Fatal("the link is still there", err)
				}
				next(r)
				r.clean()
				back(r)
				r.same("at the end", r.files(), before)
				if text := r.record(); text != "" {
					t.Errorf("the record still knows %s", text)
				}
			})
		}
	}
}

// The link also comes back when MCPScope cannot write the file that takes its place.
func TestALinkComesBackWithoutTheFile(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root may write everywhere")
	}
	for _, tc := range linkedAgents {
		r, path := linked(t, tc.agent, tc.link, tc.file, tc.text, `mkdir -m 500 "$link"`)
		before := r.files()
		t.Run(tc.agent, func(t *testing.T) {
			t.Setenv("PATH", path)
			if _, err := Render(r.m, Options{EnsureExclude: true, Takeover: true}); !errors.Is(err, os.ErrPermission) {
				t.Fatal(err)
			}
		})
		r.clean()
		r.same(tc.agent, r.files(), before)
	}
}
