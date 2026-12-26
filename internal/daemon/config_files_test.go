package daemon

import (
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/brandonwie/mcpscope/internal/broker"
	"github.com/brandonwie/mcpscope/internal/manifest"
	"github.com/brandonwie/mcpscope/internal/renderer"
)

// filesDaemon runs a daemon for a repository with all agents. look is a tick of the watcher, and it returns what status
// hears about the config files. Without a wait for the second look, each look counts as one that comes later.
func filesDaemon(t *testing.T, m *manifest.Manifest) (d *Daemon, all map[string]*repoSync, look func() []string) {
	t.Helper()
	t.Setenv("HOME", t.TempDir())
	d = newEventDaemon(t, Options{WorktreeWatchInterval: -1}, m)
	t.Setenv("MCPSCOPE_STATE_DIR", d.opts.StateDir)
	t.Setenv("MCPSCOPE_MANIFEST", d.opts.ManifestPath)
	start(t, d)
	d.settled, d.retries = 0, []time.Duration{time.Hour}
	all = map[string]*repoSync{}
	look = func() []string {
		t.Helper()
		d.refreshFolders()
		d.syncWorktrees(all)
		return toldFiles(d)
	}
	return d, all, look
}

// toldFiles writes the files that status hears of as "agent path", with a word for what is wrong.
func toldFiles(d *Daemon) []string {
	told := []string{}
	for _, f := range d.health(true)["config_files"].([]broker.ConfigFile) {
		word := "old"
		if f.Gone {
			word = "gone"
		} else if f.Problem != "" {
			word = f.Problem
		}
		told = append(told, f.Agent+" "+f.Path+" "+word)
	}
	return told
}

func forAllAgents(folder string) *manifest.Manifest {
	m := watched(folder)
	repo := m.Repos["web-app"]
	repo.Vendors = slices.Clone(renderer.Agents)
	m.Repos["web-app"] = repo
	return m
}

func startsWith(told []string, want ...string) bool {
	return slices.EqualFunc(told, want, strings.HasPrefix)
}

// While the service ran, a person could delete, change or break each config file of a repository, and the status went on
// to say that everything works. It says so again as soon as the file is back, and the service writes none of them itself.
func TestStatusHearsOfConfigFilesThatSomebodyChanges(t *testing.T) {
	folders := realRepo(t, "web-app-fix")
	_, _, look := filesDaemon(t, forAllAgents(folders[0]))
	if told := look(); len(told) != 0 {
		t.Fatalf("nothing is wrong yet: %q", told)
	}
	for _, folder := range folders {
		for file, agent := range map[string]string{
			".mcp.json":          "claude",
			".codex/config.toml": "codex",
			".agents/plugins/mcpscope-repo/mcp_config.json": "agy",
			".agents/plugins/mcpscope-repo/plugin.json":     "agy",
			".opencode/opencode.json":                       "opencode",
		} {
			path := filepath.Join(folder, file)
			good, err := os.ReadFile(path)
			noErr(t, err)
			row := agent + " " + path + " "

			noErr(t, os.Remove(path))
			if told := look(); !startsWith(told, row+"gone") {
				t.Errorf("without %s status hears %q", path, told)
			}
			if _, err := os.Lstat(path); err == nil {
				t.Errorf("the service wrote %s, and somebody can have deleted it on purpose", path)
			}
			noErr(t, os.WriteFile(path, good, 0o600))
			if told := look(); len(told) != 0 {
				t.Errorf("%s is back, and status hears %q", path, told)
			}

			noErr(t, os.WriteFile(path, []byte("{broken"), 0o600))
			if told := look(); !startsWith(told, row) || strings.HasSuffix(told[0], " old") || strings.HasSuffix(told[0], " gone") {
				t.Errorf("with a broken %s status hears %q", path, told)
			}
			noErr(t, os.WriteFile(path, good, 0o600))
			if told := look(); len(told) != 0 {
				t.Errorf("%s is right again, and status hears %q", path, told)
			}
		}
	}

	// git clean -fdx takes all files that Git ignores, and those of MCPScope are among them.
	runGitCmd(t, folders[1], "clean", "-fdxq")
	if told := look(); len(told) != 5 || !strings.HasPrefix(told[0], "claude "+folders[1]) {
		t.Errorf("after git clean status hears %q", told)
	}
}

