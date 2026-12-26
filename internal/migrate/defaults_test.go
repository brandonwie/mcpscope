package migrate

import (
	"maps"
	"slices"
	"strings"
	"testing"

	"github.com/brandonwie/mcpscope/internal/manifest"
)

func TestDefaultsKeepExistingSwitchesAndSkipIneligibleRepositories(t *testing.T) {
	s := newSandbox(t)
	m := catalog()
	m.Servers["docs"] = manifest.ServerConfig{Transport: "http", URL: "https://example.org/docs", DefaultEnabled: true, Vendors: []string{"claude"}}
	m.Servers["viewer"] = manifest.ServerConfig{Transport: "http", URL: "https://example.org/viewer", AuthTier: "vendor_managed"}
	m.Servers["local"] = manifest.ServerConfig{Transport: "stdio", Command: "sample-local", DefaultEnabled: true, Vendors: []string{"claude"}}
	for _, slug := range []string{"web", "on", "off", "closed", "shadow", "missing"} {
		repo := manifest.RepoConfig{Path: "$HOME/" + slug, Vendors: []string{"claude"}}
		if slug != "missing" {
			s.write(s.at(slug+"/readme"), "example")
		}
		switch slug {
		case "on", "off":
			repo.Servers = map[string]manifest.ServerToggle{"docs": {Enabled: slug == "on"}}
		case "closed":
			repo.Vendors = []string{"codex"}
		case "shadow":
			repo.Vendors = nil
		}
		m.Repos[slug] = repo
	}
	s.save(m)
	m = s.settings()
	if len(m.Repos["web"].Servers) != 0 {
		t.Fatal("loading the settings gave access before checking the files")
	}
	m.ApplyServerDefault("docs")
	inherited := manifest.ServerToggle{Enabled: true, Inherited: true}
	if got := m.Repos["web"].Servers; !maps.Equal(got, map[string]manifest.ServerToggle{"docs": inherited}) {
		t.Fatalf("after changing one server: %+v", got)
	}
	m.ApplyDefaults()
	s.save(m)
	m = s.settings()
	if got := m.Repos["web"].Servers; !maps.Equal(got, map[string]manifest.ServerToggle{"docs": inherited, "local": inherited}) {
		t.Errorf("after saving both defaults: %+v", got)
	}
	for _, slug := range []string{"missing", "shadow", "closed"} {
		if got := m.Repos[slug].Servers; len(got) != 0 {
			t.Errorf("%s inherited %+v", slug, got)
		}
	}
	for name, srv := range m.Servers {
		srv.DefaultEnabled = name == "viewer" // even a hand-edited setting cannot grant agent-managed HTTP
		m.Servers[name] = srv
	}
	m.ApplyDefaults()
	if got := m.Repos["web"].Servers; len(got) != 0 {
		t.Errorf("unexpected grants after turning defaults off: %+v", got)
	}
	for _, slug := range []string{"on", "off"} {
		want := map[string]manifest.ServerToggle{"docs": {Enabled: slug == "on"}}
		if got := m.Repos[slug].Servers; !maps.Equal(got, want) {
			t.Errorf("%s lost its switch: %+v", slug, got)
		}
	}
}

func TestConnectPreviewsDefaultsAndRespectsAllowedAgents(t *testing.T) {
	s := newSandbox(t)
	m := catalog()
	m.Servers["docs"] = manifest.ServerConfig{Transport: "http", URL: "https://example.org/docs", DefaultEnabled: true, Vendors: []string{"claude"}}
	s.save(m)
	web := s.newRepo("web")
	claude := func(o *AdoptOptions) { o.Vendors = []string{"claude"} }
	for _, rep := range []*AdoptReport{s.connect(web, claude, dryRun), s.connect(web, claude)} {
		if !slices.Equal(rep.AdoptedServers, []string{"docs"}) || !slices.Equal(rep.ServersOn, []string{"docs"}) {
			t.Errorf("%s: adopted %v, enabled %v", rep.Mode, rep.AdoptedServers, rep.ServersOn)
		}
	}
	if !strings.Contains(s.read(s.at("web/.mcp.json")), "/mcp/r/web/s/docs") {
		t.Fatal("the inherited server did not reach Claude")
	}
	_, _, err := s.setAgents("web", "codex")
	s.must(err)
	m = s.settings()
	if len(m.Repos["web"].Servers) != 0 || m.Servers["docs"].AllowsVendor("codex") || strings.Contains(s.read(s.at("web/.codex/config.toml")), "/s/docs") {
		t.Fatal("changing agents opened an inherited server to a closed agent")
	}
	_, _, err = s.setAgents("web", "claude")
	s.must(err)
	if got := s.settings().Repos["web"].Servers["docs"]; !got.Inherited || !got.Enabled {
		t.Errorf("Claude did not get the default again: %+v", got)
	}
	s.connect(web, claude, with("docs"))
	if got := s.settings().Repos["web"].Servers["docs"]; got.Inherited || !got.Enabled {
		t.Errorf("a manual choice did not override the default: %+v", got)
	}
}

