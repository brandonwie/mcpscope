package main

import (
	"errors"
	"flag"
	"maps"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/brandonwie/mcpscope/internal/onboard"
)

// An empty word comes from a script whose variable is not set. This goes through the words and the flags of
// every command, also of those that a test cannot run.
func TestNoCommandTakesAnEmptyWord(t *testing.T) {
	for _, c := range allCommands() {
		refused := func(what string, args ...string) {
			t.Helper()
			fs, _ := c.flags()
			err := c.parse(fs, args)
			var wrong *usageError
			if !errors.As(err, &wrong) || !strings.Contains(err.Error(), what) {
				t.Errorf("%s %q: got %v, want a usage error about %s", c.name, args, err, what)
			}
		}
		own, _, wraps := strings.Cut(c.args, "--")
		words := []string{}
		for _, p := range placeholders(own) {
			words = append(words, slices.Concat(p.choices, []string{"x"})[0])
		}
		for i, p := range placeholders(own) {
			refused("<"+p.name+"> is empty", slices.Replace(slices.Clone(words), i, i+1, "")...)
			refused("<"+p.name+"> is empty", slices.Replace(slices.Clone(words), i, i+1, " ")...)
			if p.many {
				refused("<"+p.name+"> is empty", slices.Concat(words, []string{"y", ""})...)
			}
		}
		fs, _ := c.flags()
		fs.VisitAll(func(f *flag.Flag) {
			if !isSwitch(f) {
				refused("--"+f.Name, slices.Concat([]string{"--" + f.Name, ""}, words)...)
				refused("--"+f.Name, slices.Concat([]string{"--" + f.Name + "= ,"}, words)...)
			}
		})
		if wraps { // it is up to the other command what an empty word means
			if err := c.parse(fs, slices.Concat(words, []string{"--", "npx", ""})); err != nil {
				t.Errorf("%s with an empty word for another command: %v", c.name, err)
			}
		}
	}
}

// An empty word never means all of them, the last one, the opposite, or the one around the current folder. In a list
// of agents, it does not mean that the others lose their servers.
func TestAnEmptyWordChangesNothing(t *testing.T) {
	home := testHome(t)
	saveFixture(t, home)
	t.Chdir(filepath.Join(home, "web-app"))
	t.Setenv("CLAUDE_CONFIG_DIR", home)
	t.Setenv("KEY", "another-value")
	writeFile(t, filepath.Join(home, ".claude.json"), `{"mcpServers":{"figma":{"url":"https://figma.example.com/mcp"}}}`)
	writeFile(t, filepath.Join(home, ".codex", "config.toml"), codexModel)
	if err := keyStore(t, home).PutHeader(onboard.HeaderRef("sentry", "X-Api-Key"), "https://sentry.example.com/mcp", "private-value"); err != nil {
		t.Fatal(err)
	}
	backup := restoreID(t, succeeds(t, "adopt "+home+"/docs-site"))
	service := &serviceState{}
	fakeService(t, home, service.ServeHTTP)
	files := func() map[string]string {
		all := map[string]string{"manifest.json": readFile(t, filepath.Join(home, "manifest.json"))}
		for _, dir := range []string{"web-app", "docs-site", "api-server", "mobile-app", "vault", "backups", ".codex"} {
			maps.Copy(all, texts(t, filepath.Join(home, dir)))
		}
		return all
	}
	before := files()
	for _, line := range strings.Split(strings.TrimSpace(`
on '' --repo web-app
on notion --repo ''
off '' --repo web-app
off linear --repo ''
pause ''
resume ''
status --repo ''
login ''
login linear --ssh ''
logout ''
open repos ''
open servers ''
open backups ''
onboard --apply --servers ''
onboard --apply --servers ,
onboard --apply --plan-sha ''
scan ''
scan HOME/mobile-app ''
adopt ''
adopt HOME/mobile-app --slug ''
adopt HOME/mobile-app --vendors ''
adopt HOME/web-app --vendors claude,
adopt HOME/web-app --vendors ,claude
adopt HOME/mobile-app --servers ''
adopt HOME/mobile-app --from-config ''
adopt HOME/mobile-app --plan-sha ''
adopt HOME/mobile-app --confirm ''
add-repo ''
add-repo HOME/mobile-app --slug ''
add-repo HOME/mobile-app --vendors ''
add-repo HOME/web-app --vendors claude,
add-repo HOME/mobile-app --vendors claude,,codex
add-repo HOME/mobile-app --servers ''
add-repo HOME/mobile-app --from-config ''
add-repo HOME/mobile-app --confirm ''
remove-repo ''
trust '' --yes
trust --repo '' --yes
agents '' codex
agents claude ''
agents claude,
agents ,claude
agents claude,,codex
agents claude, ,codex
agents ,
agents claude --repo ''
add '' https://figma.example.com/mcp
add figma ''
add figma https://figma.example.com/mcp --key-header '' --value-stdin
add --key-header '' figma https://figma.example.com/mcp --value-stdin
add figma https://figma.example.com/mcp --state-dir ''
add figma --env '' -- npx
vault set-header '' X-Api-Key --value-stdin
vault set-header sentry '' --value-stdin
vault set-header sentry '' --from-env KEY
vault set-header sentry X-Api-Key --from-env ''
vault set-header sentry X-Api-Key --from-env KEY --confirm ''
vault clear-headers ''
vault clear-headers sentry ''
remove ''
remove sentry --state-dir ''
audit ''
audit --repo ''
verify '' linear
verify web-app ''
backups list --older-than ''
backups delete ''
backups delete BACKUP ''
backups delete BACKUP --older-than ''
restore ''
restore BACKUP --state-dir ''
toggle '' notion on
toggle web-app '' on
toggle web-app notion on --exposure ''
disallow ''
kill '' on
kill '' off
broker status ''
broker login ''
broker login linear --ssh ''
broker logout ''
cache clear ''
cache clear --server ''
cache mode on --tier2 ''
render --repo ''
import-b3 '' --force
migrate-home --manifest ''
`), "\n") {
		args := strings.Fields(strings.NewReplacer("HOME", home, "BACKUP", backup).Replace(line))
		for i, word := range args {
			args[i] = strings.TrimSuffix(word, "''")
		}
		input(t, "another-value\n")
		out, err := captureRun(t, args...)
		var wrong *usageError
		if !errors.As(err, &wrong) || out != "" {
			t.Errorf("%s: got %v, want a usage error and no output:\n%s", line, err, out)
		}
		now := files()
		if !maps.Equal(now, before) || len(service.calls) > 0 {
			t.Errorf("%s: it changed a file, or the service got %q", line, service.calls)
		}
		before, service.calls = now, nil // so that every line answers for itself
	}
}
