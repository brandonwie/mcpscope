package main

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/brandonwie/mcpscope/internal/manifest"
	"github.com/brandonwie/mcpscope/internal/migrate"
)

const (
	codexModel = "model = \"gpt-5-codex\"\n"
	codexMeans = "Codex then uses all settings in the .codex folder of this repository, not only the ones of MCPScope."
	restedChat = " In T3 Code, a chat that rested for a few minutes has them too."
)

// codexHome is the fixture with global settings of Codex. WEB in them is the folder of web-app.
func codexHome(t *testing.T, settings string) (home, config string) {
	t.Helper()
	home = testHome(t)
	saveFixture(t, home)
	t.Chdir(home)
	config = filepath.Join(home, ".codex", "config.toml")
	writeFile(t, config, strings.ReplaceAll(settings, "WEB", filepath.Join(home, "web-app")))
	return home, config
}

func trustEntry(dir, level string) string {
	return fmt.Sprintf("[projects.%q]\ntrust_level = %q\n", dir, level)
}

func hasBackups(t *testing.T, want int) {
	t.Helper()
	if list, err := migrate.ListBackups(""); err != nil || len(list) != want {
		t.Errorf("%d backups, not %d: %+v %v", len(list), want, list, err)
	}
}

func TestTrust(t *testing.T) {
	home, config := codexHome(t, codexModel)
	web := filepath.Join(home, "web-app")
	out, err := commandProcess("trust", "web-app", "--yes").CombinedOutput()
	means, result, _ := strings.Cut(string(out), "\n")
	if err != nil || means != "This lets Codex trust ~/web-app. "+codexMeans || !strings.HasPrefix(result, "Codex trusts ~/web-app now, and uses its settings from the next chat on.\nUndo with: ") {
		t.Errorf("%v\n%s", err, out)
	}
	if got := readFile(t, config); got != codexModel+"\n"+trustEntry(web, "trusted") {
		t.Errorf("the settings of Codex:\n%s", got)
	}
	id := restoreID(t, result)
	succeeds(t, "backups", id, "let Codex trust web-app")
	succeeds(t, "trust web-app", "Codex uses the settings of web-app already, so nothing changed.")
	hasBackups(t, 1)

	succeeds(t, "restore "+id, "Took back what MCPScope did at", "let Codex trust web-app", "put back: ~/.codex/config.toml")
	if got := readFile(t, config); got != codexModel {
		t.Errorf("after the restore:\n%s", got)
	}
	succeeds(t, "backups", "took back: let Codex trust web-app")

	writeFile(t, filepath.Join(home, ".t3", "userdata", "settings.json"), "{}")
	succeeds(t, "trust web-app --yes", "from the next chat on."+restedChat+"\n")
}

// The yes was not for an answer that Codex got while the command waited for another one.
func TestTrustLooksAgainAfterItWaited(t *testing.T) {
	home, config := codexHome(t, codexModel)
	no := trustEntry(filepath.Join(home, "web-app"), "untrusted")
	err := whileItWaits(t, manifest.DefaultManifestPath(), "trust web-app --yes", func() { writeFile(t, config, no) })
	if err == nil || !strings.Contains(err.Error(), "the settings of Codex changed while the question was open, so nothing changed here.") {
		t.Errorf("got %v", err)
	}
	if got := readFile(t, config); got != no {
		t.Errorf("the settings of Codex:\n%s", got)
	}
	hasBackups(t, 0)
}

// A program gets the answer as JSON, and the words for people do not get between it.
func TestTrustAnswersPrograms(t *testing.T) {
	_, config := codexHome(t, trustEntry("WEB", "untrusted"))
	type answer struct {
		Repo     string
		Trust    string `json:"codex_trust"`
		BackupID string `json:"backup_id"`
	}
	refuses(t, "trust web-app --json", "--yes")
	first := decode[answer](t, succeeds(t, "trust web-app --yes --json"))
	if first.Repo != "web-app" || first.Trust != "trusted" || first.BackupID == "" {
		t.Errorf("%+v", first)
	}
	if again := decode[answer](t, succeeds(t, "trust web-app --json")); again.Trust != "trusted" || again.BackupID != "" {
		t.Errorf("%+v", again)
	}
	if err := os.Remove(config); err != nil {
		t.Fatal(err)
	}
	if none := decode[answer](t, succeeds(t, "trust web-app --yes --json")); none.Trust != "unknown" || none.BackupID != "" {
		t.Errorf("%+v", none)
	}
}

// Nobody answers a question that nobody can see.
func TestTrustNeedsAnAnswer(t *testing.T) {
	_, config := codexHome(t, codexModel)
	refuses(t, "trust web-app", "no terminal", "nothing changed", "mcpscope trust web-app --yes")
	if got := readFile(t, config); got != codexModel {
		t.Errorf("without an answer:\n%s", got)
	}
	hasBackups(t, 0)
}

