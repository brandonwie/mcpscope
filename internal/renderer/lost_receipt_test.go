package renderer

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/brandonwie/mcpscope/internal/manifest"
)

// When MCPScope is killed in the middle of a render, the config files are written, but nothing says that
// MCPScope wrote them. The next render has to go on, and to know its entries again.
func TestRenderAfterItsReceiptWasLost(t *testing.T) {
	r := newSharedRepo(t)
	r.ownFiles()
	repo := r.m.Repos["web-app"]
	r.m.Servers["playwright"] = manifest.ServerConfig{Transport: "stdio", Command: "npx", Args: []string{"-y", "@playwright/mcp"}}
	r.m.Servers["figma"] = manifest.ServerConfig{Transport: "stdio", Command: "figma-mcp", StdioMode: "direct"}
	repo.Servers["playwright"] = manifest.ServerToggle{Enabled: true}
	repo.Servers["figma"] = manifest.ServerToggle{Enabled: true}
	r.render(Options{})
	before := map[string]string{}
	for _, rel := range r.configs {
		before[rel] = r.read(rel)
	}

	receipt := filepath.Join(manifest.ReceiptsDir(manifest.DefaultStateDir()), "web-app.json")
	if err := os.Remove(receipt); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(filepath.Join(r.dir, ".opencode/opencode.json")); err != nil { // its turn did not come
		t.Fatal(err)
	}
	r.render(Options{})
	for _, rel := range r.configs[:3] {
		if got := r.read(rel); got != before[rel] {
			t.Errorf("%s changed:\n%s", rel, got)
		}
	}
	if _, err := os.Stat(receipt); err != nil {
		t.Error(err)
	}

	delete(repo.Servers, "notion")
	delete(repo.Servers, "playwright")
	r.render(Options{})
	for _, rel := range r.configs {
		if got := r.read(rel); strings.Contains(got, "notion") || strings.Contains(got, "playwright") {
			t.Errorf("MCPScope does not know its entries in %s any more:\n%s", rel, got)
		}
	}
	if got := r.read(".mcp.json"); !strings.Contains(got, r.postgres) {
		t.Errorf("the server of the owner is gone:\n%s", got)
	}
}

// The servers can be gone too, and then only the entries tell how they were. One that is off has a table for Codex, and
// that is no change of somebody.
func TestServersThatAreGoneWithTheReceipt(t *testing.T) {
	r := newSharedRepo(t)
	before := r.files()
	r.commands()
	r.m.Servers["linear"] = manifest.ServerConfig{Transport: "stdio", Command: "linear-mcp", StdioMode: "daemon_managed", AllowDaemonStdio: true}
	servers := r.m.Repos["web-app"].Servers
	servers["linear"] = manifest.ServerToggle{Enabled: true}
	r.render(r.opts)
	servers["figma"] = manifest.ServerToggle{}
	r.render(r.opts)
	r.must(os.Remove(filepath.Join(manifest.ReceiptsDir(manifest.DefaultStateDir()), "web-app.json")))
	for _, name := range []string{"notion", "playwright", "linear"} {
		delete(r.m.Servers, name)
		delete(servers, name)
	}
	r.render(r.opts)
	for _, rel := range r.configs {
		text := r.read(rel)
		for _, name := range []string{"notion", "playwright", "linear", "figma"} {
			if strings.Contains(text, name) != (name == "figma" && rel == ".codex/config.toml") {
				t.Errorf("%s in %s:\n%s", name, rel, text)
			}
		}
	}
	r.clean()
	r.same("after the clean", r.files(), before)
}

