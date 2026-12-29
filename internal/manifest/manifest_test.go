package manifest

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestValidateRejectsSecretsAndHardcodedPathsAndNonLoopbackHTTP(t *testing.T) {
	t.Run("rejects inline secrets on Load", func(t *testing.T) {
		dir := t.TempDir()
		cases := []struct {
			name   string
			secret string
		}{
			{"slack", "xoxb-1234567890-abcdef123456"},
			{"github", "ghp_1234567890abcdefghij1234567890"},
			{"stripe_or_openai", "sk-live-1234567890abcdef"},
			{"bearer", "Bearer eyJhbGciOiJIUzI1NiIsInR5cCI6IkpXVCJ9"},
		}
		for _, tc := range cases {
			p := filepath.Join(dir, tc.name+".json")
			raw := `{"schema_version":1,"broker":{"base_url":"http://127.0.0.1:8080"},"servers":{"s":{"transport":"stdio","command":"echo","args":["` + tc.secret + `"]}},"repos":{}}`
			if err := os.WriteFile(p, []byte(raw), 0o600); err != nil {
				t.Fatal(err)
			}
			if _, err := Load(p); err == nil {
				t.Errorf("%s: expected Load to reject secret, got nil", tc.name)
			}
		}
	})

	t.Run("rejects hardcoded /Users paths", func(t *testing.T) {
		m := &Manifest{
			SchemaVersion: SchemaVersion,
			Broker:        DefaultBroker(),
			Servers: map[string]ServerConfig{
				"local": {
					Transport: "stdio",
					Command:   "/Users/alice/bin/my-mcp",
				},
			},
			Repos: map[string]RepoConfig{
				"app": {
					Path:    "/Users/alice/dev/app",
					Vendors: []string{"claude"},
					Servers: map[string]ServerToggle{"local": {Enabled: true}},
				},
			},
		}
		err := m.Validate()
		if err == nil {
			t.Fatal("expected hardcoded /Users path validation failure")
		}
		if !strings.Contains(err.Error(), "servers.local.command") || !strings.Contains(err.Error(), "repos.app.path") {
			t.Fatalf("unexpected error: %v", err)
		}
	})

	t.Run("rejects non-loopback http and embedded creds", func(t *testing.T) {
		if err := ValidateURL("http://example.com/mcp", false); err == nil {
			t.Error("expected non-loopback plaintext http to fail")
		}
		if err := ValidateURL("https://user:pass@mcp.notion.com/mcp", false); err == nil {
			t.Error("expected embedded URL creds to fail")
		}
		if err := ValidateURL("https://example.com", true); err == nil {
			t.Error("expected non-loopback broker URL to fail")
		}
		if err := ValidateURL("http://127.0.0.1:8080", true); err != nil {
			t.Errorf("expected loopback broker URL to succeed, got %v", err)
		}
		if err := ValidateURL("https://mcp.notion.com/mcp", false); err != nil {
			t.Errorf("expected https remote URL to succeed, got %v", err)
		}
	})
}

func TestSaveLoadRoundTripAndAtomicPermissions(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "sub", "manifest.json")
	orig := &Manifest{
		SchemaVersion: SchemaVersion,
		Broker:        DefaultBroker(),
		Servers: map[string]ServerConfig{
			"notion": {
				Transport: "http",
				URL:       "https://mcp.notion.com/mcp",
				BrokerID:  "notion",
				AuthTier:  "broker",
			},
		},
		Repos: map[string]RepoConfig{
			"demo": {
				Path:    "$HOME/dev/demo",
				Vendors: []string{"claude", "codex", "agy"},
				Servers: map[string]ServerToggle{"notion": {Enabled: true}},
			},
		},
	}

	if err := Save(path, orig); err != nil {
		t.Fatalf("Save failed: %v", err)
	}
	fi, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if fi.Mode().Perm() != 0o600 {
		t.Errorf("expected 0600 permissions, got %o", fi.Mode().Perm())
	}

	loaded, err := Load(path)
	if err != nil {
		t.Fatalf("Load failed: %v", err)
	}
	if loaded.BrokerEndpointURL("notion", loaded.Servers["notion"]) != "http://127.0.0.1:8787/mcp/s/notion" {
		t.Fatalf("unexpected broker endpoint URL: %s", loaded.BrokerEndpointURL("notion", loaded.Servers["notion"]))
	}
}