// Codex asks by itself at its first start in a terminal, and MCPScope does not make settings for it.
func TestTrustWithoutCodex(t *testing.T) {
	_, config := codexHome(t, "")
	if err := os.RemoveAll(filepath.Dir(config)); err != nil {
		t.Fatal(err)
	}
	succeeds(t, "trust web-app --yes", "Codex has no settings on this computer yet, so nothing changed.", "It asks", "~/web-app", "in a terminal")
	if _, err := os.Stat(filepath.Dir(config)); !os.IsNotExist(err) {
		t.Errorf("there is a folder for Codex now: %v", err)
	}
	hasBackups(t, 0)
}

func TestTrustOfTheFolderAround(t *testing.T) {
	home, config := codexHome(t, codexModel)
	web, tree := filepath.Join(home, "web-app"), filepath.Join(home, "web-app-fix")
	addWorktree(t, web, tree)
	refuses(t, "trust --yes", "not in a Git repository", "--repo")
	t.Chdir(tree)
	succeeds(t, "trust --yes", "Codex trusts ~/web-app now")
	if got := readFile(t, config); got != codexModel+"\n"+trustEntry(web, "trusted") {
		t.Errorf("in a worktree:\n%s", got)
	}
	// Old versions of Codex asked in every worktree, and a no there counts more than a yes for the main folder.
	writeFile(t, config, trustEntry(web, "trusted")+trustEntry(tree, "untrusted"))
	succeeds(t, "trust web-app", "already")
	refuses(t, "trust", "mcpscope trust ~/web-app-fix --yes")
	succeeds(t, "trust --yes", "Codex trusts ~/web-app-fix now")
	if got := readFile(t, config); got != trustEntry(web, "trusted")+trustEntry(tree, "trusted") {
		t.Errorf("after a no in the worktree:\n%s", got)
	}
	writeFile(t, config, codexModel)
	succeeds(t, "trust --repo "+web+" --yes", "Codex trusts ~/web-app now")
}

func TestTrustThatHelpsNobody(t *testing.T) {
	home, config := codexHome(t, codexModel)
	refuses(t, "trust docs-site --yes", "Codex gets no servers from MCPScope in docs-site", "mcpscope agents claude codex --repo docs-site")
	refuses(t, "trust web-ap --yes", `Did you mean "web-app"?`)
	refuses(t, "trust --repo= --yes", "--repo is empty")
	succeeds(t, "adopt mobile-app --shadow")
	refuses(t, "trust mobile-app --yes", "mobile-app is connected read only")
	if err := os.Rename(filepath.Join(home, "web-app"), filepath.Join(home, "moved")); err != nil {
		t.Fatal(err)
	}
	refuses(t, "trust web-app --yes", "the folder of web-app is gone")
	if got := readFile(t, config); got != codexModel {
		t.Errorf("the settings of Codex changed:\n%s", got)
	}
}

// Codex does not start with a mistake in its settings, and another program can look after a link.
func TestTrustLeavesTheseSettings(t *testing.T) {
	byHand := []string{"MCPScope does not change ~/.codex/config.toml", "Codex trusts the folder when this stands there", "[projects.\"", "/web-app\"]", `trust_level = "trusted"`}
	for name, tc := range map[string]struct {
		settings string
		wants    []string
	}{
		"broken":        {"model = \n", []string{"MCPScope cannot read ~/.codex/config.toml", "line 1", "Repair the file"}},
		"another form":  {"projects = { \"WEB\" = { trust_level = \"untrusted\" } }\n", append(byHand, "in another form than Codex does")},
		"a link":        {codexModel, append(byHand, "it is a link to another file")},
		"no permission": {codexModel, []string{"MCPScope may not read ~/.codex/config.toml", "chmod u+rw ~/.codex/config.toml"}},
	} {
		t.Run(name, func(t *testing.T) {
			home, config := codexHome(t, tc.settings)
			before, real := readFile(t, config), config
			switch name {
			case "a link":
				real = filepath.Join(home, "dotfiles", "codex.toml")
				writeFile(t, real, before)
				if err := os.Remove(config); err != nil {
					t.Fatal(err)
				}
				if err := os.Symlink(real, config); err != nil {
					t.Fatal(err)
				}
			case "no permission":
				if os.Getuid() == 0 {
					t.Skip("root may read everything")
				}
				if err := os.Chmod(config, 0); err != nil {
					t.Fatal(err)
				}
			}
			refuses(t, "trust web-app --yes", tc.wants...)
			if name == "no permission" {
				_ = os.Chmod(config, 0o600)
			}
			if got := readFile(t, real); got != before {
				t.Errorf("the settings of Codex changed:\n%s", got)
			}
			hasBackups(t, 0)
		})
	}
}

