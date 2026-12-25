package renderer

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/brandonwie/mcpscope/internal/manifest"
)

const (
	codexFile  = ".codex/config.toml"
	notionOff  = "[mcp_servers.notion]\nenabled = false\n"
	notionHead = "[mcp_servers.notion]\n"
)

// ownCodex writes the settings that the person has for Codex in every folder. Without a text there are none.
func (r *sharedRepo) ownCodex(text string) {
	r.t.Helper()
	path := filepath.Join(r.home, ".codex", "config.toml")
	err := os.MkdirAll(filepath.Dir(path), 0o755)
	if text != "" && err == nil {
		err = os.WriteFile(path, []byte(text), 0o600)
	} else if err == nil {
		err = os.RemoveAll(path)
	}
	if err != nil {
		r.t.Fatal(err)
	}
}

// settled checks that MCPScope finds nothing to do in any file, and that it writes none.
func (r *sharedRepo) settled(when string) {
	r.t.Helper()
	before := map[string]string{}
	for _, rel := range r.configs {
		before[rel] = r.read(rel)
	}
	for _, opts := range []Options{{CheckOnly: true}, {}} {
		rep, err := Render(r.m, opts)
		if err != nil || rep.Refused || rep.Drifted {
			r.t.Errorf("%s: %+v %v", when, rep, err)
			continue
		}
		for _, a := range rep.Actions {
			if a.Status != "unchanged" {
				r.t.Errorf("%s: %+v", when, a)
			}
		}
	}
	for rel, text := range before {
		if got := r.read(rel); got != text {
			r.t.Errorf("%s: %s changed from\n%s\nto\n%s", when, rel, text, got)
		}
	}
}

// says returns the text of a config of Codex after a table got the line that turns its server on.
func says(text, name string) string {
	header := "[mcp_servers." + name + "]\n"
	return strings.Replace(text, header, header+"enabled = true\n", 1)
}

// Codex puts the settings of a person and the file in a folder together, key by key. So a server that is on
// here stayed off for Codex, and nobody said a word.
func TestAServerThatIsOnIsOnInCodexToo(t *testing.T) {
	r := newSharedRepo(t)
	wt := filepath.Join(r.home, "web-app-fix")
	runGit(t, r.dir, "worktree", "add", "-b", "fix", wt)
	inWorktree := func() string {
		raw, err := os.ReadFile(filepath.Join(wt, codexFile))
		if err != nil {
			t.Fatal(err)
		}
		return string(raw)
	}
	r.render(Options{})
	before, beside := r.read(codexFile), inWorktree()
	others := map[string]string{}
	for _, rel := range r.configs {
		if rel != codexFile {
			others[rel] = r.read(rel)
		}
	}

	r.ownCodex("model = \"gpt\"\n\n" + notionOff)
	if rep := r.render(Options{CheckOnly: true}); !rep.Drifted {
		t.Errorf("the check does not see that Codex leaves notion out: %+v", rep.Actions)
	}
	r.render(Options{})
	if got, want := r.read(codexFile), says(before, "notion"); got != want {
		t.Errorf("the file is\n%s\nand not\n%s", got, want)
	}
	if got, want := inWorktree(), says(beside, "notion"); got != want {
		t.Errorf("the file in the worktree is\n%s\nand not\n%s", got, want)
	}
	for rel, text := range others {
		if got := r.read(rel); got != text {
			t.Errorf("%s changed to\n%s", rel, got)
		}
	}
	r.settled("right after that")
	r.ownCodex("model = \"gpt\"\n")
	r.settled("when the settings of the person no longer turn it off")
	r.clean()
	if _, err := os.Stat(filepath.Join(r.dir, codexFile)); !os.IsNotExist(err) {
		t.Errorf("the file of MCPScope is still there: %v", err)
	}
}