// The check of the command decides, and it knows why MCPScope leaves a file alone and what helps.
func TestAChangedEntryComesWithItsRepair(t *testing.T) {
	folder := realRepo(t)[0]
	d, _, look := filesDaemon(t, watched(folder))
	look()
	path := filepath.Join(folder, ".mcp.json")
	text, err := os.ReadFile(path)
	noErr(t, err)
	noErr(t, os.WriteFile(path, []byte(strings.Replace(string(text), "/mcp/", "/other/", 1)), 0o600))
	look()
	want := []broker.ConfigFile{{Repo: "web-app", Folder: folder, Agent: "claude", Path: path,
		Problem: "somebody changed the entry mcpscope after MCPScope wrote it. Rename the server mcpscope first, because MCPScope needs that name for itself", Repair: "mcpscope audit " + folder}}
	if told := d.health(true)["config_files"].([]broker.ConfigFile); !slices.Equal(told, want) {
		for _, f := range slices.Concat(told, want) {
			t.Errorf("%s | %s | %s", f.Problem, f.Repair, f.Effect)
		}
	}
	if public := d.health(false); public["config_files"] != nil {
		t.Errorf("everybody on this computer can ask for %v", public)
	}
}

// An editor and a Git command take a file away for a moment. So a second look has to find the same some seconds later.
func TestTheSecondLookCounts(t *testing.T) {
	folder := realRepo(t)[0]
	d, all, look := filesDaemon(t, watched(folder))
	look()
	d.settled = time.Hour
	path := filepath.Join(folder, ".mcp.json")
	good, err := os.ReadFile(path)
	noErr(t, err)
	noErr(t, os.Remove(path))
	if told := slices.Concat(look(), look(), look()); len(told) != 0 {
		t.Errorf("the file went away this moment, and status hears %q", told)
	}
	noErr(t, os.WriteFile(path, good, 0o600))
	look()
	d.settled = 0
	if told := look(); len(told) != 0 {
		t.Errorf("the file came back, and status hears %q", told)
	}

	now := time.Now()
	looks := func(before, after gitLook) map[string]configLook {
		d := &Daemon{settled: 3 * time.Second, folders: map[string]*repoFolder{"/a": {git: map[string]gitLook{"/a": after}}}}
		return d.toCheck("/a", &repoSync{git: map[string]gitLook{"/a": before}})
	}
	for name, tc := range map[string]struct {
		after gitLook
		want  int
	}{
		"nothing changed":              {gitLook{config: configLook{settings: "as it was"}, at: now, since: now.Add(-time.Hour)}, 0},
		"it changed right now":         {gitLook{config: configLook{settings: "new"}, at: now, since: now}, 0},
		"it changed again":             {gitLook{config: configLook{settings: "new"}, at: now, since: now.Add(-2 * time.Second)}, 0},
		"the second look sees no more": {gitLook{config: configLook{settings: "new"}, at: now, since: now.Add(-4 * time.Second)}, 1},
	} {
		if due := looks(gitLook{config: configLook{settings: "as it was"}}, tc.after); len(due) != tc.want {
			t.Errorf("%s: %d get a check", name, len(due))
		}
	}
	if len(all["web-app"].files) != 0 {
		t.Errorf("%+v", all["web-app"].files)
	}
}