// byHand are changes that somebody makes in the entries of MCPScope, and the names of these entries. Each one works on the
// text of all config files, and a file that has nothing of the kind stays as it is.
var byHand = map[string]struct {
	edit  func(text string) string
	names []string
}{
	"nothing":                      {strings.NewReplacer().Replace, nil},
	"a timeout":                    {strings.NewReplacer(`"headers": {`, `"timeout": 60000, "headers": {`, `http_headers =`, "tool_timeout_sec = 60\nhttp_headers =").Replace, []string{"mcpscope", "notion"}},
	"a header":                     {strings.NewReplacer(`"Authorization": `, `"X-Team": "web", "Authorization": `, `"Authorization" = `, `"X-Team" = "web", "Authorization" = `).Replace, []string{"mcpscope", "notion"}},
	"a command beside the address": {strings.NewReplacer(`"headers": {`, `"command": "notion", "headers": {`, `http_headers =`, "command = \"notion\"\nhttp_headers =").Replace, []string{"mcpscope", "notion"}},
	"another type":                 {strings.NewReplacer(`"type": "http"`, `"type": "sse"`, `"type": "remote"`, `"type": "sse"`).Replace, []string{"mcpscope", "notion"}},
	"another sign-in":              {strings.NewReplacer(`"oauth": false`, `"oauth": {"clientId": "web"}`, "http_headers =", "bearer_token_env_var = \"TEAM_KEY\"\nhttp_headers =").Replace, []string{"mcpscope", "notion"}},
	"a variable for the token": {func(text string) string {
		return regexp.MustCompile(`Bearer \w+`).ReplaceAllLiteralString(text, "Bearer ${TEAM_KEY}")
	}, []string{"mcpscope", "notion"}},
	"another port":                   {strings.NewReplacer(":8787/", ":9787/").Replace, []string{"mcpscope", "notion"}},
	"an argument":                    {strings.NewReplacer(`"@playwright/mcp"`, `"@playwright/mcp", "--headless"`).Replace, []string{"playwright"}},
	"another value of a variable":    {strings.NewReplacer(`"DEBUG": "off"`, `"DEBUG": "on"`, `"DEBUG" = "off"`, `"DEBUG" = "on"`).Replace, []string{"playwright"}},
	"more time":                      {strings.NewReplacer("startup_timeout_sec = 20", "startup_timeout_sec = 90").Replace, []string{"playwright"}},
	"an argument of a plain command": {strings.NewReplacer(`"--read-only"`, `"--read-write"`).Replace, []string{"figma"}},
	"a folder": {func(text string) string {
		return regexp.MustCompile(`("X-MCPScope-Worktree" ?[:=] "[^"]+)`).ReplaceAllString(text, "$1/.git")
	}, []string{"mcpscope"}},
	"a folder of the commands": {func(text string) string {
		return regexp.MustCompile(`("cwd": "[^"]+)`).ReplaceAllString(text, "$1/.git")
	}, []string{"figma", "playwright"}},
	"off for Codex": {func(text string) string {
		return regexp.MustCompile(`(?s)(\[mcp_servers.notion\]\n).*?(\n\[)`).ReplaceAllString(text, "${1}enabled = false$2")
	}, []string{"notion"}},
	"a note behind a line": {func(text string) string {
		return regexp.MustCompile(`(?m)^url = .*$`).ReplaceAllString(text, "$0 # for the team")
	}, []string{"mcpscope", "notion"}},
	"a note behind a name": {strings.NewReplacer("[mcp_servers.notion]", "[mcp_servers.notion] # for the team").Replace, []string{"notion"}},
	"a note in a list":     {strings.NewReplacer("args = [\"-y\"", "args = [ # for the team\n\"-y\"", "args = [\"stdio-shim\"", "args = [ # for the team\n\"stdio-shim\"").Replace, []string{"playwright"}},
}

// commands gives the repository a command behind MCPScope, and one that each agent starts itself.
func (r *sharedRepo) commands() {
	r.m.Servers["playwright"] = manifest.ServerConfig{Transport: "stdio", Command: "npx", Args: []string{"-y", "@playwright/mcp"}, Env: map[string]string{"DEBUG": "off"}, StartupTimeout: 20}
	r.m.Servers["figma"] = manifest.ServerConfig{Transport: "stdio", Command: "figma-mcp", Args: []string{"--read-only"}, StdioMode: "direct"}
	for _, name := range []string{"playwright", "figma"} {
		r.m.Repos["web-app"].Servers[name] = manifest.ServerToggle{Enabled: true}
	}
}

// What somebody changed in an entry of MCPScope has to stay, also when no record tells that MCPScope wrote the entry. In
// the file of Codex the next render wrote over an addition without a word, and in every file over another value.
func TestAChangeWithoutARecord(t *testing.T) {
	for what, change := range byHand {
		t.Run(what, func(t *testing.T) {
			r := newSharedRepo(t)
			r.commands()
			r.render(Options{})
			r.must(os.Remove(filepath.Join(manifest.ReceiptsDir(manifest.DefaultStateDir()), "web-app.json")))
			written := map[string]string{}
			for _, rel := range r.configs {
				written[rel] = r.read(rel)
				r.write(rel, change.edit(written[rel]))
			}

			rep, err := Render(r.m, r.opts)
			r.must(err)
			for rel, text := range written {
				a, want := r.about(rep, rel), change.edit(text)
				if a.refused() != (want != text) || want != text && a.Detail != changedReason(change.names) || r.read(rel) != want {
					t.Errorf("%+v\n%s", a, r.read(rel))
				}
			}
			r.render(Options{Takeover: true})
			for rel, text := range written {
				if got := r.read(rel); got != text {
					t.Errorf("%s after a takeover:\n%s", rel, got)
				}
			}
		})
	}
}

// An agent leaves, and the entries that lead to MCPScope go away with it, also those that somebody changed. So the names of
// these have to be known before that. A note in the file of Codex was missing there, because only the render looked for it.
func TestAChangeThatGoesAwayIsNamed(t *testing.T) {
	for what, change := range byHand {
		t.Run(what, func(t *testing.T) {
			r := newSharedRepo(t)
			r.commands()
			r.render(Options{})
			edited := map[string]bool{}
			for _, rel := range r.configs {
				text := r.read(rel)
				r.write(rel, change.edit(text))
				edited[rel] = r.read(rel) != text
			}
			said, err := ChangedEntries(r.m, "web-app", Agents, r.opts)
			r.must(err)
			r.clean()
			for _, rel := range r.configs {
				text, _ := os.ReadFile(filepath.Join(r.dir, rel))
				gone := slices.DeleteFunc(slices.Clone(change.names), func(name string) bool {
					return !edited[rel] || strings.Contains(string(text), `"`+name+`"`) || strings.Contains(string(text), "[mcp_servers."+name+"]")
				})
				want := ""
				if len(gone) > 0 {
					want = changedReason(gone)
				}
				if got := said[filepath.Join(r.dir, rel)]; got != want {
					t.Errorf("%s: %q, want %q", rel, got, want)
				}
			}
		})
	}
}

