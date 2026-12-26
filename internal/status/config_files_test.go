package status

import (
	"fmt"
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/brandonwie/mcpscope/internal/broker"
	"github.com/brandonwie/mcpscope/internal/manifest"
	"github.com/brandonwie/mcpscope/internal/renderer"
	"github.com/brandonwie/mcpscope/internal/version"
)

// The files of a repository could be gone, and status said that everything works. Only the service looks at them all the
// time, so status has it from there.
func TestAConfigFileIsGone(t *testing.T) {
	folder := t.TempDir()
	home, path := fixture(t, &manifest.Manifest{Repos: map[string]manifest.RepoConfig{"web-app": {Path: folder, Vendors: []string{"claude"}}}})
	health := strings.TrimSuffix(upToDate, "}") + `,"config_files":[{"repo":"web-app","folder":"` + folder + `","agent":"claude","path":"` + folder + `/.mcp.json","gone":true}]}`
	servers := reply(`{"success":true,"data":{"servers":[]}}`)
	stub(t, home, map[string]http.HandlerFunc{"/healthz": reply(health), "/api/v1/servers": servers})
	want := []Attention{{
		Code: "files_old", Severity: Warning, Repo: "web-app", Command: "mcpscope render --repo web-app",
		Title:  "1 config file of web-app is gone",
		Detail: "In " + folder + ", .mcp.json is gone, so Claude Code cannot use the servers of MCPScope there.",
	}}
	if got := collect(t, path).Attention; !slices.Equal(got, want) {
		t.Fatalf("got %+v\nwant %+v", got, want)
	}
}

// An older service does not look at the files, and a newer one can write them in another way. A render of this program
// would not end what that one finds, so the item about the service comes first.
func TestConfigFilesOfAnotherBuild(t *testing.T) {
	home, path := fixture(t, &manifest.Manifest{Repos: map[string]manifest.RepoConfig{"web-app": {Path: t.TempDir(), Vendors: []string{"claude"}}}})
	health := strings.Replace(strings.TrimSuffix(upToDate, "}")+`,"config_files":[{"repo":"web-app","folder":"/web-app","agent":"claude","path":"/web-app/.mcp.json"}]}`,
		version.Version, "9.0.0", 1)
	stub(t, home, map[string]http.HandlerFunc{"/healthz": reply(health), "/api/v1/servers": reply(`{"success":true,"data":{"servers":[]}}`)})
	if got := collect(t, path).Attention; len(got) != 1 || got[0].Code != "service_outdated" {
		t.Fatalf("got %+v", got)
	}
}