func TestSecretRefsAllowedWhileRealCredentialsRejectedAndContractHomeSafe(t *testing.T) {
	// Safe secret-store reference URIs must pass CheckNoSecrets & RedactText cleanly.
	safeCases := []string{
		`{"args":["--dsn","secret:/acme-prod/readonly"]}`,
		`{"env":{"DB_PASS":"op://work/postgres/password"}}`,
		`{"env":{"API_KEY":"${MY_API_KEY}"}}`,
		`{"args":["--key","vault://kv/prod/token"]}`,
	}
	for _, tc := range safeCases {
		if err := CheckNoSecrets(tc); err != nil {
			t.Errorf("expected safe secret ref to pass, got %v for %s", err, tc)
		}
		if !HasSecretRefs(tc) {
			t.Errorf("expected HasSecretRefs=true for %s", tc)
		}
		if _, found := RedactText(tc); found {
			t.Errorf("expected RedactText not to flag safe ref %s", tc)
		}
	}
	uriTpl := `{"args":["--uri-template","postgresql://app:{password}@127.0.0.1:25432/app"]}`
	if err := CheckNoSecrets(uriTpl); err != nil {
		t.Errorf("expected safe URI template placeholder to pass, got %v", err)
	}
	if _, found := RedactText(uriTpl); found {
		t.Errorf("expected RedactText not to flag URI template placeholder")
	}

	// Real inline credentials MUST be rejected (including quoted JSON keys and URL userinfo).
	badCases := []string{
		`{"env":{"API_KEY":"opaque1234567890"}}`,
		`{"args":["postgres://admin:rawpass@db.internal:5432/app"]}`,
		`{"args":["secret:/acme-prod/xoxb-1234567890-abcdef123456"]}`,
		`{"args":["secret:/acme-prod/../../etc/passwd"]}`,
		`password = supersecret`,
	}
	for _, tc := range badCases {
		if err := CheckNoSecrets(tc); err == nil {
			t.Errorf("expected CheckNoSecrets to reject %s", tc)
		}
	}

	// ContractHome must never mangle URLs or secret-store URIs.
	for _, s := range []string{"https://mcp.notion.com/mcp", "postgresql://host/db", "secret:/acme-prod/db", "secret://vault/x"} {
		if got := ContractHome(s); got != s {
			t.Errorf("ContractHome(%q) = %q, want unchanged", s, got)
		}
	}
}

