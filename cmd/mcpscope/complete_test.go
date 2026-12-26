package main

import (
	"flag"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/brandonwie/mcpscope/internal/manifest"
)

// completed returns the words that a shell gets for a line. A line that ends with a space
// starts a new word.
func completed(t *testing.T, line string) []string {
	t.Helper()
	words := strings.Split(line, " ")[1:]
	out, err := captureRun(t, append([]string{"__complete"}, words...)...)
	if err != nil {
		t.Fatalf("%q: %v", line, err)
	}
	var got []string
	for _, l := range strings.Split(strings.TrimSpace(out), "\n") {
		word, _, _ := strings.Cut(l, "\t")
		got = append(got, word)
	}
	return got
}

func TestCompletion(t *testing.T) {
	home := testHome(t)
	saveFixture(t, home)
	other := filepath.Join(home, "other.json")
	if _, err := captureRun(t, "init", "--manifest", other); err != nil {
		t.Fatal(err)
	}
	fakeService(t, home, func(_ http.ResponseWriter, r *http.Request) {
		t.Errorf("completion asked the service for %s", r.URL)
	})
	const servers = "github linear notion playwright postgres-local sentry"
	for _, tc := range []struct{ line, want string }{
		{"mcpscope on ", servers},
		{"mcpscope pause no", servers}, // the shell picks the words that match
		{"mcpscope on notion ", ""},
		{"mcpscope on notion --repo ", "docs-site web-app"},
		{"mcpscope on --repo web-app ", servers},
		{"mcpscope on --repo=w", "--repo=docs-site --repo=web-app"},
		{"mcpscope on notion --repo ../", ":files"},
		{"mcpscope on --manifest " + other + " ", "notion"},
		{"mcpscope on --manifest=~/other.json ", "notion"},
		{"mcpscope on --manifest /nonexistent ", ""},
		{"mcpscope default notion ", "on off"},
		{"mcpscope toggle web-app notion ", "on off inherit"},
		{"mcpscope toggle web-app notion on --exposure ", "native gateway"},
		{"mcpscope open ", strings.Join(appSections, " ")},
		{"mcpscope open servers ", servers},
		{"mcpscope open repos ", "docs-site web-app"},
		{"mcpscope service ", "status install uninstall restart"},
		{"mcpscope completion ", "zsh bash fish"},
		{"mcpscope adopt . --servers notion,", "notion,github notion,linear notion,playwright notion,postgres-local notion,sentry"},
		{"mcpscope adopt . --vendors ", "claude codex agy opencode"},
		{"mcpscope agents claude ", "codex agy opencode"},
		{"mcpscope agents claude,", "claude,codex claude,agy claude,opencode"},
		{"mcpscope agents claude --repo ", "docs-site web-app"},
		{"mcpscope add ", ""}, // the name is new
		{"mcpscope remove ", servers},
		{"mcpscope disallow ", servers},
		{"mcpscope off linear --remove --repo ", "docs-site web-app"},
		{"mcpscope adopt ", ":files"},
		{"mcpscope scan ~/a ", ":files"}, // it takes many folders
		{"mcpscope stdio-shim --repo web-app -- npx ", ":files"},
		{"mcpscope events --", "--exit-on-stdin-close --json --manifest --help"},
		{"mcpscope -", "--help --version"},
		{"mcpscope nonsense ", ""},
	} {
		if got := strings.Join(completed(t, tc.line), " "); got != tc.want {
			t.Errorf("%q gave %q, want %q", tc.line, got, tc.want)
		}
	}
	for _, line := range []string{"mcpscope ", "mcpscope help "} {
		if got := completed(t, line); len(got) != len(allCommands()) || !slices.Contains(got, "status") || slices.Contains(got, "__complete") {
			t.Errorf("%q gave %q", line, got)
		}
	}
}

// The shell shows the address of a server next to its name.
func TestCompletionHidesKeysInAddresses(t *testing.T) {
	path := saveFixture(t, testHome(t))
	m := readManifest(t, path)
	linear := m.Servers["linear"]
	linear.URL += "?workspace=private-value"
	m.Servers["linear"] = linear
	if err := manifest.Save(path, m); err != nil {
		t.Fatal(err)
	}
	out, err := captureRun(t, "__complete", "on", "")
	if err != nil || !strings.Contains(out, "\nlinear\thttps://linear.example.com/mcp?workspace=") || strings.Contains(out, "private-value") {
		t.Errorf("%v\n%s", err, out)
	}
}