// Codex ignores the servers in a folder that it does not trust, so no command says that it has them.
func TestNoCommandPromisesCodexWithoutTrust(t *testing.T) {
	home, config := codexHome(t, codexModel)
	service := &serviceState{}
	fakeService(t, home, service.ServeHTTP)
	missing := func(slug string) string {
		return "Codex does not use the servers of " + slug + " yet, because it does not trust the folder. To change that: mcpscope trust " + slug + "\n"
	}
	adopted := succeeds(t, "adopt api-server --servers notion", "Connected api-server.\n", "New agent sessions use it.\n"+missing("api-server")+"Undo with:")
	added := succeeds(t, "add-repo mobile-app --servers notion", "Connected mobile-app", "New agent sessions use it.\n"+missing("mobile-app")+"Undo with:")
	agents := succeeds(t, "agents codex agy --repo docs-site", "  Antigravity can use them in new sessions.\n", missing("docs-site"))
	on := succeeds(t, "on playwright --repo web-app", "It applies to new agent sessions.\n"+missing("web-app"))
	live := succeeds(t, "on playwright --repo web-app", "Claude Code has it with the next message.\n"+missing("web-app"))
	for _, out := range []string{adopted, added, agents, on, live} {
		if strings.Contains(out, "Codex has it") || strings.Contains(out, "Codex can") || strings.Contains(out, "T3 Code") {
			t.Error(out)
		}
	}
	for _, line := range []string{"adopt api-server --dry-run", "adopt api-server", "add-repo mobile-app"} {
		if got := decode[struct {
			Trust string `json:"codex_trust"`
		}](t, succeeds(t, line+" --json")); got.Trust != "not_trusted" {
			t.Errorf("%s: %+v", line, got)
		}
	}

	web := filepath.Join(home, "web-app")
	writeFile(t, config, trustEntry(web, "untrusted"))
	refused := "Codex does not use the servers of web-app, because you told it not to trust the folder. To change that: mcpscope trust web-app\n"
	succeeds(t, "on playwright --repo web-app", "Claude Code has it with the next message.\n"+refused)
	for _, line := range []string{
		"off playwright --repo web-app", // there is nothing to promise
		"on linear --repo web-app",      // and this one is not for Codex
		"adopt web-app --vendors claude",
		"agents claude agy --repo web-app",
	} {
		if strings.HasPrefix(line, "on linear") {
			m := readManifest(t, filepath.Join(home, "manifest.json"))
			srv := m.Servers["linear"]
			srv.Vendors = []string{"claude"}
			m.Servers["linear"] = srv
			if err := manifest.Save(filepath.Join(home, "manifest.json"), m); err != nil {
				t.Fatal(err)
			}
		}
		if out := succeeds(t, line); strings.Contains(out, "trust") {
			t.Errorf("%s:\n%s", line, out)
		}
	}
}

// With the trust, or without settings of Codex, there is not one word about it.
func TestTrustIsNoNewsWhereItWorks(t *testing.T) {
	for name, settings := range map[string]string{"trusted": trustEntry("WEB", "trusted"), "without Codex": ""} {
		home, config := codexHome(t, settings)
		if settings == "" {
			if err := os.Remove(config); err != nil {
				t.Fatal(err)
			}
		}
		service := &serviceState{}
		fakeService(t, home, service.ServeHTTP)
		for _, line := range []string{"adopt web-app --servers notion", "add-repo web-app", "agents codex --repo web-app", "agents claude codex --repo web-app", "on playwright --repo web-app", "on playwright --repo web-app"} {
			if out := succeeds(t, line); strings.Contains(out, "trust") || strings.Contains(out, "T3 Code") {
				t.Errorf("%s: %s:\n%s", name, line, out)
			}
		}
		if got := decode[struct {
			Trust string `json:"codex_trust"`
		}](t, succeeds(t, "adopt web-app --json")); got.Trust != map[bool]string{true: "unknown", false: "trusted"}[settings == ""] {
			t.Errorf("%s: %+v", name, got)
		}
	}
}

// T3 Code starts a chat again that rested, and that is only news for those who have it.
func TestRestedChatsInT3Code(t *testing.T) {
	home, _ := codexHome(t, trustEntry("WEB", "trusted"))
	service := &serviceState{}
	fakeService(t, home, service.ServeHTTP)
	succeeds(t, "on playwright --repo web-app")
	succeeds(t, "on playwright --repo web-app", "Codex has it in the next chat.\n")
	if err := os.Mkdir(filepath.Join(home, ".t3"), 0o700); err != nil {
		t.Fatal(err)
	}
	succeeds(t, "on playwright --repo web-app", "Codex has it in the next chat. In T3 Code, a chat that rested for a few minutes has it too.\n")
}