// A command has the lock of the settings until it is done. In the middle of its work, some files are new and others are
// old or gone.
func TestNoCheckInTheMiddleOfACommand(t *testing.T) {
	folder := realRepo(t)[0]
	d, _, look := filesDaemon(t, watched(folder))
	look()
	path := filepath.Join(folder, ".mcp.json")
	good, err := os.ReadFile(path)
	noErr(t, err)
	unlock, ok := tryLock(t, d)
	if !ok {
		t.Fatal("somebody has the lock")
	}
	noErr(t, os.Remove(path))
	told := make(chan []string)
	go func() { told <- look() }()
	time.Sleep(50 * time.Millisecond) // On a slow computer the check comes later, and then it finds the file too.
	select {
	case told := <-told:
		t.Fatalf("the command is not done yet, and status hears %q", told)
	default:
	}
	noErr(t, os.WriteFile(path, good, 0o600))
	unlock()
	if told := <-told; len(told) != 0 {
		t.Errorf("status hears %q", told)
	}
}

// While Git changes the files of a folder, nobody can say yet what comes of it. A lock that is old belongs to a command
// that ended badly, and that one does not hide a problem for good.
func TestNoCheckInTheMiddleOfAGitCommand(t *testing.T) {
	folder := realRepo(t)[0]
	runGitCmd(t, folder, "commit", "-q", "--allow-empty", "-m", "so that there is an index")
	d, all, look := filesDaemon(t, watched(folder))
	noErr(t, os.WriteFile(filepath.Join(folder, "README.md"), nil, 0o600))
	runGitCmd(t, folder, "add", "README.md")
	look()
	lock := filepath.Join(folder, ".git", "index.lock")
	noErr(t, os.WriteFile(lock, nil, 0o600))
	noErr(t, os.Remove(filepath.Join(folder, ".mcp.json")))
	if told := look(); len(told) != 0 {
		t.Errorf("Git is at work, and status hears %q", told)
	}
	d.settled = 0
	all["web-app"].check = time.Time{}
	old := time.Now().Add(-time.Hour)
	noErr(t, os.Chtimes(lock, old, old))
	if told := look(); len(told) != 1 {
		t.Errorf("the lock is old, and status hears %q", told)
	}
}

// These are no problems, and each of them could look like one.
func TestNoWordAboutOtherFiles(t *testing.T) {
	folders := realRepo(t, "a", "b")
	m := watched(folders[0])
	d, _, look := filesDaemon(t, m)
	noErr(t, os.MkdirAll(filepath.Join(folders[0], ".codex"), 0o700))
	codex := filepath.Join(folders[0], ".codex", "config.toml")
	noErr(t, os.WriteFile(codex, []byte("[mcp_servers.notion]\nurl = \"https://notion.invalid/mcp\"\n"), 0o600))
	look()

	noErr(t, os.Remove(codex))
	if told := look(); len(told) != 0 {
		t.Errorf("the repository does not use Codex, and status hears %q", told)
	}
	runGitCmd(t, folders[0], "worktree", "remove", "--force", folders[1])
	if told := look(); len(told) != 0 {
		t.Errorf("a worktree went away, and status hears %q", told)
	}
	runGitCmd(t, folders[0], "worktree", "add", "--detach", folders[1])
	if told := look(); len(told) != 0 || !hasFiles(folders[1])() {
		t.Errorf("a worktree got its first files, and status hears %q", told)
	}

	// Somebody writes into the file without a change of MCPScope's entries.
	path := filepath.Join(folders[2], ".mcp.json")
	text, err := os.ReadFile(path)
	noErr(t, err)
	noErr(t, os.WriteFile(path, []byte(strings.Replace(string(text), `"mcpServers": {`, `"mcpServers": { "figma": {"command": "figma-mcp"},`, 1)), 0o600))
	if told := look(); len(told) != 0 {
		t.Errorf("the owner has one more server, and status hears %q", told)
	}

	// The worktree gets an entry of its own, so it is no matter of this repository any more.
	noErr(t, os.Remove(path))
	if told := look(); len(told) != 1 {
		t.Fatalf("status hears %q", told)
	}
	m.Repos["web-app-b"] = managed(folders[2])
	noErr(t, manifest.Save(d.opts.ManifestPath, m))
	noErr(t, d.reloadManifest())
	look()
	if told := look(); len(told) != 0 {
		t.Errorf("status hears %q", told)
	}

	noErr(t, os.Remove(filepath.Join(folders[0], ".mcp.json")))
	if told := look(); len(told) != 1 {
		t.Fatalf("status hears %q", told)
	}
	noErr(t, os.Rename(folders[0], folders[0]+"-old"))
	if told := look(); len(told) != 0 {
		t.Errorf("the folder of the repository is gone, and status hears %q", told)
	}
}

