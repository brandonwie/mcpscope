package main

import (
	"errors"
	"flag"
	"strings"
	"testing"
)

func TestEveryCommandHasHelp(t *testing.T) {
	list, err := captureRun(t, "help")
	if err != nil {
		t.Fatal(err)
	}
	for _, title := range []string{"Everyday", "Set up", "Inspect", "Service", "Advanced"} {
		if !strings.Contains(list, "\n"+title+"\n") {
			t.Errorf("the command list has no group %q", title)
		}
	}
	for _, c := range allCommands() {
		if !strings.Contains(list, "\n  "+c.name) || !strings.Contains(list, c.summary) {
			t.Errorf("the command list does not show %s", c.name)
		}
		fs, _ := c.flags()
		for _, args := range [][]string{{"help", c.name}, {c.name, "--help"}, {c.name, "-h"}} {
			out, err := captureRun(t, args...)
			if err != nil {
				t.Errorf("%v: %v", args, err)
			}
			for _, want := range []string{c.summary, c.usage(), c.example} {
				if want == "" || !strings.Contains(out, want) {
					t.Errorf("%v does not show %q:\n%s", args, want, out)
				}
			}
			fs.VisitAll(func(f *flag.Flag) {
				if !strings.Contains(out, "\n  --"+f.Name+" ") || f.Usage == "" {
					t.Errorf("%v does not explain --%s", args, f.Name)
				}
			})
		}
	}
}

func parseLine(line string) error {
	words := strings.Fields(line)
	c, err := findCommand(words[1])
	if err != nil {
		return err
	}
	fs, _ := c.flags()
	return c.parse(fs, words[2:])
}

func TestExamplesParse(t *testing.T) {
	for _, c := range allCommands() {
		if err := parseLine(c.example); err != nil {
			t.Errorf("%s: %v", c.example, err)
		}
	}
}

// Scripts, agents and older apps call the tool with these lines from version 0.3.
func TestOldCommandLinesParse(t *testing.T) {
	for _, line := range strings.Split(strings.TrimSpace(`
mcpscope service status --json
mcpscope service --json install
mcpscope stdio-shim --repo web-app --server playwright --manifest m --state-dir d --socket s -- npx -y pkg --help --repo x
mcpscope serve --manifest m --state-dir d --listen 127.0.0.1:0 --socket s
mcpscope init --manifest m --force --empty
mcpscope import-b3 b3.json --manifest m --catalog-only --force --json
mcpscope scan --depth 3 --allow-home --json ~/a ~/b
mcpscope audit --repo ~/a --manifest m --json
mcpscope audit ~/a
mcpscope onboard --apply --plan-sha abc --servers a,b --vault-headers --prune-global --dry-run --manifest m --state-dir d --json
mcpscope vault set-header docs X-Api-Key --value-stdin --manifest m --state-dir d --json
mcpscope vault set-header docs X-Api-Key --from-env KEY
mcpscope vault clear-headers docs --json
mcpscope adopt ~/a --json --manifest m --slug s --vendors claude,codex --servers a,b --from-config f --plan-sha abc --claude-local-fallback --takeover-foreign --prune-global --shadow --confirm worktree,untrack --dry-run --state-dir d
mcpscope restore --state-dir d --json some-id
mcpscope backups --state-dir d --json
mcpscope verify web-app notion --kill-test --json --manifest m
mcpscope render --manifest m --repo web-app --dry-run --check --no-exclude --json
mcpscope migrate-home --manifest m --dry-run --json
mcpscope toggle web-app notion on --manifest m --exposure gateway --approve-stdio --no-render --json
mcpscope kill notion off --manifest m --json
mcpscope add-repo ~/a --manifest m --slug s --vendors claude --servers a --from-config f --no-render --confirm worktree --json
mcpscope remove-repo web-app --clean --manifest m --json
mcpscope cache stats --json
mcpscope cache clear --server notion --json --manifest m
mcpscope cache mode --tier2 on --json
mcpscope cache mode off
mcpscope broker status --json --manifest m
mcpscope broker sync --json
mcpscope broker login notion --no-browser --json
mcpscope broker login notion --ssh my-linux-host
mcpscope broker logout notion --json
mcpscope broker activity --json
mcpscope doctor --manifest m --json
mcpscope status --manifest m --json
`), "\n") {
		if err := parseLine(line); err != nil {
			t.Errorf("%s: %v", line, err)
		}
	}
}

func TestFlagsMayStandAnywhere(t *testing.T) {
	c, err := findCommand("toggle")
	if err != nil {
		t.Fatal(err)
	}
	fs, _ := c.flags()
	if err := c.parse(fs, []string{"web-app", "--exposure", "gateway", "notion", "--json", "on"}); err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(fs.Args(), " "); got != "web-app notion on" || fs.Lookup("exposure").Value.String() != "gateway" {
		t.Fatalf("arguments %q, exposure %q", got, fs.Lookup("exposure").Value)
	}
	c, _ = findCommand("stdio-shim")
	fs, _ = c.flags()
	if err := c.parse(fs, []string{"--repo", "web-app", "--", "npx", "--repo", "other", "-h"}); err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(fs.Args(), " "); got != "npx --repo other -h" || fs.Lookup("repo").Value.String() != "web-app" {
		t.Fatalf("the shim changed the command of the agent: %q", got)
	}
}

