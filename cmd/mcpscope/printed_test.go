package main

import (
	"flag"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
)

// Each command in a sentence of MCPScope is one that it has, with flags that this command knows.
func TestPrintedCommandsExist(t *testing.T) {
	commands, flags := regexp.MustCompile("mcpscope ([a-z][a-z0-9-]+)([^\"`\\\\&]*)"), regexp.MustCompile(`--([a-z][a-z-]+)`)
	other := []string{"already", "command", "daemon", "failed", "for"} // words about the program
	found := 0
	err := filepath.WalkDir("../..", func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() && strings.HasPrefix(d.Name(), ".") && path != "../.." {
			return filepath.SkipDir
		}
		if d.IsDir() || !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
			return nil
		}
		raw, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		for _, line := range strings.Split(string(raw), "\n") {
			if strings.HasPrefix(strings.TrimSpace(line), "//") {
				continue
			}
			for _, m := range commands.FindAllStringSubmatch(line, -1) {
				if slices.Contains(other, m[1]) {
					continue
				}
				c, err := findCommand(m[1])
				if err != nil {
					t.Errorf("%s: %v\n%s", path, err, strings.TrimSpace(line))
					continue
				}
				found++
				set := flag.NewFlagSet(c.name, flag.ContinueOnError)
				c.setup(set)
				for _, f := range flags.FindAllStringSubmatch(m[2], -1) {
					if set.Lookup(f[1]) == nil {
						t.Errorf("%s: %s has no flag --%s\n%s", path, c.name, f[1], strings.TrimSpace(line))
					}
				}
			}
		}
		return nil
	})
	if err != nil || found < 100 {
		t.Errorf("%d commands, %v", found, err)
	}
}

// follow runs a command line, and then the command that each answer prints, as a person does who copies it.
func follow(t *testing.T, line string) (out string, lines []string) {
	t.Helper()
	repair, confirm := regexp.MustCompile(`Repair it with: mcpscope (.+)`), regexp.MustCompile(`To proceed, add (--confirm \S+)`)
	for len(lines) < 5 {
		lines = append(lines, line)
		out, err := captureRun(t, strings.Fields(line)...)
		if err == nil {
			return out, lines
		}
		if next := repair.FindStringSubmatch(err.Error()); next != nil {
			line = next[1]
		} else if next := confirm.FindStringSubmatch(err.Error()); next != nil && len(lines) == 1 {
			line += " " + next[1]
		} else {
			t.Fatalf("%q ends with: %v", lines, err)
		}
	}
	t.Fatalf("no command helps: %q", lines)
	return "", nil
}

// The way on was printed without what the person had chosen: it asked the same question again, or it connected the
// folder with other agents and another name.
func TestTheRepairOfAConnectRepeatsWhatThePersonChose(t *testing.T) {
	const own = `{"mcpServers": {"notion": {"type": "http", "url": "https://notion.example.com/mcp"}}}`
	for _, tt := range []struct{ name, line, ends string }{
		{"foreign", "adopt fix", "adopt ~/fix --confirm worktree --takeover-foreign"},
		{"shared", "adopt fix", "adopt ~/fix --confirm worktree --claude-local-fallback"},
		{"foreign", "adopt fix --slug shop --vendors claude,codex --servers linear", "adopt ~/fix --confirm worktree --slug shop --vendors claude,codex --servers linear --takeover-foreign"},
		{"shared", "adopt fix --slug shop --vendors claude,codex --servers linear", "adopt ~/fix --confirm worktree --slug shop --vendors claude,codex --servers linear --claude-local-fallback"},
		{"foreign", "adopt fix --dry-run", "adopt ~/fix --confirm worktree --takeover-foreign"},
		{"foreign", "add-repo fix --confirm worktree --slug shop --vendors claude,codex --servers linear,notion,figma --from-config figma.json", "adopt ~/fix --confirm worktree --slug shop --vendors claude,codex --servers linear,notion --takeover-foreign"},
	} {
		home := testHome(t)
		path := saveFixture(t, home)
		t.Chdir(home)
		addWorktree(t, "api-server", filepath.Join(home, "fix"))
		writeFile(t, "fix/.mcp.json", own)
		writeFile(t, "figma.json", `{"mcpServers": {"figma": {"type": "http", "url": "https://figma.example.com/mcp"}}}`)
		if tt.name == "shared" {
			git(t, "fix", "add", ".mcp.json")
		}
		out, lines := follow(t, tt.line)
		if last := lines[len(lines)-1]; last != tt.ends || !strings.Contains(out, "through MCPScope: ") {
			t.Errorf("%q\nwant %q at the end\n%s", lines, tt.ends, out)
		}
		slug := "fix"
		if strings.Contains(tt.line, "shop") {
			slug = "shop"
		}
		got, ok := readManifest(t, path).Repos[slug]
		if !ok || len(got.Vendors) != map[string]int{"fix": 4, "shop": 2}[slug] || got.Servers["linear"].Enabled != (slug == "shop") {
			t.Errorf("%s: %+v", tt.line, got)
		}
	}
}