// The name of a folder can look like the name of a key, such as my-secret. MCPScope took what it knows about the
// repository for that key. So nobody could connect it, and a config file with such a server counted as a leak.
func TestNamesThatLookLikeTheNameOfAKey(t *testing.T) {
	for _, name := range []string{"my-secret", "aws-secret", "api-key", "api_key", "authorization", "auth-token", "password", "private-key", "secrets", "my-token", "basic-auth"} {
		path := filepath.Join(t.TempDir(), "manifest.json")
		m := &Manifest{SchemaVersion: SchemaVersion, Broker: DefaultBroker(),
			Servers: map[string]ServerConfig{name: {Transport: "stdio", Command: "npx", Args: []string{"-y", name}, AuthTier: "none"}},
			Repos:   map[string]RepoConfig{name: {Path: "$HOME/dev/" + name, Vendors: []string{"claude"}, Servers: map[string]ServerToggle{name: {Enabled: true}}}},
		}
		if err := Save(path, m); err != nil {
			t.Errorf("%s: %v", name, err)
		} else if m, err := Load(path); err != nil || m.Repos[name].Path != "$HOME/dev/"+name {
			t.Errorf("%s: %+v, %v", name, m, err)
		}
		// The older versions take each match for a key, and then their service does not even start.
		if text, _ := os.ReadFile(path); kvSecretRe.Match(text) {
			t.Errorf("%s: version 0.3 refuses %s", name, text)
		}
		for _, text := range []string{
			`{"mcpServers": {"` + name + `": {"command": "npx", "args": ["-y", "mcp"]}}}`,
			`{"mcpServers":{"` + name + `":{"args":["-y","mcp"],"env":{"MODE":"fast"},"command":"npx"}}}`,
			`{"mcp": {"servers": {"` + name + `": {"type": "remote", "headers": {"X-Team": "web"}, "url": "https://example.com/mcp"}}}}`,
			"{\n  \"mcpServers\": {\n    \"" + name + "\": {\n      \"serverUrl\": \"https://example.com/mcp\"\n    }\n  }\n}\n",
		} {
			if shown, found := RedactText(text); found {
				t.Errorf("no key is in it, and people see %s", shown)
			}
		}
	}

	// A value is a key as before, wherever it stands.
	const key = "abcdefgh1234"
	for _, text := range []string{`{"my-secret": "` + key + `"}`, `{"password": ["` + key + `"]}`, `{"api-key": "{` + key + `"}`, "password={" + key + "}"} {
		if CheckNoSecrets(text) == nil {
			t.Errorf("accepted %s", text)
		}
	}
	for text, want := range map[string]string{
		`{"my-secret": {"command": "npx", "env": {"API_KEY": "` + key + `"}}}`: `{"my-secret": {"command": "npx", "env": {"API_KEY": "[REDACTED]"}}}`,
		`{"my-secret": {"url": "x", "tokens": {"url": "` + key + `"}}}`:        `{"my-secret": {"url": "x", "tokens": {"url": "[REDACTED]"}}}`,
		`{"secrets": {"github": "` + key + `", "ports": {"url": "x"}}}`:        `{"secrets": {"github": "[REDACTED]", "ports": {"url": "[REDACTED]"}}}`,
		`{"my-secret": {"value": "` + key + `"}}`:                              `{"my-secret": {"value": "[REDACTED]"}}`,
		// The address of a key makes no server of it.
		`{"refresh_token": {"value": "` + key + `", "url": "https://example.com/refresh"}}`: `{"refresh_token": {"value": "[REDACTED]", "url": "[REDACTED]"}}`,
		`{"secret": {"command": "op", "args": ["read"], "value": "` + key + `"}}`:           `{"secret": {"command": "[REDACTED]", "args": ["[REDACTED]"], "value": "[REDACTED]"}}`,
	} {
		if shown, _ := RedactText(text); shown != want {
			t.Errorf("got  %s\nwant %s", shown, want)
		}
	}
}