// The line comes only where Codex would leave a server out that is on. Every other file stays as it is, to
// the last byte: most people have written nothing like that, and their files must not change with an update.
func TestNoOtherSettingsOfThePersonChangeAFile(t *testing.T) {
	for name, own := range map[string]string{
		"no settings":           "",
		"only a comment":        "[mcp_servers.notion]\n# enabled = false\n",
		"on":                    "[mcp_servers.notion]\nenabled = true\n",
		"a key Codex ignores":   "[mcp_servers.notion]\ndisabled = true\n",
		"another server":        "[mcp_servers.linear]\nenabled = false\n",
		"a server of a profile": "[profiles.work.mcp_servers.notion]\nenabled = false\n",
		"an empty gateway":      "[mcp_servers.mcpscope]\nenabled = false\n",
		"damaged":               notionOff + "[mcp_servers.linear\n",
	} {
		t.Run(name, func(t *testing.T) {
			r := newSharedRepo(t)
			r.render(Options{})
			r.ownCodex(own)
			r.settled(name)
		})
	}
	t.Run("nobody may read them", func(t *testing.T) {
		if os.Geteuid() == 0 {
			t.Skip("the administrator reads every file")
		}
		r := newSharedRepo(t)
		r.render(Options{})
		r.ownCodex(notionOff)
		if err := os.Chmod(filepath.Join(r.home, codexFile), 0); err != nil {
			t.Fatal(err)
		}
		r.settled("nobody may read them")
	})
	t.Run("a server that is off", func(t *testing.T) {
		r := newSharedRepo(t)
		r.m = r.turn("notion", manifest.ServerToggle{})
		r.render(Options{})
		r.ownCodex(notionOff)
		r.settled("it is off")
	})
	t.Run("a repository without Codex", func(t *testing.T) {
		r := newSharedRepo(t)
		r.m = r.changed(func(_ *manifest.Manifest, repo *manifest.RepoConfig) { repo.Vendors = []string{"claude"} })
		r.configs = []string{".mcp.json"}
		r.render(Options{})
		r.ownCodex(notionOff)
		r.settled("it has no Codex")
		if _, err := os.Stat(filepath.Join(r.dir, codexFile)); !os.IsNotExist(err) {
			t.Error(err)
		}
	})
}

// withServers connects the repository with one server of each kind: linear is off, github comes through the
// gateway, and Codex starts postgres-local and playwright itself, but playwright is off.
func (r *sharedRepo) withServers() {
	r.m = r.changed(func(m *manifest.Manifest, repo *manifest.RepoConfig) {
		for name, on := range map[string]manifest.ServerToggle{"linear": {}, "github": {Enabled: true, Exposure: "gateway"}} {
			m.Servers[name] = manifest.ServerConfig{Transport: "http", URL: "https://" + name + ".example.com/mcp", BrokerID: name, AuthTier: "broker"}
			repo.Servers[name] = on
		}
		for name, on := range map[string]manifest.ServerToggle{"postgres-local": {Enabled: true}, "playwright": {}} {
			m.Servers[name] = manifest.ServerConfig{Transport: "stdio", Command: name}
			repo.Servers[name] = on
		}
	})
}

// A person can write the same thing in other ways, and can turn off a local command or the gateway too.
func TestEveryServerThatThePersonTurnedOffIsOn(t *testing.T) {
	r := newSharedRepo(t)
	r.withServers()
	r.render(Options{})
	want := r.read(codexFile)
	r.ownCodex("[mcp_servers]\nnotion = { enabled = false }\nplaywright.enabled = false\nlinear.enabled = false\n\n" +
		"[mcp_servers.postgres-local]\nenabled = false\n\n[mcp_servers.\"mcpscope\"]\nenabled = false # not now\n")
	r.render(Options{})
	for _, name := range []string{"notion", "postgres-local", "mcpscope"} {
		want = says(want, name)
	}
	if got := r.read(codexFile); got != want {
		t.Errorf("the file is\n%s\nand not\n%s", got, want)
	}
	r.settled("right after that")
}

// Most switches write no file, because the service does the work. This one needs the file.
func TestASwitchTurnsTheServerOnInCodex(t *testing.T) {
	r := newSharedRepo(t)
	on, off := r.m, r.turn("notion", manifest.ServerToggle{})
	step := func(from, to *manifest.Manifest) *Report {
		t.Helper()
		rep, err := RenderChange(from, to, "web-app", r.opts)
		if err != nil || rep.Refused {
			t.Fatalf("%+v %v", rep, err)
		}
		r.m = to
		return rep
	}
	r.m = off
	r.render(Options{})
	r.ownCodex(notionOff)
	want := says(r.read(codexFile), "notion")
	if rep := step(off, on); len(rep.Actions) != 1 || rep.Actions[0].Status != "updated" || r.read(codexFile) != want {
		t.Errorf("after turning it on: %+v\n%s", rep.Actions, r.read(codexFile))
	}
	r.settled("it is on")
	if rep := step(on, off); len(rep.Actions) != 0 {
		t.Errorf("turning it off is the work of the service: %+v", rep.Actions)
	}
	r.settled("it is off again")
	r.ownCodex("")
	if rep := step(off, on); len(rep.Actions) != 0 {
		t.Errorf("Codex has the server without a new file: %+v", rep.Actions)
	}
}

