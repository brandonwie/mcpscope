package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/brandonwie/mcpscope/internal/manifest"
	"github.com/brandonwie/mcpscope/internal/status"
)

// No test of this package asks the systemd of the computer that it runs on.
func init() { status.SystemdFolder = "/no-systemd-in-tests" }

func emptyHome(t *testing.T) string {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("MCPSCOPE_HOME", filepath.Join(home, "state"))
	t.Setenv("MCPSCOPE_STATE_DIR", filepath.Join(home, "state"))
	t.Setenv("MCPSCOPE_MANIFEST", filepath.Join(home, "state", "manifest.json"))
	return home
}

func TestStatusBeforeSetup(t *testing.T) {
	home := emptyHome(t)
	const want = "there is no manifest at ~/state/manifest.json. Create one with: mcpscope init"
	for _, args := range [][]string{{"status"}, {"status", "--json"}, {"status", "--repo", "web-app"}} {
		if out, err := captureRun(t, args...); err == nil || err.Error() != want || out != "" {
			t.Errorf("%v: got %v\n%s", args, err, out)
		}
	}
	// init creates only the default manifest, so it does not help after a typing mistake.
	if _, err := captureRun(t, "status", "--manifest", filepath.Join(home, "manifst.json")); err == nil || err.Error() != "there is no manifest at ~/manifst.json" {
		t.Errorf("another manifest: got %v", err)
	}
}

func TestStatusWithDamagedSettings(t *testing.T) {
	home := emptyHome(t)
	path := filepath.Join(home, "state", "manifest.json")
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("{\n  \"servers\": oops\n}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	const want = "MCPScope's settings file ~/state/manifest.json is damaged in line 2: invalid character 'o' looking for beginning of value. Find out more with: mcpscope doctor"
	for _, args := range [][]string{{"status"}, {"status", "--repo", "web-app"}} {
		if out, err := captureRun(t, args...); err == nil || err.Error() != want || exitCode(err) != 1 || out != "" {
			t.Errorf("%v: got %v\n%s", args, err, out)
		}
	}
	for _, args := range [][]string{{"status", "--json"}, {"status", "--json", "--repo", "web-app"}} {
		out, err := captureRun(t, args...)
		var doc struct {
			Attention      []status.Attention
			Catalog, Repos []any
		}
		if err == nil || exitCode(err) != 1 || json.Unmarshal([]byte(out), &doc) != nil || doc.Catalog == nil || doc.Repos == nil ||
			len(doc.Attention) != 1 || doc.Attention[0].Code != "settings_damaged" || doc.Attention[0].Command != "mcpscope doctor" {
			t.Errorf("%v: got %v\n%s", args, err, out)
		}
	}
}

func TestStatusOfOneRepo(t *testing.T) {
	home := emptyHome(t)
	m := &manifest.Manifest{
		SchemaVersion: manifest.SchemaVersion, Broker: manifest.DefaultBroker(),
		Servers: map[string]manifest.ServerConfig{"linear": {Transport: "http", URL: "https://mcp.example.com/linear"}},
		Repos:   map[string]manifest.RepoConfig{},
	}
	for _, slug := range []string{"api-server", "web-app"} {
		if err := os.MkdirAll(filepath.Join(home, slug, "src"), 0o755); err != nil {
			t.Fatal(err)
		}
		m.Repos[slug] = manifest.RepoConfig{Path: "$HOME/" + slug, Vendors: []string{"claude"}, Servers: map[string]manifest.ServerToggle{"linear": {Enabled: true}}}
	}
	if err := manifest.Save(manifest.DefaultManifestPath(), m); err != nil {
		t.Fatal(err)
	}
	t.Chdir(filepath.Join(home, "web-app", "src"))

	slugs := func(args ...string) string {
		t.Helper()
		out, err := captureRun(t, append([]string{"status", "--json"}, args...)...)
		var s status.Snapshot
		if err != nil || json.Unmarshal([]byte(out), &s) != nil {
			t.Fatalf("status %v: %v\n%s", args, err, out)
		}
		var got []string
		for _, r := range s.Repos {
			got = append(got, r.Slug)
		}
		return strings.Join(got, " ")
	}
	for _, tc := range []struct {
		name string
		args []string
		want string
	}{
		{"without --repo", nil, "api-server web-app"},
		{"by name", []string{"--repo", "api-server"}, "api-server"},
		{"by path", []string{"--repo", filepath.Join(home, "api-server", "src")}, "api-server"},
		{"by the current folder", []string{"--repo", "."}, "web-app"},
	} {
		if got := slugs(tc.args...); got != tc.want {
			t.Errorf("%s: got %q, want %q", tc.name, got, tc.want)
		}
	}
	if _, err := captureRun(t, "status", "--repo", "docs-site"); err == nil || !strings.Contains(err.Error(), "api-server, web-app") {
		t.Errorf("an unknown repo must name the known ones: %v", err)
	}

	start := "mcpscope service install"
	if runtime.GOOS != "darwin" {
		start = "mcpscope serve"
	}
	out, err := captureRun(t, "status", "--repo", "web-app")
	if err != nil || !strings.HasPrefix(out, "MCPScope is not working.\n") || !strings.Contains(out, start) ||
		!strings.Contains(out, "\nweb-app  ~/web-app  Claude Code\n  on  linear  remote\n") || strings.Contains(out, "api-server") {
		t.Errorf("text of one repo without a service (%v):\n%s", err, out)
	}
}