func TestImportB3Fixture(t *testing.T) {
	dir := t.TempDir()
	src := filepath.Join(dir, "repo-capability-manifest.json")
	fixture := `{
  "servers": {
    "notion": {
      "transport": "http",
      "url": "https://mcp.notion.com/mcp",
      "access_contract": "read_write"
    },
    "slack": {
      "transport": "http",
      "url": "https://mcp.slack.com/mcp",
      "oauth": { "clientId": "1601185624273.8899143856786", "callbackPort": 3118 }
    },
    "chrome-devtools": {
      "transport": "stdio",
      "command": "npx",
      "args": ["-y", "chrome-devtools-mcp@latest"],
      "startup_timeout_sec": 30
    }
  },
  "server_sets": {
    "work-core": { "servers": ["notion", "slack"] }
  },
  "repos": {
    "work-app": {
      "path": "$HOME/dev/work/app",
      "mount": "local_stub",
      "mcp": {
        "server_sets": ["work-core"],
        "servers": { "chrome-devtools": { "enabled": true } },
        "vendors": {
          "claude": { "mode": "per_repo" },
          "codex": { "mode": "per_repo" },
          "agy": { "mode": "per_repo" }
        }
      }
    }
  }
}`
	if err := os.WriteFile(src, []byte(fixture), 0o600); err != nil {
		t.Fatal(err)
	}
	m, err := ImportB3(src)
	if err != nil {
		t.Fatalf("ImportB3 failed: %v", err)
	}
	if m.Servers["notion"].AuthTier != "broker" {
		t.Errorf("expected notion auth_tier=broker, got %q", m.Servers["notion"].AuthTier)
	}
	if m.Servers["slack"].AuthTier != "broker" || m.Servers["slack"].OAuth == nil || m.Servers["slack"].OAuth.ClientID != "1601185624273.8899143856786" || m.Servers["slack"].OAuth.CallbackPort != 3118 {
		t.Errorf("expected slack imported with static PKCE oauth broker config, got %+v", m.Servers["slack"])
	}
	if m.Servers["chrome-devtools"].AuthTier != "none" {
		t.Errorf("expected chrome-devtools auth_tier=none, got %q", m.Servers["chrome-devtools"].AuthTier)
	}
	repo := m.Repos["work-app"]
	if len(repo.Vendors) != 3 || !repo.Servers["notion"].Enabled || !repo.Servers["chrome-devtools"].Enabled {
		t.Fatalf("unexpected imported repo: %+v", repo)
	}
}
func TestHomeOverridesAndLegacyManifest(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	for _, env := range []string{"MCPSCOPE_HOME", "MCPSCOPE_MANIFEST", "MCPSCOPE_STATE_DIR"} {
		t.Setenv(env, "")
	}
	root := filepath.Join(home, ".mcpscope")
	if DefaultHomeDir() != root || DefaultManifestPath() != filepath.Join(root, "manifest.json") || DefaultStateDir() != root || SocketPath(root) != filepath.Join(root, "run", "mcpscope.sock") {
		t.Fatal("incorrect defaults")
	}
	t.Setenv("MCPSCOPE_HOME", home)
	if DefaultStateDir() != home || DefaultManifestPath() != filepath.Join(home, "manifest.json") {
		t.Fatal("home override ignored")
	}
	t.Setenv("MCPSCOPE_STATE_DIR", root)
	path := filepath.Join(home, "override.json")
	t.Setenv("MCPSCOPE_MANIFEST", path)
	if DefaultStateDir() != root || DefaultManifestPath() != path {
		t.Fatal("specific overrides ignored")
	}
	if err := os.WriteFile(path, []byte(`{"schema_version":1,"default_mount":"obsolete","repos":{"demo":{"path":"$HOME/project","mount":"old","vendors":["claude"]}}}`), 0600); err != nil {
		t.Fatal(err)
	}
	m, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := Save(path, m); err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(path)
	if err != nil || strings.Contains(string(b), "mount") {
		t.Fatal("deprecated fields saved", err)
	}
}