// Nothing is there that `git init` could make: Git stops at the file of the worktree.
func TestAWorktreeWithoutItsRepositoryNeedsNoGitInit(t *testing.T) {
	home := testHome(t)
	saveFixture(t, home)
	t.Chdir(home)
	addWorktree(t, "api-server", filepath.Join(home, "fix"))
	if err := os.Rename("api-server", "moved"); err != nil {
		t.Fatal(err)
	}
	const repair = "git worktree repair ~/fix"
	for _, line := range []string{"adopt fix", "add-repo fix"} {
		refuses(t, line, "~/fix belongs to a repository that is not in its old place any more", "`"+repair+"`")
	}
	git(t, "moved", "worktree", "repair", filepath.Join(home, "fix"))
	succeeds(t, "adopt fix --confirm worktree")

	writeFile(t, "ui/.git", "gitdir: ../moved/.git/modules/ui\n") // Git repairs only worktrees
	refuses(t, "adopt ui", "Git looks for it at ~/moved/.git/modules/ui. Put it back there, or write its new place into ~/ui/.git.")
}

// `git init` made a second repository in a bare one. Its worktree is the folder to connect.
func TestABareRepositoryNeedsNoGitInit(t *testing.T) {
	home := testHome(t)
	saveFixture(t, home)
	t.Chdir(home)
	git(t, "api-server", "commit", "-q", "--allow-empty", "-m", "first")
	git(t, home, "clone", "-q", "--bare", "api-server", "bare.git")
	const why, command = "~/bare.git is a bare Git repository, so no agent works in it. ", "adopt ~/fix"
	lines := []string{"adopt bare.git", "add-repo bare.git", "on notion --repo bare.git"}
	for _, line := range lines {
		refuses(t, line, why+"Make a worktree of it with `git worktree add`, and connect that one")
	}
	git(t, "bare.git", "worktree", "add", "-q", "-b", "fix", filepath.Join(home, "fix"))
	for _, line := range lines {
		refuses(t, line, why+"Connect one of its worktrees with: `mcpscope "+command+"`")
	}
	succeeds(t, command)
	refuses(t, "adopt bare.git", why+"Use one of its worktrees, which are connected as fix")
	succeeds(t, "adopt bare.git --shadow", "Connected bare.git read only.")
	refuses(t, "on linear --repo bare.git", "bare.git is connected read only, so its agents get nothing from MCPScope. It writes config files only in a repository with a work tree, and ~/bare.git is none")

	git(t, home, "init", "-q") // somebody keeps the settings of the home folder in Git
	git(t, home, "init", "-q", "--bare", "empty.git")
	refuses(t, "adopt empty.git", "~/empty.git is a bare Git repository")
}