// Somebody can edit the settings by hand, or get them from another computer. Then the files are out of date, although
// none of them changed.
func TestStatusHearsWhenTheSettingsChangeWithoutTheFiles(t *testing.T) {
	folders := realRepo(t, "a")
	other := realRepo(t)
	m := watched(folders[0])
	m.Repos["docs-site"] = watched(other[0]).Repos["web-app"]
	d, _, look := filesDaemon(t, m)
	look()
	look() // After the first one, the service looks at what it wrote itself.
	repo := m.Repos["web-app"]
	repo.Servers = map[string]manifest.ServerToggle{"notion": {Enabled: true}, "playwright": {}}
	m.Repos["web-app"] = repo
	noErr(t, manifest.Save(d.opts.ManifestPath, m))
	noErr(t, d.reloadManifest())
	git := countGit(t)
	want := []string{}
	for _, folder := range slices.Sorted(slices.Values(folders)) {
		want = append(want, "claude "+filepath.Join(folder, ".mcp.json")+" old", "opencode "+filepath.Join(folder, renderer.OpenCodeConfigRel)+" old")
	}
	if told := look(); !slices.Equal(told, want) {
		t.Errorf("status hears %q\nwant %q", told, want)
	}
	if asked := git(); strings.Contains(asked, other[0]) || !strings.Contains(asked, folders[1]) {
		t.Errorf("the change is about one of two repositories, and Git gets %s", asked)
	}
}

// Claude Code can have the servers in its own settings, and it writes these all day. An old copy of it can come back.
func TestStatusHearsOfClaudeCodesOwnSettings(t *testing.T) {
	folder := realRepo(t)[0]
	home, err := filepath.EvalSymlinks(t.TempDir())
	noErr(t, err)
	t.Setenv("CLAUDE_CONFIG_DIR", home)
	noErr(t, os.WriteFile(filepath.Join(folder, ".mcp.json"), []byte("{}\n"), 0o600))
	runGitCmd(t, folder, "add", ".mcp.json")
	runGitCmd(t, folder, "commit", "-q", "-m", "share it")
	m := watched(folder)
	repo := m.Repos["web-app"]
	repo.ClaudeLocalFallback, repo.Vendors = true, []string{"claude"}
	m.Repos["web-app"] = repo
	_, _, look := filesDaemon(t, m)
	if told := slices.Concat(look(), look()); len(told) != 0 {
		t.Fatalf("status hears %q", told)
	}
	settings := filepath.Join(home, ".claude.json")
	text, err := os.ReadFile(settings)
	noErr(t, err)
	git := countGit(t)
	noErr(t, os.WriteFile(settings, []byte(strings.Replace(string(text), "{", `{"numStartups": 12,`, 1)), 0o600))
	if told := look(); len(told) != 0 || git() != "" {
		t.Errorf("Claude Code counts its starts, status hears %q, and Git gets %s", told, git())
	}
	noErr(t, os.WriteFile(settings, []byte("{}"), 0o600))
	if told := look(); !slices.Equal(told, []string{"claude " + settings + " old"}) {
		t.Errorf("status hears %q", told)
	}
	noErr(t, os.WriteFile(settings, text, 0o600))
	if told := look(); len(told) != 0 {
		t.Errorf("status hears %q", told)
	}
}