func TestWordsForConfigFiles(t *testing.T) {
	const changed, takeOver = "somebody changed the entry docs after MCPScope wrote it", "mcpscope adopt /code/web-app --takeover-foreign"
	gone := func(folder, agent, file string) broker.ConfigFile {
		return broker.ConfigFile{Repo: "web-app", Folder: folder, Agent: agent, Path: folder + "/" + file, Gone: true}
	}
	old := func(folder, agent, file string) broker.ConfigFile {
		f := gone(folder, agent, file)
		f.Gone = false
		return f
	}
	left := func(folder, agent, file, problem, repair string) broker.ConfigFile {
		f := old(folder, agent, file)
		f.Problem, f.Repair = problem, repair
		return f
	}
	const main, fix = "/code/web-app", "/code/web-app-fix"
	cleaned := []broker.ConfigFile{gone(fix, "claude", ".mcp.json"), gone(fix, "codex", ".codex/config.toml"),
		gone(fix, "agy", ".agents/plugins/mcpscope-repo/mcp_config.json"), gone(fix, "agy", ".agents/plugins/mcpscope-repo/plugin.json"),
		gone(fix, "opencode", ".opencode/opencode.json")}
	var everywhere, many []broker.ConfigFile
	for i := range 6 {
		folder := fmt.Sprint(fix, "-", i)
		everywhere = append(everywhere, old(folder, "claude", ".mcp.json"), old(folder, "codex", ".codex/config.toml"))
		many = append(many, left(folder, "claude", ".mcp.json", changed, takeOver))
	}
	settings := old(main, "claude", "")
	settings.Path = "/code/.claude.json"
	exposes := left(main, "codex", ".codex/config.toml", "Git tracks this file, so MCPScope does not change it", "git rm --cached .codex/config.toml")
	exposes.Effect = "Commit the removal afterwards."

	for name, tc := range map[string]struct {
		files []broker.ConfigFile
		want  string // code|title|detail|command
	}{
		"after git clean in a worktree": {cleaned, "files_old|5 config files of web-app are gone|In " + fix + ", .mcp.json, .codex/config.toml, " +
			".agents/plugins/mcpscope-repo/mcp_config.json, .agents/plugins/mcpscope-repo/plugin.json and .opencode/opencode.json are gone, " +
			"so Claude Code, Codex, Antigravity and OpenCode cannot use the servers of MCPScope there.|mcpscope render --repo web-app"},
		"the settings changed": {everywhere, "files_old|12 config files of web-app are out of date|In " + fix + "-0, " + fix + "-1, " + fix + "-2 and 3 more, " +
			".mcp.json and .codex/config.toml are out of date, so Claude Code and Codex may not get the right servers there.|mcpscope render --repo web-app"},
		"one is gone and one is old": {[]broker.ConfigFile{gone(main, "claude", ".mcp.json"), old(main, "codex", ".codex/config.toml")},
			"files_old|2 config files of web-app are gone or out of date|In " + main + ", .mcp.json is gone, so Claude Code cannot use the servers of MCPScope there. " +
				"In " + main + ", .codex/config.toml is out of date, so Codex may not get the right servers there.|mcpscope render --repo web-app"},
		"Claude Code's own settings": {[]broker.ConfigFile{settings},
			"files_old|1 config file of web-app is out of date|In " + main + ", /code/.claude.json is out of date, so Claude Code may not get the right servers there.|mcpscope render --repo web-app"},
		"somebody changed one": {[]broker.ConfigFile{left(main, "claude", ".mcp.json", changed, takeOver)},
			"file_changed|1 config file of web-app needs a look|" + main + "/.mcp.json: " + changed + ". MCPScope leaves it alone, so Claude Code may not get the right servers there.|" + takeOver},
		"one is changed and one is gone": {[]broker.ConfigFile{gone(main, "claude", ".mcp.json"), left(fix, "codex", ".codex/config.toml", changed, takeOver)},
			"file_changed|1 config file of web-app needs a look|" + fix + "/.codex/config.toml: " + changed + ". MCPScope leaves it alone, so Codex may not get the right servers there. " +
				"In " + main + ", .mcp.json is gone, so Claude Code cannot use the servers of MCPScope there.|" + takeOver},
		"many are changed": {many, "file_changed|6 config files of web-app need a look|" + fix + "-0/.mcp.json: " + changed + ". " + fix + "-1/.mcp.json: " + changed + ". " +
			fix + "-2/.mcp.json: " + changed + ". 3 more files need a look. MCPScope leaves them alone, so Claude Code may not get the right servers there.|" + takeOver},
		"the command needs one more step": {[]broker.ConfigFile{exposes}, "file_changed|1 config file of web-app needs a look|" + main + "/.codex/config.toml: " + exposes.Problem +
			". MCPScope leaves it alone, so Codex may not get the right servers there. Commit the removal afterwards.|" + exposes.Repair},
		"a command that takes the agent out": {[]broker.ConfigFile{left(main, "claude", ".mcp.json", "it is not plain JSON", "mcpscope adopt /code/web-app --vendors codex,agy,opencode")},
			"file_changed|1 config file of web-app needs a look|" + main + "/.mcp.json: it is not plain JSON. MCPScope leaves it alone, so Claude Code may not get the right servers there. " +
				"Put it right yourself, or use the command: it connects web-app without Claude Code.|mcpscope adopt /code/web-app --vendors codex,agy,opencode"},
		"a command that leaves no agent": {[]broker.ConfigFile{left(main, "claude", ".mcp.json", "it is not plain JSON", "mcpscope adopt /code/web-app --shadow")},
			"file_changed|1 config file of web-app needs a look|" + main + "/.mcp.json: it is not plain JSON. MCPScope leaves it alone, so Claude Code may not get the right servers there. " +
				"Repair it yourself, or connect web-app read only. The command asks you to confirm before MCPScope stops updating all its config files.|mcpscope adopt /code/web-app --shadow"},
		"no command helps, and nobody knows which file": {[]broker.ConfigFile{left(main, "", "", "permission denied", "")},
			"file_changed|1 config file of web-app needs a look|" + main + "/: permission denied. MCPScope leaves it alone, so agents may not get the right servers there.|mcpscope doctor"},
	} {
		r := repo("web-app")
		r.Vendors = renderer.Agents
		for _, f := range tc.files {
			if f.Folder != main {
				r.Worktrees = append(r.Worktrees, Worktree{Path: f.Folder, Scope: r.Slug})
			}
			if strings.HasSuffix(f.Repair, " --shadow") {
				r.Vendors = []string{"claude"}
			}
		}
		s := online(nil, repo("api-server"), r)
		s.configFiles = tc.files
		var got []string
		for _, a := range attention(s) {
			if got = append(got, strings.Join([]string{a.Code, a.Title, a.Detail, a.Command}, "|")); a.Repo != "web-app" || a.Severity != Warning {
				t.Errorf("%s: %+v", name, a)
			}
		}
		if !slices.Equal(got, []string{tc.want}) {
			t.Errorf("%s: got\n  %s\nwant\n  %s", name, strings.Join(got, "\n  "), tc.want)
		}
	}
}