func TestLegacyHomePendingRespectsExplicitManifestOverride(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("MCPSCOPE_HOME", "")
	t.Setenv("MCPSCOPE_MANIFEST", "")
	legacyMan := LegacyManifestPath()
	if err := os.MkdirAll(filepath.Dir(legacyMan), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(legacyMan, []byte(`{"schema_version":1}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if !LegacyHomePending(DefaultManifestPath()) {
		t.Fatal("expected LegacyHomePending=true for default manifest path when legacy manifest exists")
	}
	isolated := filepath.Join(home, "isolated.json")
	if LegacyHomePending(isolated) {
		t.Fatal("expected LegacyHomePending=false for non-default explicit --manifest path")
	}
	t.Setenv("MCPSCOPE_MANIFEST", isolated)
	if LegacyHomePending(DefaultManifestPath()) {
		t.Fatal("expected LegacyHomePending=false when MCPSCOPE_MANIFEST env is set")
	}
}
func TestLocalTokenConcurrentPublish(t *testing.T) {
	dir := t.TempDir()
	for _, explicit := range []string{"", filepath.Join(dir, "custom", "token")} {
		results := make(chan string, 8)
		for range cap(results) {
			go func() {
				token, err := EnsureLocalToken(dir, explicit)
				if err != nil {
					t.Error(err)
				}
				results <- token
			}()
		}
		first := <-results
		for range cap(results) - 1 {
			if <-results != first {
				t.Error("concurrent creators returned different tokens")
			}
		}
		if len(first) != 64 || strings.Trim(first, "0123456789abcdef") != "" {
			t.Fatal("invalid token")
		}
		path := explicit
		if path == "" {
			path = LocalTokenPath(dir)
		}
		if fi, err := os.Stat(path); err != nil || fi.Mode().Perm() != 0600 {
			t.Fatal("token not private")
		}
	}
}

func TestBrokerRepoEndpoint(t *testing.T) {
	m := Manifest{Broker: DefaultBroker()}
	srv := ServerConfig{BrokerID: "actual"}
	endpoint := m.BrokerRepoEndpointURL("app", "alias", srv)
	if endpoint != m.Broker.BaseURL+"/mcp/r/app/s/actual" {
		t.Fatal(endpoint)
	}
	for _, raw := range []string{endpoint, m.BrokerEndpointURL("alias", srv)} {
		if id, ok := m.IsBrokerEndpoint(raw); !ok || id != "actual" {
			t.Error(raw)
		}
	}
}

func TestGatewayValidationAndRouting(t *testing.T) {
	repo := RepoConfig{Path: "$HOME/repo", Servers: map[string]ServerToggle{"docs": {Exposure: "gateway"}}}
	if repo.GatewayEnabled() || (ServerToggle{}).EffectiveExposure() != "native" {
		t.Fatal("wrong defaults")
	}
	repo.Vendors = []string{"claude"}
	if !repo.GatewayEnabled() {
		t.Fatal("gateway should default on")
	}
	m := Manifest{SchemaVersion: SchemaVersion, Broker: DefaultBroker(), Repos: map[string]RepoConfig{"app": repo}, Servers: map[string]ServerConfig{"docs": {Transport: "http", URL: "https://example.org"}}}
	if err := m.Validate(); err != nil {
		t.Fatal(err)
	}
	if id, ok := m.IsBrokerEndpoint(m.BrokerGatewayEndpointURL("app")); !ok || id != "mcpscope" {
		t.Fatal(id)
	}
	for _, path := range []string{"/mcp/r//gateway", "/mcp/r/a/gateway/", "/mcp/r/bad slug/gateway", "/mcp/r/a/s/gateway"} {
		if _, ok := ParseGatewayPath(path); ok {
			t.Error(path)
		}
	}
	for _, tc := range []struct {
		name     string
		srv      ServerConfig
		exposure string
		want     string
	}{
		{"mcpscope", ServerConfig{Transport: "stdio", Command: "echo"}, "native", "reserved"},
		{"docs", ServerConfig{Transport: "http", URL: "https://example.org", BrokerID: "mcpscope"}, "native", "reserved"},
		{"docs", ServerConfig{Transport: "stdio", Command: "echo"}, "gateway", "allow_daemon_stdio"},
		{"docs", ServerConfig{Transport: "http", URL: "https://example.org", AuthTier: "byo"}, "gateway", "brokered HTTP"},
		{"docs", ServerConfig{Transport: "http", URL: "https://example.org", Vendors: []string{"claude"}}, "gateway", "exclude repo vendor"},
		{"docs", ServerConfig{Transport: "http", URL: "https://example.org"}, "both", "invalid exposure"},
	} {
		m.Servers = map[string]ServerConfig{tc.name: tc.srv}
		repo.Vendors = []string{"claude", "codex"}
		repo.Servers = map[string]ServerToggle{tc.name: {Exposure: tc.exposure}}
		m.Repos["app"] = repo
		if err := m.Validate(); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%+v: %v", tc, err)
		}
	}
}

func TestVaultedHeaderValidation(t *testing.T) {
	ref := VaultedHeaderPrefix + "api/x-api-key"
	srv := ServerConfig{Transport: "http", URL: "https://example.com/mcp", AuthTier: "vaulted_header", Headers: map[string]string{"X-API-Key": ref, "X-Team": "team"}}
	m := Manifest{SchemaVersion: 1, Broker: DefaultBroker(), Servers: map[string]ServerConfig{"api": srv}, Repos: map[string]RepoConfig{"app": {Path: t.TempDir(), Servers: map[string]ServerToggle{"api": {Enabled: true, Exposure: "gateway"}}}}}
	if !srv.UsesDaemonProxy() || !(ServerConfig{Transport: "http"}).UsesDaemonProxy() || (ServerConfig{Transport: "http", AuthTier: "byo"}).UsesDaemonProxy() {
		t.Fatal("incorrect proxy classification")
	}
	if err := m.Validate(); err != nil {
		t.Fatal(err)
	}
	for _, headers := range []map[string]string{nil, {"Authorization": "Bearer abc"}, {"X-API-Key": "abc"}, {"X-Auth-Key": "secret-val"}, {"Ocp-Apim-Subscription-Key": "secret-val"}, {"Host": ref}, {"Content-Type": ref}, {"Mcp-Session-Id": ref}, {"X-API-Key": ref, "X-Other": "op://vault/item"}, {"": ref}, {"X\nBad": ref}, {"x": ref + "\r"}, {"X": ref, "x": "other"}, {"X": ref, "Y": "/Users/alice/key"}, {"X": ref + "/../path"}} {
		bad := srv
		bad.Headers = headers
		m.Servers["api"] = bad
		if m.Validate() == nil {
			t.Errorf("accepted unsafe headers %v", headers)
		}
	}
	// Vaulted header reference must be rejected on auth_tier="broker".
	m.Servers["api"] = ServerConfig{Transport: "http", URL: srv.URL, AuthTier: "broker", Headers: map[string]string{"X-API-Key": ref}}
	if m.Validate() == nil {
		t.Error("accepted vaulted header ref on broker tier")
	}
	m.Servers["api"] = srv
	m.Servers["other"] = ServerConfig{Transport: "stdio", Command: "echo", Headers: srv.Headers}
	if m.Validate() == nil {
		t.Error("accepted stdio headers")
	}
	m.Servers["other"] = ServerConfig{Transport: "http", URL: srv.URL, BrokerID: "api"}
	if m.Validate() == nil {
		t.Error("accepted broker ID collision")
	}
	delete(m.Servers, "other")
	srv.OAuth = &OAuthConfig{}
	m.Servers["api"] = srv
	if m.Validate() == nil {
		t.Error("accepted mixed authentication")
	}
}

func TestStdioApproval(t *testing.T) {
	m := Manifest{SchemaVersion: 1, Broker: DefaultBroker(), Servers: map[string]ServerConfig{}, Repos: map[string]RepoConfig{"r": {Path: ".", Vendors: []string{"codex"}, Servers: map[string]ServerToggle{}}}}
	for _, tc := range []struct {
		mode                     string
		approved, gateway, valid bool
	}{
		{"", false, false, true}, {"shim", false, false, true}, {"direct", false, false, true}, {"unknown", true, false, false}, {"daemon_managed", false, false, false}, {"daemon_managed", true, false, true}, {"shim", false, true, false}, {"shim", true, true, true},
	} {
		srv := ServerConfig{Transport: "stdio", Command: "echo", StdioMode: tc.mode, AllowDaemonStdio: tc.approved}
		m.Servers["test"] = srv
		toggle := ServerToggle{}
		if tc.gateway {
			toggle.Exposure = "gateway"
		}
		m.Repos["r"].Servers["test"] = toggle
		if err := m.Validate(); (err == nil) != tc.valid {
			t.Errorf("%+v: %v", tc, err)
		}
	}
	srv := m.Servers["test"]
	srv.Vendors = []string{"claude"}
	m.Servers["test"] = srv
	if m.Validate() == nil {
		t.Fatal("accepted excluded gateway vendor")
	}
	delete(m.Repos, "r")
	for _, srv := range []ServerConfig{{StdioMode: "shim"}, {AllowDaemonStdio: true}} {
		srv.Transport = "http"
		srv.URL = "https://example.org"
		m.Servers["test"] = srv
		if m.Validate() == nil {
			t.Fatal("accepted stdio fields on HTTP")
		}
	}
	m.Servers["test"] = ServerConfig{Transport: "stdio", Command: "echo", StdioMode: "daemon_managed", AllowDaemonStdio: true, BrokerID: "other"}
	m.Servers["other"] = ServerConfig{Transport: "http", URL: "https://example.org"}
	if m.Validate() == nil {
		t.Fatal("accepted duplicate broker ID")
	}
}

func TestImportB3SharedLauncher(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	root := filepath.Join(home, "tools")
	src := filepath.Join(root, ".agent-ssot", "config", "repo-capability-manifest.json")
	if err := os.MkdirAll(filepath.Dir(src), 0o700); err != nil {
		t.Fatal(err)
	}
	raw := `{"servers":{"helper":{"transport":"stdio","launcher":"direct","command":"bun",
		"args":["--no-env-file","--config=/dev/null",".agent-ssot/bin/serve.mjs","./local.json","$HOME/bin/x"]},
		"other":{"transport":"stdio","command":".agent-ssot/bin/serve","args":["./.agent-ssot/bin/child",".agent-ssot/../local"]}}}`
	if err := os.WriteFile(src, []byte(raw), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Chdir(home)
	m, err := ImportB3("tools/.agent-ssot/config/repo-capability-manifest.json")
	if err != nil {
		t.Fatal(err)
	}
	s := m.Servers["helper"]
	if got := strings.Join(s.Args, " "); got != "--no-env-file --config=/dev/null $HOME/tools/.agent-ssot/bin/serve.mjs ./local.json $HOME/bin/x" {
		t.Fatalf("unexpected imported arguments: %s", got)
	}
	t.Chdir(t.TempDir()) // the agent starts the server in another repository
	if _, args, _ := s.ExpandStdio(); args[2] != filepath.Join(root, ".agent-ssot/bin/serve.mjs") {
		t.Fatalf("the launcher depends on the agent's working directory: %q", args)
	}
	// An import can name a link to the manifest, with HOME itself also a link.
	alias := filepath.Join(t.TempDir(), "home-link")
	if err := os.Symlink(home, alias); err != nil {
		t.Fatal(err)
	}
	t.Setenv("HOME", alias)
	if err := os.Symlink(src, "catalog.json"); err != nil {
		t.Fatal(err)
	}
	m, err = ImportB3("catalog.json")
	if err != nil {
		t.Fatal(err)
	}
	other := m.Servers["other"]
	if other.Command != "$HOME/tools/.agent-ssot/bin/serve" || strings.Join(other.Args, " ") != "$HOME/tools/.agent-ssot/bin/child .agent-ssot/../local" {
		t.Fatalf("unexpected launcher through links: %s %q", other.Command, other.Args)
	}
}

func TestB3LauncherNeedsACatalogRoot(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	const script = ".agent-ssot/bin/server"
	// A shared installation outside the home must retain its absolute path.
	shared := b3SharedDir("/opt/team/.agent-ssot/config/catalog.json")
	if got := b3LaunchPath(shared, script); got != "/opt/team/.agent-ssot/bin/server" {
		t.Errorf("path outside home: %q", got)
	}
	// A standalone export has no associated script directory. Do not guess one.
	export := filepath.Join(t.TempDir(), "catalog.json")
	if err := os.WriteFile(export, []byte(`{"servers":{"demo":{"transport":"stdio","command":"sh","args":[".agent-ssot/bin/server"]}}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	m, err := ImportB3(export)
	if err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(m.Servers["demo"].Args, " "); got != script {
		t.Errorf("standalone export changed the argument: %q", got)
	}
}

func TestImportB3LazyPostgresLauncher(t *testing.T) {
	src := filepath.Join(t.TempDir(), "b3.json")
	if err := os.WriteFile(src, []byte(`{"servers":{
  "local": {"transport":"stdio","launcher":"postgres_mcp_lazy","command":"uvx","args":["--from","postgres-mcp==0.3.0"],
    "uv_overrides":"$HOME/o.txt","adapter_source":"$HOME/lazy.py","secret_source":"$HOME/.env.local","secret_key":"PW",
    "credential_template":"postgresql://app:{secret}@127.0.0.1/db","connect_timeout_seconds":5},
  "aws": {"transport":"stdio","launcher":"postgres_mcp_lazy","command":"uvx","adapter_source":"$HOME/lazy.py",
    "aws_secret_id":"id","aws_profile":"work","aws_region":"r1","aws_secret_field":"f","credential_template":"p://{secret}@h"},
  "odd": {"transport":"stdio","launcher":"something_new","command":"uvx"},
  "plain": {"transport":"stdio","launcher":"direct","command":"npx","args":["-y","x"]}
}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	m, skipped, err := ImportB3WithSkipped(src)
	if err != nil {
		t.Fatal(err)
	}
	for name, want := range map[string]string{
		"local": "--from postgres-mcp==0.3.0 --overrides $HOME/o.txt python $HOME/lazy.py --env-file $HOME/.env.local --secret-key PW --uri-template postgresql://app:{secret}@127.0.0.1/db --connect-timeout-seconds 5",
		"aws":   "python $HOME/lazy.py --aws-secret-id id --aws-profile work --aws-region r1 --aws-secret-field f --uri-template p://{secret}@h --connect-timeout-seconds 5",
		"plain": "-y x",
	} {
		if got := strings.Join(m.Servers[name].Args, " "); got != want {
			t.Errorf("%s:\n got %s\nwant %s", name, got, want)
		}
	}
	if _, ok := m.Servers["odd"]; ok || strings.Join(skipped, ",") != "odd" {
		t.Fatalf("unknown launcher was not reported: %v", skipped)
	}
}

// The daemon compares the texts of two reads to see if a broken manifest changed.
func TestValidateSaysTheSameEachTime(t *testing.T) {
	m := &Manifest{SchemaVersion: SchemaVersion, Broker: DefaultBroker(), Servers: map[string]ServerConfig{}}
	for _, name := range []string{"notion", "linear", "sentry"} {
		m.Servers[name] = ServerConfig{Transport: "http", URL: "https://mcp.example.com", BrokerID: "shared", Headers: map[string]string{"X-Team": "a\nb", "x-team": "a"}}
	}
	want := m.Validate().Error()
	for range 50 {
		if got := m.Validate().Error(); got != want {
			t.Fatalf("got  %s\nwant %s", got, want)
		}
	}
}

// Somebody removes the whole folder at the moment in which a running daemon puts its token back.
func TestKeepLocalTokenMakesNoFolder(t *testing.T) {
	dir := t.TempDir()
	if token, err := KeepLocalToken(dir, "", "own"); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("token %q, %v", token, err)
	}
	if _, err := os.Lstat(RunDir(dir)); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("the folder came back: %v", err)
	}
	if err := os.Mkdir(RunDir(dir), 0o700); err != nil {
		t.Fatal(err)
	}
	if token, err := KeepLocalToken(dir, "", "own"); err != nil || token != "own" {
		t.Errorf("token %q, %v", token, err)
	}
}

func TestControlSocketLengthCountsBytes(t *testing.T) {
	path := "/" + strings.Repeat("é", 60)
	if err := CheckSocketPath(path); err == nil || !strings.Contains(err.Error(), "121 bytes") {
		t.Errorf("want the byte length of a non-ASCII path: %v", err)
	}
}