// A computer can have two copies of MCPScope, and each one writes its own path into the entries for local servers. The
// service must not complain about the files of the other copy for good: a render of that one changes nothing.
func TestFilesOfAnotherCopy(t *testing.T) {
	folder := realRepo(t)[0]
	m := forAllAgents(folder)
	m.Servers["playwright"] = manifest.ServerConfig{Transport: "stdio", Command: "playwright-mcp"}
	d, _, look := filesDaemon(t, m)
	look()
	other := filepath.Join(t.TempDir(), "mcpscope")
	noErr(t, os.WriteFile(other, nil, 0o755))
	render := func() {
		t.Helper()
		_, err := renderer.Render(d.currentManifest(), renderer.Options{StateDir: d.opts.StateDir, BinaryPath: other, EnsureExclude: true})
		noErr(t, err)
	}
	render()
	copies := func() (found []string) {
		look()
		for _, f := range d.health(true)["config_files"].([]broker.ConfigFile) {
			found = append(found, f.Agent+" "+f.Copy)
		}
		return found
	}
	want := []string{"claude " + other, "codex " + other, "agy " + other, "opencode " + other}
	if found := copies(); !slices.Equal(found, want) {
		t.Errorf("the other copy wrote the files, and status hears %q", found)
	}
	noErr(t, os.Remove(other))
	noErr(t, os.Remove(filepath.Join(folder, ".mcp.json")))
	if found := copies(); !slices.Equal(found, []string{"claude ", "codex ", "agy ", "opencode "}) {
		t.Errorf("the other copy is gone, so no agent can start it, and status hears %q", found)
	}
}

// countGit returns the commands Git has seen since the start of the trace.
func countGit(t *testing.T) func() string {
	t.Helper()
	log := filepath.Join(t.TempDir(), "commands")
	t.Setenv("GIT_TRACE2_EVENT", log)
	return func() string {
		text, _ := os.ReadFile(log)
		return string(text)
	}
}

// Fifty repositories with four worktrees each get a look every two seconds.
func TestAnIdleLookAsksNobody(t *testing.T) {
	folders := realRepo(t, "a", "b")
	_, _, look := filesDaemon(t, watched(folders[0]))
	look()
	look() // After the first one, the service looks at what it wrote itself.
	git := countGit(t)
	for range 5 {
		look()
	}
	if asked := git(); asked != "" {
		t.Errorf("nothing changed, and Git gets %s", asked)
	}
	noErr(t, os.Remove(filepath.Join(folders[2], ".mcp.json")))
	look()
	if asked := git(); !strings.Contains(asked, folders[2]) || strings.Contains(asked, folders[0]+`"`) || strings.Contains(asked, folders[1]+`"`) {
		t.Errorf("one folder changed, and Git gets %s", asked)
	}
	asked := git()
	for range 5 {
		look()
	}
	if git() != asked {
		t.Errorf("nothing changed since then, and Git gets %s", strings.TrimPrefix(git(), asked))
	}
}

// After a start, or after a new rule in .gitignore, the service cannot write a file that somebody changed. Status says
// that in another item. Until then this one stays, and never both name the file.
func TestOneItemNamesTheFile(t *testing.T) {
	folders := realRepo(t, "a")
	d, all, look := filesDaemon(t, watched(folders[0]))
	unwritten := func() []broker.Unwritten { return d.health(true)["unwritten"].([]broker.Unwritten) }
	look()
	path := filepath.Join(folders[0], ".mcp.json")
	good, err := os.ReadFile(path)
	noErr(t, err)
	noErr(t, os.WriteFile(path, []byte("{broken"), 0o600))
	other := filepath.Join(folders[1], ".mcp.json")
	noErr(t, os.Remove(other))
	if told := look(); len(told) != 2 || len(unwritten()) != 0 {
		t.Fatalf("status hears %q and %+v", told, unwritten())
	}

	d.retries = []time.Duration{time.Hour, time.Hour}
	delete(all["web-app"].right, folders[0])
	all["web-app"].begin(all["web-app"].settings, all["web-app"].right)
	if told := look(); len(told) != 2 || len(unwritten()) != 0 || !all["web-app"].wrong[folders[0]] {
		t.Errorf("before the last try of the service status hears %q and %+v", told, unwritten())
	}
	all["web-app"].next = time.Time{}
	if told := look(); !slices.Equal(told, []string{"claude " + other + " gone"}) || len(unwritten()) != 1 || !strings.Contains(unwritten()[0].Problem, path) {
		t.Errorf("after the last try of the service status hears %q and %+v", told, unwritten())
	}

	// The next try of the service can be far away.
	noErr(t, os.WriteFile(path, good, 0o600))
	if told := look(); len(told) != 1 || len(unwritten()) != 0 {
		t.Errorf("the file is right again, and status hears %q and %+v", told, unwritten())
	}
}