func TestWorktreeCopiesDefaultsAndExplicitOffSeparately(t *testing.T) {
	s := newSandbox(t)
	web := s.newRepo("web")
	fix := s.worktree(web, "fix")
	m := catalog()
	for _, name := range []string{"docs", "tools"} {
		m.Servers[name] = manifest.ServerConfig{Transport: "http", URL: "https://example.org/" + name, DefaultEnabled: true}
	}
	m.Repos["web"] = manifest.RepoConfig{Path: "$HOME/web", Vendors: []string{"claude"}, Servers: map[string]manifest.ServerToggle{"tools": {}}}
	m.ApplyDefaults()
	s.save(m)
	s.update()
	rep := s.connect(fix, func(o *AdoptOptions) { o.Confirm = []string{"worktree"} })
	got := s.settings().Repos[rep.Slug].Servers
	if !maps.Equal(got, m.Repos["web"].Servers) || !slices.Equal(rep.ServersOn, []string{"docs"}) {
		t.Errorf("worktree changed the owner's choices: %+v, enabled %v", got, rep.ServersOn)
	}
}

func TestAdoptKeepsDisabledServerOverComputerDefault(t *testing.T) {
	for _, tc := range []struct {
		name      string
		agents    []string
		claudeOn  bool
		requested bool
		wantOn    bool
	}{
		{"disabled in the only agent", []string{"codex"}, false, false, false},
		{"another agent is not selected", []string{"codex"}, true, false, false},
		{"another selected agent uses it", []string{"codex", "claude"}, true, false, true},
		{"explicitly requested", []string{"codex"}, false, true, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := newSandbox(t)
			m := catalog()
			m.Servers["docs"] = manifest.ServerConfig{Transport: "http", URL: "https://example.org/docs", DefaultEnabled: true}
			s.save(m)
			root := s.newRepo("web")
			s.write(s.at("web/.codex/config.toml"), "[mcp_servers.docs]\nurl = \"https://example.org/docs\"\nenabled = false\n")
			if tc.claudeOn {
				s.write(s.at("web/.mcp.json"), `{"mcpServers":{"docs":{"type":"http","url":"https://example.org/docs"}}}`)
			}
			choose := func(o *AdoptOptions) {
				o.Vendors = tc.agents
				if tc.requested {
					o.Servers = []string{"docs"}
				}
			}
			for _, rep := range []*AdoptReport{s.connect(root, choose, takeover, dryRun), s.connect(root, choose, takeover)} {
				if slices.Contains(rep.ServersOn, "docs") != tc.wantOn {
					t.Errorf("%s: unexpected enabled servers %v", rep.Mode, rep.ServersOn)
				}
				if strings.Contains(strings.Join(rep.Notes, "\n"), "docs stays off") == tc.wantOn {
					t.Errorf("%s: notes do not explain the switch correctly: %v", rep.Mode, rep.Notes)
				}
			}
			got, ok := s.settings().Repos["web"].Servers["docs"]
			if !ok || got.Inherited || got.Enabled != tc.wantOn {
				t.Errorf("expected explicit switch %t, got %+v (present %t)", tc.wantOn, got, ok)
			}
		})
	}
}

func TestRestoringARepositoryRespectsDefaultsTurnedOffSinceDisconnect(t *testing.T) {
	s := newSandbox(t)
	m := catalog()
	m.Servers["docs"] = manifest.ServerConfig{Transport: "http", URL: "https://example.org/docs", DefaultEnabled: true}
	s.save(m)
	s.connect(s.newRepo("web"), func(o *AdoptOptions) { o.Vendors = []string{"claude"} })
	id := s.disconnect("web", true).BackupID
	m = s.settings()
	srv := m.Servers["docs"]
	srv.DefaultEnabled = false
	m.Servers["docs"] = srv
	s.save(m)
	s.restore(id)
	if repo, ok := s.settings().Repos["web"]; !ok || len(repo.Servers) > 0 || strings.Contains(s.read(s.at("web/.mcp.json")), "/s/docs") {
		t.Fatalf("restore brought back an outdated grant: %+v", repo)
	}
}