// The line is MCPScope's own, also when its receipt does not know it: a stop between the two files leaves an
// old receipt, and some people have found this repair themselves.
func TestTheLineIsNoChangeByHand(t *testing.T) {
	r := newSharedRepo(t)
	r.render(Options{})
	plain := r.read(codexFile)
	r.write(codexFile, says(plain, "notion"))
	r.settled("the settings of the person say nothing")
	r.write(codexFile, says(plain, "notion"))
	r.ownCodex(notionOff)
	r.settled("the settings of the person turn it off")
	r.clean()
	if _, err := os.Stat(filepath.Join(r.dir, codexFile)); !os.IsNotExist(err) {
		t.Errorf("the file of MCPScope is still there: %v", err)
	}

	r.render(Options{})
	r.write(codexFile, strings.Replace(says(plain, "notion"), "enabled = true\n", "enabled = true\ntool_timeout_sec = 9\n", 1))
	if rep, err := Render(r.m, r.opts); err != nil || !rep.Refused {
		t.Errorf("MCPScope writes over a change by hand: %+v %v", rep, err)
	}
	// An entry of the person that MCPScope replaces takes no line along.
	r.ownCodex("")
	r.write(codexFile, notionHead+"enabled = true\nurl = \"https://mcp.notion.com/mcp\"\n")
	r.render(Options{Takeover: true})
	if got := r.read(codexFile); got != plain {
		t.Errorf("the file is\n%s\nand not\n%s", got, plain)
	}
}

// Two entries for one server stop Codex when one is a command and the other an address. Only the file in the
// folder tells whether they meet there.
func TestClashesAreWhatStopsCodex(t *testing.T) {
	r := newSharedRepo(t)
	r.withServers()
	r.ownCodex(`[mcp_servers]
github = { command = "github" } # MCPScope writes no table for it
sentry = { command = "sentry" }
notion = { command = "notion", enabled = false }
linear.command = "linear"

[mcp_servers.postgres-local]
url = "http://127.0.0.1:5432/mcp"

[mcp_servers.playwright]
url = "http://127.0.0.1:8931/mcp"
`)
	clashes := func() []CodexClash { return codexServers(r.opts.codexSettings()).Clashes(r.m, "web-app", r.dir) }
	if got := clashes(); len(got) != 0 {
		t.Errorf("there is no file in the folder yet: %+v", got)
	}
	r.render(Options{})
	want := []CodexClash{
		{"linear", "a command", "an address"}, {"notion", "a command", "an address"},
		{"playwright", "an address", "a command"}, {"postgres-local", "an address", "a command"},
	}
	if got := clashes(); !reflect.DeepEqual(got, want) {
		t.Errorf("Codex does not start because of %+v, and not because of %+v", want, got)
	}
	if got := CodexClashes(&manifest.Manifest{}, r.m, "web-app", r.opts); len(got) != len(want) || got[0].Repair != "codex mcp remove linear" {
		t.Errorf("a new connection does not say it: %+v", got)
	}
	if got := CodexClashes(r.m, r.m, "web-app", r.opts); len(got) != 0 {
		t.Errorf("a change that changes nothing about it: %+v", got)
	}

	r.write(codexFile, "# nothing of MCPScope\n")
	if got := clashes(); len(got) != 0 {
		t.Errorf("the file has none of them: %+v", got)
	}
	r.render(Options{})
	r.ownCodex("[mcp_servers.notion]\nurl = \"https://mcp.notion.com/mcp\"\n\n[mcp_servers.postgres-local]\ncommand = \"psql\"\n")
	if got := clashes(); len(got) != 0 {
		t.Errorf("both sides have the same kind of entry: %+v", got)
	}
	r.m = r.changed(func(_ *manifest.Manifest, repo *manifest.RepoConfig) { repo.Vendors = []string{"claude"} })
	r.ownCodex("[mcp_servers.notion]\ncommand = \"notion\"\n")
	if got := clashes(); len(got) != 0 {
		t.Errorf("the repository has no Codex any more: %+v", got)
	}
}

// Between a change of the settings of the person and the next time that MCPScope writes the file, Codex leaves
// the server out.
func TestLeftOutUntilTheFileSaysIt(t *testing.T) {
	r := newSharedRepo(t)
	r.withServers()
	left := func() []string { return codexServers(r.opts.codexSettings()).LeftOut(r.m, "web-app", r.dir) }
	r.ownCodex(notionOff + "[mcp_servers.mcpscope]\nenabled = false\n")
	if got := left(); len(got) != 0 {
		t.Errorf("there is no file in the folder yet: %v", got)
	}
	r.ownCodex("")
	r.render(Options{})
	r.ownCodex(notionOff + "[mcp_servers.mcpscope]\nenabled = false\n[mcp_servers.linear]\nenabled = false\n[mcp_servers.sentry]\nenabled = false\n" +
		"[mcp_servers.postgres-local]\nenabled = false\nurl = \"http://127.0.0.1:5432/mcp\"\n") // this one stops Codex
	if got := left(); !reflect.DeepEqual(got, []string{"mcpscope", "notion"}) {
		t.Errorf("Codex leaves out %v", got)
	}
	on := r.m
	r.m = r.turn("notion", manifest.ServerToggle{})
	if got := left(); !reflect.DeepEqual(got, []string{"mcpscope"}) {
		t.Errorf("notion is off here: %v", got)
	}
	r.m = on
	r.render(Options{})
	if got := left(); len(got) != 0 {
		t.Errorf("the file says that they are on: %v", got)
	}
}