// An editor asks Git for the state of a folder all the time, and that alone begins a pass. When the pass comes right after
// the change of a file, it is the first one to see it, and status heard nothing before its third try, a minute later.
func TestAPassThatComesFirst(t *testing.T) {
	folder := realRepo(t)[0]
	d, all, look := filesDaemon(t, watched(folder))
	d.retries = []time.Duration{time.Hour, time.Hour, time.Hour}
	look()
	path := filepath.Join(folder, ".mcp.json")
	good, err := os.ReadFile(path)
	noErr(t, err)
	noErr(t, os.WriteFile(path, []byte("{broken"), 0o600))
	noErr(t, os.WriteFile(filepath.Join(folder, "README.md"), nil, 0o600))
	runGitCmd(t, folder, "add", "README.md")
	if told := look(); !startsWith(told, "claude "+path+" ") || !all["web-app"].wrong[folder] {
		t.Errorf("status hears %q", told)
	}
	noErr(t, os.WriteFile(path, good, 0o600))
	if told := look(); len(told) != 0 || !all["web-app"].right[folder] {
		t.Errorf("the file is right again, and status hears %q", told)
	}
}

// Git can still be at work in a new worktree when its files have to come. Then they come late, and nobody deleted them.
func TestFirstFilesThatComeLate(t *testing.T) {
	folders := realRepo(t)
	d, all, look := filesDaemon(t, watched(folders[0]))
	d.retries = []time.Duration{time.Hour, time.Hour, time.Hour}
	look()
	d.follows = false // so the pass is the first one there
	folder := filepath.Join(filepath.Dir(folders[0]), "a")
	runGitCmd(t, folders[0], "worktree", "add", "--detach", folder)
	lock := filepath.Join(folders[0], ".git", "worktrees", "a", "index.lock")
	noErr(t, os.WriteFile(lock, nil, 0o600))
	if told := look(); len(told) != 0 || !all["web-app"].wrong[folder] {
		t.Fatalf("Git is at work, and status hears %q", told)
	}
	noErr(t, os.Remove(lock))
	all["web-app"].check = time.Time{}
	if told := look(); len(told) != 0 || !hasFiles(folder)() {
		t.Errorf("Git is done, and status hears %q", told)
	}
}

// Somebody can put the access token into a file that Git shares. Another item names that one, and it comes from a pass.
func TestAFileThatGetsTheTokenIsExposed(t *testing.T) {
	folder := realRepo(t)[0]
	t.Setenv("CLAUDE_CONFIG_DIR", t.TempDir())
	path := filepath.Join(folder, ".mcp.json")
	d, _, look := filesDaemon(t, watched(folder))
	look()
	text, err := os.ReadFile(path)
	noErr(t, err)
	noErr(t, os.WriteFile(path, []byte("{}\n"), 0o600))
	runGitCmd(t, folder, "add", "-f", ".mcp.json")
	runGitCmd(t, folder, "commit", "-q", "-m", "share it")
	d.retries = []time.Duration{0, 0, 0, time.Hour}
	look()
	noErr(t, os.WriteFile(path, text, 0o600))
	look()
	if told := d.health(true)["unwritten"].([]broker.Unwritten); len(told) != 1 || told[0].Exposed != 1 || len(toldFiles(d)) != 0 {
		t.Errorf("status hears %+v and %q", told, toldFiles(d))
	}
}

