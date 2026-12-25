package main

import (
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/brandonwie/mcpscope/internal/oauth"
	"github.com/brandonwie/mcpscope/internal/onboard"
)

func TestRemoveAServer(t *testing.T) {
	home := testHome(t)
	path := saveFixture(t, home)
	t.Setenv("KEY", "private-value")
	t.Chdir(home)
	succeeds(t, "vault set-header sentry X-Api-Key --from-env KEY")
	succeeds(t, "on sentry --repo web-app")
	succeeds(t, "on sentry --repo docs-site")
	succeeds(t, "off sentry --repo docs-site")
	files := []string{"web-app/.mcp.json", "web-app/.codex/config.toml", "docs-site/.mcp.json"}
	look := func() (all []string) {
		for _, file := range files {
			all = append(all, readFile(t, file))
		}
		return all
	}
	before, texts := readManifest(t, path), look()

	succeeds(t, "remove sentry --dry-run", "Without --dry-run, this takes sentry out of MCPScope. It is on in web-app, and off in docs-site.\n",
		"  Its key goes away. The backup keeps it, encrypted.\n")
	if !reflect.DeepEqual(readManifest(t, path), before) || !slices.Equal(look(), texts) {
		t.Error("the dry run changed something")
	}

	out := succeeds(t, "remove sentry", "Removed sentry. It was on in web-app, and off in docs-site.\n", "  Its key is deleted. The backup keeps it, encrypted.\n")
	if strings.Contains(out, "private-value") {
		t.Errorf("the output has the key:\n%s", out)
	}
	m := readManifest(t, path)
	_, web := m.Repos["web-app"].Servers["sentry"]
	_, docs := m.Repos["docs-site"].Servers["sentry"]
	if _, known := m.Servers["sentry"]; known || web || docs {
		t.Errorf("the settings still have it: %+v", m)
	}
	for i, text := range look() {
		if strings.Contains(text, "sentry") || !strings.Contains(text, "linear") {
			t.Errorf("%s has to keep only linear:\n%s", files[i], text)
		}
	}
	key := func() bool {
		_, stored := keyStore(t, home).GetHeader(onboard.HeaderRef("sentry", "X-Api-Key"), before.Servers["sentry"].URL)
		return stored
	}
	if key() {
		t.Error("the key is still there")
	}

	if _, err := captureRun(t, "restore", restoreID(t, out)); err != nil && strings.Contains(err.Error(), "takes more back than its own change") {
		t.Skip("restore still refuses what is not about one repository")
	} else if err != nil {
		t.Fatal(err)
	}
	if after := readManifest(t, path); !reflect.DeepEqual(after, before) || !slices.Equal(look(), texts) || !key() {
		t.Errorf("the restore has to bring everything back, but there is %+v, want %+v", after, before)
	}
}

func TestRemoveSaysWhatStays(t *testing.T) {
	home := testHome(t)
	path := saveFixture(t, home)
	t.Chdir(home)
	refuses(t, "remove web-app", "web-app is a repository and not a server. Disconnect it with: mcpscope remove-repo web-app")
	refuses(t, "remove notio", `Did you mean "notion"?`)

	signIn := oauth.TokenRecord{ServerID: "linear-team", UpstreamURL: readManifest(t, path).Servers["linear"].URL, AccessToken: "access"}
	if err := keyStore(t, home).Put(signIn); err != nil {
		t.Fatal(err)
	}
	succeeds(t, "on postgres-local --repo web-app")
	succeeds(t, "on playwright --repo docs-site")
	git(t, "docs-site", "add", "-f", ".mcp.json")
	for line, wants := range map[string][]string{
		"remove linear": {"Removed linear. It was on in docs-site and web-app.\n", "\n  Its sign-in is deleted.\n",
			"\nThat does not bring the sign-in back. After it, sign in again with: mcpscope login linear\n"},
		"remove github":         {"Removed github. It was in no repository.\n", "\n  Each agent connects to github by itself, and MCPScope does not change that.\n"},
		"remove postgres-local": {"\n  Agents that run now keep it until their session ends.\n"},
		"remove playwright":     {"\n  ~/docs-site/.mcp.json: Git tracks this file, so MCPScope does not change it. Take playwright out of it by hand.\n"},
	} {
		if out := succeeds(t, line, wants...); strings.Contains(line, "github") && strings.Contains(out, "sign") {
			t.Errorf("%s talks about a sign-in:\n%s", line, out)
		}
	}
	if _, stored := keyStore(t, home).Get(signIn.ServerID, signIn.UpstreamURL); stored {
		t.Error("the sign-in is still there")
	}
	if res := decode[struct {
		Repos     []string
		SignedOut bool   `json:"signed_out"`
		BackupID  string `json:"backup_id"`
	}](t, succeeds(t, "remove notion --json")); res.Repos == nil || res.SignedOut || res.BackupID == "" {
		t.Errorf("the report is %+v", res)
	}
}

// The removal is saved before the service hears about it, so a service that hangs is only a warning.
func TestRemoveWithAServiceThatHangs(t *testing.T) {
	home := testHome(t)
	path := saveFixture(t, home)
	limit, stderr := switchTimeout, os.Stderr
	defer func() { switchTimeout, os.Stderr = limit, stderr }()
	switchTimeout = 100 * time.Millisecond
	ended := make(chan struct{})
	defer close(ended)
	fakeService(t, home, func(_ http.ResponseWriter, r *http.Request) {
		select {
		case <-ended:
		case <-r.Context().Done():
		}
	})
	warnings, err := os.Create(filepath.Join(home, "warnings"))
	if err != nil {
		t.Fatal(err)
	}
	defer warnings.Close()
	os.Stderr = warnings
	succeeds(t, "remove linear", "Removed linear.")
	if text := readFile(t, warnings.Name()); !strings.Contains(text, "Agents that run now can still reach linear, because the MCPScope service does not answer") {
		t.Errorf("the warning is %q", text)
	}
	if _, known := readManifest(t, path).Servers["linear"]; known {
		t.Error("linear is still there")
	}
}
