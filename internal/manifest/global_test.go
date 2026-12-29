package manifest

import (
	"slices"
	"strings"
	"testing"
)

func TestGlobalOnlyCoversTheReviewedAccount(t *testing.T) {
	account := ServerConfig{Transport: "http", URL: "https://example.com/team/files", Account: "design"}
	m := &Manifest{Servers: map[string]ServerConfig{"files": account}}
	for _, test := range []struct {
		name   string
		change func(*ServerConfig)
		match  bool
	}{
		{"same account", func(s *ServerConfig) { s.URL += "/" }, true},
		{"other account", func(s *ServerConfig) { s.Account = "docs" }, false},
		{"other endpoint", func(s *ServerConfig) { s.URL += "/archive" }, false},
		{"different escaped path", func(s *ServerConfig) { s.URL = "https://example.com/team%2Ffiles" }, false},
		{"other sign-in", func(s *ServerConfig) { s.AuthTier = "vendor_managed" }, false},
		{"different header", func(s *ServerConfig) { s.Headers = map[string]string{"X-Team": "other"} }, false},
	} {
		t.Run(test.name, func(t *testing.T) {
			other := account
			test.change(&other)
			m.Servers["other"] = other
			if m.sameGlobal("files", "other") != test.match || m.sameGlobal("other", "files") != test.match {
				t.Fatal("wrong account comparison")
			}
		})
	}
	account.Account = ""
	m.Servers["files"], m.Servers["other"] = account, account
	if m.sameGlobal("files", "other") {
		t.Fatal("two accounts with no explicit identity must remain separate")
	}
}

func TestGlobalValidatesTheSavedSelection(t *testing.T) {
	cmd := ServerConfig{Transport: "stdio", Command: "demo-clock", Vendors: []string{"codex"}}
	m := &Manifest{SchemaVersion: 1, Broker: DefaultBroker(), Servers: map[string]ServerConfig{
		"clock": cmd, "duplicate": cmd,
		"project": {Transport: "stdio", Command: "demo-clock", StdioMode: "direct"},
	}}
	for _, c := range []struct {
		name   string
		agents []string
		want   string
	}{
		{"missing", []string{"codex"}, "unknown server"},
		{"clock", nil, "choose at least one agent"},
		{"clock", []string{"claude"}, "unsupported agent"},
		{"project", []string{"codex"}, "shim"},
	} {
		if _, err := m.WithGlobal(c.name, true, c.agents); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Fatalf("%s %v: got %v, want %q", c.name, c.agents, err, c.want)
		}
	}
	active, err := m.WithGlobal("clock", true, []string{"codex", "codex"})
	if err != nil {
		t.Fatal(err)
	}
	if !m.Global.IsZero() || m.SchemaVersion != 1 || !slices.Equal(active.Global.Servers["clock"].Agents, []string{"codex"}) {
		t.Fatal("the preview changed its input or duplicated an agent")
	}
	if _, err := active.WithGlobal("duplicate", true, []string{"codex"}); err == nil || !strings.Contains(err.Error(), "Make only one Global") {
		t.Fatalf("alias was selectable twice: %v", err)
	}
	repo := RepoConfig{Vendors: []string{"claude", "codex"}}
	if active.CoveredBy(repo, "duplicate") != "clock" || active.GlobalFor("duplicate", "claude") != "" {
		t.Fatal("a restricted agent changed coverage of the allowed one")
	}
	active.SchemaVersion = 1
	active.Global.Servers["orphan"] = active.Global.Servers["clock"]
	if err := active.Validate(); err == nil || !strings.Contains(err.Error(), "schema_version 2") || !strings.Contains(err.Error(), "unknown server") {
		t.Fatalf("an orphaned Global selection must not load in version 1: %v", err)
	}
}