// A repository can have a hundred worktrees. Each turn is short, so that a command gets the lock in between, and the
// folders of all turns end up in one list.
func TestACheckTakesTurns(t *testing.T) {
	folders := realRepo(t, "a", "b", "c")
	d, _, look := filesDaemon(t, watched(folders[0]))
	look()
	for _, folder := range folders {
		noErr(t, os.Remove(filepath.Join(folder, ".mcp.json")))
	}
	d.lockTurn = 0 // one folder for each turn
	if told := look(); len(told) != len(folders) {
		t.Errorf("status hears %q", told)
	}
}

// Nobody can read what MCPScope wrote, so the check itself fails, as `mcpscope render --check` does.
func TestACheckThatFails(t *testing.T) {
	folder := realRepo(t)[0]
	d, all, look := filesDaemon(t, watched(folder))
	look()
	receipts := filepath.Join(manifest.ReceiptsDir(d.opts.StateDir), "web-app.json")
	good, err := os.ReadFile(receipts)
	noErr(t, err)
	noErr(t, os.WriteFile(receipts, []byte("{"), 0o600))
	path := filepath.Join(folder, ".mcp.json")
	noErr(t, os.Remove(path))
	if told := look(); len(told) != 1 || !strings.Contains(told[0], "record") {
		t.Errorf("status hears %q", told)
	}
	noErr(t, os.WriteFile(receipts, good, 0o600))
	all["web-app"].check = time.Time{}
	if told := look(); !slices.Equal(told, []string{"claude " + path + " gone"}) {
		t.Errorf("status hears %q", told)
	}
}

// The rule is the one of `mcpscope render --check`, whatever happens to the files.
func TestStatusAndTheCheckAgree(t *testing.T) {
	folder := realRepo(t)[0]
	d, _, look := filesDaemon(t, forAllAgents(folder))
	look()
	files := map[string][]byte{}
	for _, file := range renderer.AgentFiles(renderer.Agents) {
		text, err := os.ReadFile(filepath.Join(folder, file))
		noErr(t, err)
		files[filepath.Join(folder, file)] = text
	}
	changes := map[string]func(path string, text []byte) error{
		"empty":        func(path string, _ []byte) error { return os.WriteFile(path, nil, 0o600) },
		"no more ours": func(path string, _ []byte) error { return os.WriteFile(path, []byte("{}\n"), 0o600) },
		"another name": func(path string, text []byte) error {
			return os.WriteFile(path, []byte(strings.Replace(string(text), "playwright", "figma", 1)), 0o600)
		},
		"a link": func(path string, text []byte) error {
			if err := os.WriteFile(path+".real", text, 0o600); err != nil {
				return err
			}
			if err := os.Remove(path); err != nil {
				return err
			}
			return os.Symlink(path+".real", path)
		},
		"a folder": func(path string, _ []byte) error {
			if err := os.Remove(path); err != nil {
				return err
			}
			return os.Mkdir(path, 0o700)
		},
		"a last line": func(path string, text []byte) error {
			return os.WriteFile(path, append(slices.Clone(text), '\n'), 0o600)
		},
	}
	for _, name := range slices.Sorted(maps.Keys(changes)) {
		for _, path := range slices.Sorted(maps.Keys(files)) {
			noErr(t, changes[name](path, files[path]))
			told := look()
			rep, err := renderer.Render(d.currentManifest(), renderer.Options{StateDir: d.opts.StateDir, CheckOnly: true, EnsureExclude: true})
			noErr(t, err)
			var want []string
			for _, a := range rep.Actions {
				if a.Status == "drift" || strings.HasPrefix(a.Status, "refused") {
					want = append(want, a.Vendor+" "+a.Path+" ")
				}
			}
			if !startsWith(told, want...) {
				t.Errorf("%s in %s: status hears %q, and the command says %q", name, path, told, want)
			}
			if err := os.Remove(path); err != nil && !os.IsNotExist(err) {
				t.Fatal(err)
			}
			noErr(t, os.WriteFile(path, files[path], fs.FileMode(0o600)))
			if told := look(); len(told) != 0 {
				t.Errorf("%s is right again, and status hears %q", path, told)
			}
		}
	}
}

