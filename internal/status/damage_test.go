package status

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/brandonwie/mcpscope/internal/manifest"
)

// The app needs a whole document, also when a person made a mistake in the settings file.
func TestDamagedSettings(t *testing.T) {
	good := &manifest.Manifest{
		Servers: map[string]manifest.ServerConfig{"linear": {Transport: "http", URL: "https://mcp.example.com/linear"}},
		Repos:   map[string]manifest.RepoConfig{"web-app": {Path: "$HOME", Vendors: []string{"claude"}, Servers: map[string]manifest.ServerToggle{"linear": {Enabled: true}}}},
	}
	for name, tc := range map[string]struct {
		file string
		mode os.FileMode
		want string
	}{
		"no JSON":       {"{\n  \"servers\": {\n    \"linear\": }\n}\n", 0o600, "MCPScope's settings file ~/manifest.json is damaged in line 3: invalid character '}' looking for beginning of value"},
		"half a file":   {"{\n  \"servers\": {\n", 0o600, "MCPScope's settings file ~/manifest.json is damaged in line 2: unexpected end of JSON input"},
		"empty":         {"", 0o600, "MCPScope's settings file ~/manifest.json is damaged: unexpected end of JSON input"},
		"a list":        {"[]", 0o600, "MCPScope's settings file ~/manifest.json is damaged in line 1: the file has a value of the wrong kind (array)"},
		"a wrong kind":  {"{\n  \"schema_version\": \"one\"\n}\n", 0o600, "MCPScope's settings file ~/manifest.json is damaged in line 2: schema_version has a value of the wrong kind (string)"},
		"a wrong value": {`{"schema_version": 0}`, 0o600, "MCPScope's settings file ~/manifest.json is damaged: schema_version must be 1, got 0"},
		"not for us":    {"{}", 0, "MCPScope is not allowed to read its settings file ~/manifest.json"},
		"the key of a header": {`{"schema_version": 1, "servers": {"figma": {"transport": "http", "url": "https://mcp.example.com/figma"},
			"linear": {"transport": "http", "url": "https://mcp.example.com/linear", "headers": {"X-Api-Key": "hunter2hunter2"}}}}`, 0o600,
			"MCPScope's settings file ~/manifest.json holds a key or a password in plain text (server linear). Take the header out of the file (and auth_tier, if it is there), " +
				"and then save the key with: mcpscope vault set-header linear X-Api-Key --value-stdin"},
		"a key in a command": {`{"schema_version": 1, "servers": {"notion": {"transport": "stdio", "command": "npx", "args": ["mcp-remote", "--header", "Authorization: Bearer hunter2hunter2"]}}}`, 0o600,
			"MCPScope's settings file ~/manifest.json holds a key or a password in plain text (server notion). Write ${NAME} in its place, and set that variable where your agents start"},
		"a key that only its name shows": {`{"schema_version": 1, "servers": {"github": {"transport": "stdio", "command": "npx", "env": {"GITHUB_TOKEN": "hunter2hunter2"}}}}`, 0o600,
			"MCPScope's settings file ~/manifest.json holds a key or a password in plain text (server github). Write ${NAME} in its place, and set that variable where your agents start"},
		"a password in an address": {`{"schema_version": 1, "servers": {"sentry": {"transport": "http", "url": "https://app:hunter2hunter2@mcp.example.com/sentry"}}}`, 0o600,
			"MCPScope's settings file ~/manifest.json holds a key or a password in plain text (server sentry)"},
		"a key of no server": {"{\n  \"schema_version\": 1,\n  \"password\": \"hunter2hunter2\"\n}\n", 0o600,
			"MCPScope's settings file ~/manifest.json holds a key or a password in plain text in line 3"},
	} {
		t.Run(name, func(t *testing.T) {
			if tc.mode == 0 && os.Getuid() == 0 {
				t.Skip("root may read every file")
			}
			home, path := fixture(t, good)
			startDaemon(t, home, path)
			if s := collect(t, path); len(s.Repos) != 1 || len(s.Catalog) != 1 {
				t.Fatalf("before the damage: %+v", s)
			}
			if err := os.WriteFile(path, []byte(tc.file), 0o600); err != nil {
				t.Fatal(err)
			}
			if err := os.Chmod(path, tc.mode); err != nil {
				t.Fatal(err)
			}
			s, err := Collect(context.Background(), path)
			if err == nil || err.Error() != tc.want+". Find out more with: mcpscope doctor" {
				t.Fatalf("got  %v\nwant %s", err, tc.want)
			}
			if got := codes(s.Attention); got != "settings_damaged " || s.Attention[0].Severity != Critical || s.Attention[0].Command != "mcpscope doctor" ||
				!strings.HasPrefix(s.Attention[0].Detail, tc.want+". ") {
				t.Errorf("attention %+v", s.Attention)
			}
			// The service goes on with the last good settings.
			if !s.BrokerReachable || s.DaemonVersion == "" || s.Revision == 0 || s.ManifestPath != path {
				t.Errorf("the snapshot is not whole: %+v", s)
			}
			raw, err := json.Marshal(s)
			if err != nil || !strings.Contains(string(raw), `"catalog":[]`) || !strings.Contains(string(raw), `"repos":[]`) || strings.Contains(string(raw), "null") || strings.Contains(string(raw), "hunter2") {
				t.Errorf("a list is null, or a key is there (%v): %s", err, raw)
			}
		})
	}
}

// Somebody went back from a newer version. Nothing is wrong in the file, so no text may lead to a
// repair or a new start, which would lose the settings.
func TestSettingsOfANewerVersion(t *testing.T) {
	_, path := fixture(t, &manifest.Manifest{})
	if err := os.WriteFile(path, []byte(`{"schema_version": 99, "servers": ["another", "form"], "global": {}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	s, err := Collect(context.Background(), path)
	if err == nil || err.Error() != "MCPScope's settings file ~/manifest.json is from a newer MCPScope. Open the newer one again, or update this one" {
		t.Fatal(err)
	}
	if codes(s.Attention) != "settings_newer " || s.Attention[0].Command != "" || s.Attention[0].Action != "" {
		t.Errorf("attention %+v", s.Attention)
	}
}

// With the folders of an older version the service does not start, so starting it is no advice.
func TestOldFolders(t *testing.T) {
	home, path := fixture(t, &manifest.Manifest{Repos: map[string]manifest.RepoConfig{"web-app": {Path: "$HOME"}}})
	old := manifest.LegacyManifestPath()
	if err := os.MkdirAll(filepath.Dir(old), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(path, old); err != nil {
		t.Fatal(err)
	}
	if s := collect(t, path); codes(s.Attention) != "old_data " || s.Attention[0].Action != "move_data" || !s.HasLegacyHome || len(s.Repos) != 1 {
		t.Errorf("got %+v in %+v", s.Attention, s)
	}
	if err := os.WriteFile(old, []byte("{"), 0o600); err != nil {
		t.Fatal(err)
	}
	s, err := Collect(context.Background(), path)
	if err == nil || codes(s.Attention) != "settings_damaged " || !strings.Contains(err.Error(), "~/.config/mcpscope/manifest.json is damaged") {
		t.Errorf("damaged settings of an older version: %v %+v", err, s)
	}
	if err := os.RemoveAll(filepath.Join(home, ".config")); err != nil {
		t.Fatal(err)
	}
	if s, err := Collect(context.Background(), path); err == nil || s != nil {
		t.Errorf("without any settings there is nothing to show: %+v", s)
	}
}