// Each problem is one item. Where another one is about the files, or says to write them again, this one is not there.
func TestNoSecondItemAboutAFile(t *testing.T) {
	codex := broker.ConfigFile{Repo: "web-app", Folder: "/code/web-app", Agent: "codex", Path: "/code/web-app/.codex/config.toml"}
	claude := broker.ConfigFile{Repo: "web-app", Folder: "/code/web-app", Agent: "claude", Path: "/code/web-app/.mcp.json"}
	lost, own, others := codex, claude, claude
	lost.Gone, own.Copy, others.Copy = true, renderer.OwnProgram(), "/usr/local/bin/mcpscope"
	moved, off := repo("web-app"), repo("web-app")
	moved.PathExists = false
	off.trust, off.leftOut = "trusted", []string{"notion"}
	off.Vendors = []string{"claude", "codex"}
	for name, tc := range map[string]struct {
		repo  Repo
		files []broker.ConfigFile
		want  []string // code and title
	}{
		"nothing is wrong":        {repo("web-app"), nil, nil},
		"this copy wrote it":      {repo("web-app"), []broker.ConfigFile{own}, nil},
		"another copy wrote it":   {repo("web-app"), []broker.ConfigFile{others}, []string{"files_old 1 config file of web-app is out of date"}},
		"the folder is gone":      {moved, []broker.ConfigFile{claude}, []string{"repo_missing The folder of web-app is missing"}},
		"an agent has an old key": {withOldKey(repo("web-app"), "mcpscope render --repo web-app"), []broker.ConfigFile{claude}, []string{"old_local_key An agent in web-app uses an old key"}},
		"only the agent has an old key": {withOldKey(repo("web-app"), ""), []broker.ConfigFile{claude},
			[]string{"old_local_key An agent in web-app uses an old key", "files_old 1 config file of web-app is out of date"}},
		"another folder cannot be written": {unwritten("web-app", ""), []broker.ConfigFile{claude},
			[]string{"files_not_written MCPScope could not write all config files of web-app", "files_old 1 config file of web-app is out of date"}},
		"Codex leaves out a server":              {off, []broker.ConfigFile{codex}, []string{"off_in_codex notion is turned off in Codex"}},
		"Codex leaves out a server, and another": {off, []broker.ConfigFile{claude, codex}, []string{"off_in_codex notion is turned off in Codex", "files_old 1 config file of web-app is out of date"}},
		"Codex does that, and its file is gone":  {off, []broker.ConfigFile{lost}, []string{"off_in_codex notion is turned off in Codex", "files_old 1 config file of web-app is gone"}},
	} {
		s := online(nil, tc.repo)
		s.configFiles = tc.files
		var got []string
		for _, a := range attention(s) {
			got = append(got, a.Code+" "+a.Title)
		}
		if !slices.Equal(got, tc.want) {
			t.Errorf("%s: got %q, want %q", name, got, tc.want)
		}
	}
}