// A copy can keep both the date and the size of the file it replaces.
func TestAnotherFileWithTheSameDateAndSize(t *testing.T) {
	folder := realRepo(t)[0]
	_, _, look := filesDaemon(t, watched(folder))
	look()
	look()
	path := filepath.Join(folder, ".mcp.json")
	before, err := os.Stat(path)
	noErr(t, err)
	text, err := os.ReadFile(path)
	noErr(t, err)
	other := strings.Replace(string(text), "/mcp/", "/old/", 1)
	if other == string(text) {
		t.Fatal("the file has no address to change")
	}
	noErr(t, os.WriteFile(path+".new", []byte(other), before.Mode()))
	noErr(t, os.Chtimes(path+".new", before.ModTime(), before.ModTime()))
	noErr(t, os.Rename(path+".new", path))
	if told := look(); !startsWith(told, "claude "+path+" ") {
		t.Errorf("the replacement starts another server, and status hears %q", told)
	}
}

// An editor can start its next save while the check waits for the lock of the settings.
func TestASecondSaveBeforeTheCheck(t *testing.T) {
	folder := realRepo(t)[0]
	d, all, look := filesDaemon(t, watched(folder))
	look()
	look()
	path := filepath.Join(folder, ".mcp.json")
	noErr(t, os.Remove(path))
	d.refreshFolders()
	noErr(t, os.WriteFile(path, []byte("{"), 0o600))
	s := all["web-app"]
	d.checkFiles("web-app", folder, s)
	if len(s.files) != 0 {
		t.Error("the check reported a different change without waiting for the next look")
	}
	s.check = time.Time{}
	if told := look(); !startsWith(told, "claude "+path+" ") {
		t.Errorf("the file stayed broken, and status hears %q", told)
	}
}

// A first pass can have to wait for Git. Until it writes the first files, there are none to miss.
func TestNoNoticeBeforeTheFirstWrite(t *testing.T) {
	const dir = "/code/web-app-fix"
	s := &repoSync{wrong: map[string]bool{dir: true}, git: map[string]gitLook{dir: {}}}
	c := &fileCheck{found: map[string]folderCheck{dir: {files: []broker.ConfigFile{{Folder: dir, Gone: true}}}}}
	s.noteCheck("web-app", "/code/web-app", c)
	if s.pass == nil || len(s.files[dir]) > 0 {
		t.Error("the first write has to come before a notice about a missing file")
	}
}

// Status can see a disconnect and its undo between ticks of the watcher. The folder has then lost
// its list of files to look at, although the writing loop remembers the repository.
func TestUndoDisconnectBetweenLooks(t *testing.T) {
	folder := realRepo(t)[0]
	m := watched(folder)
	d, _, look := filesDaemon(t, m)
	look()
	path := filepath.Join(folder, ".mcp.json")
	good, err := os.ReadFile(path)
	noErr(t, err)
	noErr(t, os.Remove(path))
	if len(look()) != 1 {
		t.Fatal("the missing file was not reported")
	}
	repo := m.Repos["web-app"]
	delete(m.Repos, "web-app")
	noErr(t, manifest.Save(d.opts.ManifestPath, m))
	noErr(t, d.reloadManifest())
	d.refreshFolders()
	m.Repos["web-app"] = repo
	noErr(t, manifest.Save(d.opts.ManifestPath, m))
	noErr(t, d.reloadManifest())
	noErr(t, os.WriteFile(path, good, 0o600))
	look()
	if told := look(); len(told) != 0 {
		t.Errorf("after the undo the file is back, and status hears %q", told)
	}
	noErr(t, os.Remove(path))
	if told := look(); len(told) != 1 {
		t.Errorf("the file went away again, and status hears %q", told)
	}
}