func TestCompletionOfBackups(t *testing.T) {
	home := testHome(t)
	saveFixture(t, home)
	first := restoreID(t, succeeds(t, "adopt "+home+"/web-app"))
	second := restoreID(t, succeeds(t, "adopt "+home+"/docs-site"))
	for line, want := range map[string]string{
		"mcpscope backups ":                                "list delete",
		"mcpscope backups list ":                           "",
		"mcpscope backups delete ":                         second + " " + first,
		"mcpscope backups delete " + second + " ":          first,
		"mcpscope backups delete --confirm ":               "delete lost",
		"mcpscope backups delete --older-than ":            "7d 30d 90d",
		"mcpscope backups delete --older-than 30d ":        "",
		"mcpscope restore ":                                second + " " + first,
		"mcpscope restore --json ":                         second + " " + first,
		"mcpscope restore --last ":                         "",
		"mcpscope restore --state-dir ~/nothing-here ":     "",
		"mcpscope restore --state-dir=" + home + " " + "2": second + " " + first,
	} {
		if got := strings.Join(completed(t, line), " "); got != want {
			t.Errorf("%q gave %q, want %q", line, got, want)
		}
	}
	if out := succeeds(t, "__complete restore"); strings.Contains(out, "web-app") {
		t.Errorf("a command name completes to %s", out)
	}
	if out, _ := captureRun(t, "__complete", "restore", ""); !strings.Contains(out, first+"\t20") || !strings.Contains(out, ", connected web-app\n") {
		t.Errorf("no word about the backup: %s", out)
	}
}

// Every argument and every flag value either completes to something or is known to have
// nothing to offer, so that a new command cannot miss its completion.
func TestCompletionKnowsEveryPlaceholder(t *testing.T) {
	home := testHome(t)
	saveFixture(t, home)
	succeeds(t, "adopt "+home+"/api-server") // for the list of backups
	nothing := []string{"header", "hash", "levels", "variable", "address", "host"}
	for _, c := range allCommands() {
		fs, _ := c.flags()
		line := commandLine{command: c, flags: fs, args: []string{"servers"}}
		for _, p := range placeholders(c.args) {
			if len(line.values(p.name, p.choices, "")) == 0 && !slices.Contains(nothing, p.name) {
				t.Errorf("%s <%s> completes to nothing", c.name, p.name)
			}
		}
		fs.VisitAll(func(f *flag.Flag) {
			kind, _ := flag.UnquoteUsage(f)
			if !isSwitch(f) && len(line.flagValues(f, "")) == 0 && kind != "name" && !slices.Contains(nothing, kind) {
				t.Errorf("%s --%s %s completes to nothing", c.name, f.Name, kind)
			}
		})
	}
}

// Each script runs in its own shell, with the parts replaced that need a terminal.
func TestCompletionScripts(t *testing.T) {
	home := testHome(t)
	saveFixture(t, home)
	bin := t.TempDir()
	if err := os.Symlink(os.Args[0], filepath.Join(bin, "mcpscope")); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("MCPSCOPE_TEST_MAIN", "1")

	const inBash = `
eval "$(mcpscope completion bash)"
line=$1; COMP_LINE=$line COMP_POINT=${#line}
_mcpscope
printf '%s\n' "${COMPREPLY[@]}"`
	const inZsh = `
compdef() { [[ "$*" == "_mcpscope mcpscope" ]] || print "compdef $*" }
_describe() { print -rl -- "${(@)${(P)@[-1]}%%:*}" }
_files() { print files }
source <(mcpscope completion zsh)
words=("${(@s: :)1}") CURRENT=${#words} PREFIX=${words[-1]}
_mcpscope`
	const inFish = `
mcpscope completion fish | source
complete -C "$argv[1]" | string replace -r '\t.*' ''`

	for _, tc := range []struct {
		shell, script string
		check         []string // how the shell checks the syntax of a file
		want          map[string]string
	}{
		{"/bin/bash", inBash, []string{"-n"}, map[string]string{
			"mcpscope on no":                    "notion",
			"mcpscope on notion --repo=web":     "web-app", // bash puts it after the =
			"mcpscope on notion --repo d":       "docs-site",
			"mcpscope adopt x --servers a,sent": "a,sentry",
			"mcpscope adopt x":                  "",
		}},
		{"zsh", inZsh, []string{"-n"}, map[string]string{
			"mcpscope on notion --repo ":  "docs-site web-app",
			"mcpscope open repos ":        "docs-site web-app",
			"mcpscope on --repo=w":        "--repo=docs-site --repo=web-app",
			"mcpscope adopt ":             "files",
			"mcpscope toggle web-app x o": "on off inherit",
		}},
		{"fish", inFish, []string{"-n"}, map[string]string{
			"mcpscope on no":                "notion",
			"mcpscope on notion --repo=web": "--repo=web-app",
		}},
	} {
		t.Run(filepath.Base(tc.shell), func(t *testing.T) {
			shell, err := exec.LookPath(tc.shell)
			if err != nil {
				t.Skip(err)
			}
			run := func(args ...string) string {
				t.Helper()
				out, err := exec.Command(shell, args...).CombinedOutput()
				if err != nil {
					t.Fatalf("%v: %v\n%s", args, err, out)
				}
				return string(out)
			}
			name := filepath.Base(tc.shell)
			run(append(tc.check, filepath.Join("completions", "mcpscope."+name))...)
			for line, want := range tc.want {
				args := []string{"-c", tc.script, name, line}
				if name == "fish" { // it has no name before the arguments
					args = []string{"-c", tc.script, line}
				}
				if got := strings.Join(strings.Fields(run(args...)), " "); got != want {
					t.Errorf("%q gave %q, want %q", line, got, want)
				}
			}
		})
	}
}