func TestWrongCommandLines(t *testing.T) {
	for _, tc := range []struct{ line, want string }{
		{"statsu", `Did you mean "status"?`},
		{"connect", `Did you mean "adopt"?`},
		{"undo", `Did you mean "restore"?`},
		{"health --json", `Did you mean "doctor"?`},
		{"qwertyuiop", "mcpscope help"},
		{"help statsu", `Did you mean "status"?`},
		{"doctor --jsn", "Did you mean --json?"},
		{"doctor extra", `unexpected argument "extra"`},
		{"render --repo", "--repo needs a value"},
		{"scan --depth many ~/a", `invalid value "many" for --depth`},
		{"doctor --json=maybe", "--json takes no value"},
		{"toggle web-app notion", "missing <on|off>"},
		{"toggle web-app notion maybe", "expected on or off"},
		{"kill notion enable", "expected on or off"},
		{"service stauts", `Did you mean "status"?`},
		{"broker login", "needs the name of a server"},
		{"broker status notion", "takes no server"},
		{"cache mode", "expected on or off"},
		{"cache clear notion", "mcpscope cache clear --server notion"},
		{"cache stats notion", "stats takes no name"},
		{"stdio-shim --server playwright -- npx", "needs --server and either --global or --repo"},
		{"stdio-shim --repo web-app -- npx", "needs --server and either --global or --repo"},
		{"stdio-shim --global -- npx", "needs --server and either --global or --repo"},
		{"stdio-shim --global --repo web-app --server playwright -- npx", "choose either --global or --repo"},
		{"vault set-header docs", "needs a header name"},
		{"scan", "missing <folder>"},
		{"on notion --repo=", "--repo is empty"}, // as from a script whose variable is not set
		{"off notion --repo=", "--repo is empty"},
		{"agents claude --repo=", "--repo is empty"},
		{"agents claude,cursor", `no config files for "cursor". It knows claude, codex, agy and opencode`},
		{"agents Antigravity", `Did you mean "agy"?`},
		{"agents ,", `an agent is missing in the list ","`},
		{"remove", "missing <server>"},
		{"disallow", "missing <server>"},
		{"scan /nonexistent --depth 0", "--depth starts at 1"},
		{"scan /nonexistent --depth -1", "--depth starts at 1"},
		{"--version extra", `unexpected argument "extra"`},
		{"adopt /nonexistent --confirm worktrees", `Did you mean "worktree"?`},
		{"adopt /nonexistent --confirm worktree,bogus", `--confirm does not know "bogus". It takes: worktree, untrack, prune`},
		{"add-repo /nonexistent --confirm prune", `--confirm does not know "prune". It takes: worktree`},
		{"vault set-header linear X-Api-Key --value-stdin --confirm bogus", `--confirm does not know "bogus". It takes: sign-in`},
		{"audit web-app --repo docs-site", `give only one of "web-app" and --repo "docs-site"`},
		{"trust web-app --repo docs-site", `give only one of "web-app" and --repo "docs-site"`},
		{"cache mode on --tier2 off", `give only one of "on" and --tier2 "off"`},
	} {
		out, err := captureRun(t, strings.Fields(tc.line)...)
		var wrong *usageError
		if !errors.As(err, &wrong) || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: got %v, want a usage error with %q", tc.line, err, tc.want)
		}
		if out != "" {
			t.Errorf("%s: an error belongs on stderr, not in the output: %q", tc.line, out)
		}
	}
}

func TestExitCodes(t *testing.T) {
	for _, tc := range []struct {
		args   []string
		code   int
		stderr string
	}{
		{nil, 0, ""},
		{[]string{"--help"}, 0, ""},
		{[]string{"doctor", "--help"}, 0, ""},
		{[]string{"--version"}, 0, ""},
		{[]string{"doctor", "--bogus"}, 2, "Usage: mcpscope doctor [flags]"},
		{[]string{"nonsense"}, 2, "unknown command"},
		{[]string{""}, 2, "unknown command \"\"\nSee all commands with: mcpscope help"},
		{[]string{"render"}, 1, "mcpscope init"},
		{[]string{"render", "--check", "--manifest", "/nonexistent/manifest.json"}, 1, "there is no manifest at /nonexistent/manifest.json\n"},
	} {
		cmd := commandProcess(tc.args...)
		var stdout, stderr strings.Builder
		cmd.Stdout, cmd.Stderr = &stdout, &stderr
		_ = cmd.Run()
		if got := cmd.ProcessState.ExitCode(); got != tc.code || !strings.Contains(stderr.String(), tc.stderr) {
			t.Errorf("%v: exit %d, want %d; stderr %q", tc.args, got, tc.code, stderr.String())
		}
		if (tc.code == 0) != (stdout.Len() > 0 && stderr.Len() == 0) {
			t.Errorf("%v: wrong stream. stdout %q, stderr %q", tc.args, stdout.String(), stderr.String())
		}
	}
}