// Status reads the current settings after the service reply. A command may have disconnected an agent in between.
func TestAnOldReplyAfterAnAgentLeaves(t *testing.T) {
	for _, all := range []bool{false, true} {
		r := repo("web-app")
		if all {
			r.TrackOnly, r.Vendors = true, nil
		}
		s := online(nil, r)
		s.configFiles = []broker.ConfigFile{{Repo: r.Slug, Agent: "codex", Folder: r.AbsPath, Path: r.AbsPath + "/.codex/config.toml", Gone: true}}
		if got := attention(s); len(got) != 0 {
			t.Errorf("the repository no longer uses Codex, and status says %+v", got)
		}
	}
}

// Each refusal suggests leaving one agent out. Doing that alone can leave another file in the way.
func TestOneCommandForTwoBrokenFiles(t *testing.T) {
	r := repo("web-app")
	r.Vendors = []string{"agy", "claude", "codex", "opencode"}
	const adopt = "mcpscope adopt /code/web-app"
	r.files = []broker.ConfigFile{
		{Agent: "claude", Path: r.AbsPath + "/.mcp.json", Problem: "not JSON", Repair: adopt + " --vendors agy,codex,opencode"},
		{Agent: "codex", Path: r.AbsPath + "/.codex/config.toml", Problem: "not TOML", Repair: adopt + " --vendors agy,claude,opencode"},
	}
	_, detail, cmd := r.filesInWords()
	if cmd != adopt+" --vendors agy,opencode" || !strings.Contains(detail, "without Claude Code and Codex") {
		t.Errorf("%s: %s", cmd, detail)
	}
	r.files[0].Repair = adopt + " --takeover-foreign"
	if _, _, cmd := r.filesInWords(); cmd != adopt+" --takeover-foreign --vendors agy,claude,opencode" {
		t.Errorf("the other file needs a takeover too, got %s", cmd)
	}
}

func TestAWorktreeLeftAfterTheCheck(t *testing.T) {
	r := repo("web-app")
	r.Worktrees = []Worktree{{Path: "/code/web-app-fix", Scope: r.Slug}}
	s := online(nil, r)
	s.configFiles = []broker.ConfigFile{{Repo: r.Slug, Agent: "claude", Folder: "/code/web-app-fix", Path: "/code/web-app-fix/.mcp.json", Gone: true}}
	if got := attention(s); len(got) != 1 || got[0].Code != "files_old" {
		t.Fatalf("the worktree is still there, got %+v", got)
	}
	s.Repos[0].Worktrees[0].Scope = "hotfix"
	if got := attention(s); len(got) != 0 {
		t.Errorf("the worktree has its own settings now, got %+v", got)
	}
	s.Repos[0].Worktrees = []Worktree{}
	if got := attention(s); len(got) != 0 {
		t.Errorf("the worktree went away after the service replied, got %+v", got)
	}
}