// Somebody can give a server a second name. That entry leads to MCPScope too, but MCPScope writes it only under the name
// of the server, so it is not its own.
func TestASecondNameWithoutARecord(t *testing.T) {
	r := newSharedRepo(t)
	r.commands()
	r.render(Options{})
	r.must(os.Remove(filepath.Join(manifest.ReceiptsDir(manifest.DefaultStateDir()), "web-app.json")))
	for _, rel := range r.configs {
		r.write(rel, strings.NewReplacer(`"notion": {`, `"my-notion": {`, "[mcp_servers.notion]", "[mcp_servers.my-notion]").Replace(r.read(rel)))
	}
	rep := r.render(Options{})
	for _, rel := range r.configs {
		if text, a := r.read(rel), r.about(rep, rel); strings.Count(text, "/s/notion") != 2 || a.Detail != "" {
			t.Errorf("%+v\n%s", a, text)
		}
	}
}

// The settings of a server can change after the record was lost. An entry with an address shows by itself how its agent
// reaches the server, so MCPScope still knows it. And for Codex, version 0.3 wrote a single line for a server that is off.
func TestOtherSettingsWithoutARecord(t *testing.T) {
	r := newSharedRepo(t)
	r.commands()
	r.m.Servers["linear"] = manifest.ServerConfig{Transport: "stdio", Command: "linear-mcp", StdioMode: "daemon_managed", AllowDaemonStdio: true}
	servers := r.m.Repos["web-app"].Servers
	servers["linear"] = manifest.ServerToggle{Enabled: true}
	r.render(Options{})
	const file, tool = ".codex/config.toml", "[mcp_servers.playwright.tools.click]\nenabled = false\n"
	figma := regexp.MustCompile(`(?s)(\[mcp_servers.figma\]\n).*?(\n\[)`)
	r.write(file, figma.ReplaceAllString(r.read(file), "${1}enabled = false$2")+tool)
	receipt := filepath.Join(manifest.ReceiptsDir(manifest.DefaultStateDir()), "web-app.json")
	r.must(os.Remove(receipt))

	r.m.Servers["notion"] = manifest.ServerConfig{Transport: "stdio", Command: "notion-mcp"}
	r.m.Servers["linear"] = manifest.ServerConfig{Transport: "http", URL: "https://mcp.linear.app/mcp", BrokerID: "linear", AuthTier: "broker"}
	playwright := r.m.Servers["playwright"]
	playwright.StdioMode, playwright.AllowDaemonStdio = "daemon_managed", true
	r.m.Servers["playwright"] = playwright
	servers["figma"] = manifest.ServerToggle{}
	r.render(Options{})
	got := r.files()
	for _, rel := range r.configs {
		r.must(os.Remove(filepath.Join(r.dir, rel)))
	}
	r.must(os.Remove(receipt))
	r.render(Options{})
	want := r.files()
	want[filepath.Join(r.dir, file)] += tool
	r.same("after the render", got, want)
}

// MCPScope could not go on with a damaged record of the files that it wrote, and only named the file.
func TestADamagedRecordHasARepair(t *testing.T) {
	for _, text := range []string{"", "null", "{\"/web-app/.mcp"} {
		r := newSharedRepo(t)
		before := r.files()
		r.direct()
		r.render(Options{})
		want := r.files()
		path := filepath.Join(manifest.ReceiptsDir(manifest.DefaultStateDir()), "web-app.json")
		r.must(os.WriteFile(path, []byte(text), 0o600))
		_, err := Render(r.m, Options{EnsureExclude: true})
		if !errors.Is(err, ErrRecord) || !strings.HasPrefix(err.Error(), "web-app: MCPScope cannot read its record of the files that it wrote for web-app. Set it aside with `mv ") {
			t.Fatalf("%q: %v", text, err)
		}
		_, command, _ := strings.Cut(err.Error(), "`")
		command, _, _ = strings.Cut(command, "`")
		if out, err := exec.Command("sh", "-c", command).CombinedOutput(); err != nil {
			t.Fatalf("%s: %v %s", command, err, out)
		}
		r.render(Options{})
		r.same("after the repair", r.files(), want)
		r.clean()
		r.same("after the clean", r.files(), before)
	}
	if os.Geteuid() == 0 {
		return // root can read everything
	}
	r := newSharedRepo(t)
	r.render(Options{})
	path := filepath.Join(manifest.ReceiptsDir(manifest.DefaultStateDir()), "web-app.json")
	r.must(os.Chmod(path, 0))
	if _, err := Render(r.m, Options{}); !errors.Is(err, ErrRecord) || !strings.HasSuffix(err.Error(), "Allow it with `chmod u+rw "+ShellPath(path)+"`, and try again") {
		t.Error(err)
	}
}
