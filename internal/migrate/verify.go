package migrate

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/signal"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"time"

	"github.com/brandonwie/mcpscope/internal/audit"
	"github.com/brandonwie/mcpscope/internal/broker"
	"github.com/brandonwie/mcpscope/internal/manifest"
	"github.com/brandonwie/mcpscope/internal/renderer"
	"github.com/brandonwie/mcpscope/internal/scanner"
	"github.com/brandonwie/mcpscope/internal/words"
)

// VerifyOptions controls end-to-end cutover proof for one (repo, server).
type VerifyOptions struct {
	StateDir        string
	ManifestPath    string
	RepoRef         string // repo slug OR path
	Server          string
	KillTest        bool // opt-in self-restoring kill-switch falsification test
	HomeDir         string
	ClaudeConfigDir string
	CodexHome       string
}

// VendorConfigCheck reports whether one vendor's rendered repo file matches the expected proxy endpoint.
type VendorConfigCheck struct {
	Vendor      string `json:"vendor"`
	ConfigPath  string `json:"config_path"`
	OK          bool   `json:"ok"`
	RenderedURL string `json:"rendered_url,omitempty"`
	Detail      string `json:"detail"`
}

// KillTestResult records the outcome of the opt-in self-restoring kill-switch falsification proof.
type KillTestResult struct {
	Attempted         bool   `json:"attempted"`
	Passed            bool   `json:"passed"`
	ToolsBeforeKill   int    `json:"tools_before_kill"`
	ToolsWhileKilled  int    `json:"tools_while_killed"`
	ToolsAfterRestore int    `json:"tools_after_restore"`
	RestoredEnabled   bool   `json:"restored_enabled"`
	Detail            string `json:"detail"` // after a failure also one of the failures, where the app finds it by this text
}

// VerifyReport is emitted by `mcpscope verify <repo> <server> [--kill-test] --json`.
type VerifyReport struct {
	OK               bool                   `json:"ok"`
	Verdict          string                 `json:"verdict"` // "VERIFIED" | "READY" | "FAILED"
	RepoSlug         string                 `json:"repo_slug"`
	RepoPath         string                 `json:"repo_path"`
	Server           string                 `json:"server"`
	BrokerID         string                 `json:"broker_id"`
	ExpectedEndpoint string                 `json:"expected_endpoint"`
	VendorChecks     []VendorConfigCheck    `json:"vendor_checks"`
	BrokerStatus     *broker.ServerStatus   `json:"broker_status,omitempty"`
	LiveProbe        *broker.MCPProbeResult `json:"live_probe,omitempty"`
	KillTest         *KillTestResult        `json:"kill_test,omitempty"`
	Failures         []string               `json:"failures"`
	Warnings         []string               `json:"warnings"`
	// Conflicts holds what is behind those failures and warnings that the audit has found. The app
	// chooses its words by the code, because a message can change.
	Conflicts []audit.ShadowConflict `json:"conflicts"`
}

const (
	writeAgain = "Write the config files again with: mcpscope render"
	staleEntry = "the entry is out of date. " + writeAgain
)

// CanVerify reports whether the service answers for this server in a repository. An agent starts the
// other ones by itself, so there is nothing to ask.
func CanVerify(srv manifest.ServerConfig, t manifest.ServerToggle) bool {
	return srv.UsesDaemonProxy() || srv.UsesDaemonStdio() ||
		srv.Transport == "stdio" && t.EffectiveExposure() == "gateway" && srv.AllowDaemonStdio
}

// Verify proves that a repository's server is routed cleanly through MCPScope's local daemon:
// 1. Rendered repo config matches expected repo-scoped endpoint and zero global/direct shadows exist.
// 2. Daemon REST API reports server enabled, authenticated, connected.
// 3. Probe the rendered URL for native tools or the fixed gateway tools and server membership.
// 4. Optional --kill-test proves that native tools or gateway membership disappear and return.
func Verify(ctx context.Context, opts VerifyOptions) (*VerifyReport, error) {
	if opts.ManifestPath == "" {
		opts.ManifestPath = manifest.DefaultManifestPath()
	}
	m, err := manifest.Load(opts.ManifestPath)
	if err != nil {
		return nil, err
	}
	sc, ok := m.Servers[opts.Server]
	if !ok {
		return nil, fmt.Errorf("unknown server %q in manifest", opts.Server)
	}

	slug, repoCfg, repoAbs, err := resolveRepo(m, opts.RepoRef)
	if err != nil {
		return nil, err
	}

	gateway := repoCfg.Servers[opts.Server].EffectiveExposure() == "gateway"
	daemonStdio := !sc.UsesDaemonProxy() && CanVerify(sc, repoCfg.Servers[opts.Server])
	if !sc.UsesDaemonProxy() && !daemonStdio {
		if sc.Transport == "stdio" && gateway && !sc.AllowDaemonStdio {
			return nil, fmt.Errorf("server %q is stdio on gateway without allow_daemon_stdio approval", opts.Server)
		}
		return nil, fmt.Errorf("each agent connects to %s by itself, so MCPScope has no part in it and cannot check it", opts.Server)
	}

	brokerID := sc.EffectiveBrokerID(opts.Server)
	expectedURL := m.BrokerRepoEndpointURL(slug, opts.Server, sc)
	legacyURL := m.BrokerEndpointURL(opts.Server, sc)
	if sc.UsesDaemonStdio() {
		legacyURL = ""
	}
	entryName, excluded := opts.Server, ""
	if gateway {
		expectedURL = m.BrokerGatewayEndpointURL(slug)
		legacyURL = ""
		entryName, excluded = manifest.GatewayServerName, opts.Server
	}
	wantWorktree := ""
	if gateway || sc.UsesDaemonStdio() {
		wantWorktree = manifest.InHeader(repoAbs)
	}

	rep := &VerifyReport{
		OK:               true,
		Verdict:          "READY",
		RepoSlug:         slug,
		RepoPath:         repoAbs,
		Server:           opts.Server,
		BrokerID:         brokerID,
		ExpectedEndpoint: expectedURL,
		VendorChecks:     []VendorConfigCheck{},
		Failures:         []string{},
		Warnings:         []string{},
		Conflicts:        []audit.ShadowConflict{},
	}
	fail := func(msg string) {
		rep.OK = false
		rep.Verdict = "FAILED"
		rep.Failures = append(rep.Failures, msg)
	}
	// Such an agent gets no entry, so none can be missing. The gateway serves all agents of the repository.
	closed := func(agent string) bool { return !gateway && !sc.AllowsVendor(agent) }
	agents := slices.DeleteFunc(slices.Clone(repoCfg.Vendors), closed)

	// Stage 1: Verify rendered vendor files read back from disk (URL + Bearer header) + anti-shadow audit.
	if opts.StateDir == "" {
		opts.StateDir = manifest.DefaultStateDir()
	}
	localToken, tokenErr := manifest.ReadLocalToken(opts.StateDir, m.Broker.LocalTokenFile)
	renderedEndpoint := expectedURL
	if len(repoCfg.Vendors) == 0 {
		rep.Warnings = append(rep.Warnings, "repo is in Track-Only mode (vendors=[]); no rendered stubs checked")
	}
	for _, v := range agents {
		var chk VendorConfigCheck
		if v == "claude" && renderer.UsesClaudeSettings(repoCfg, repoAbs) {
			dir := opts.ClaudeConfigDir
			if dir == "" && os.Getenv("CLAUDE_CONFIG_DIR") == "" {
				dir = opts.HomeDir
			}
			path := renderer.ClaudeConfigPath(dir)
			chk = VendorConfigCheck{Vendor: v, ConfigPath: path, Detail: "there is no entry for " + entryName + " in the settings of Claude Code for this folder"}
			var doc struct {
				Projects map[string]struct {
					Servers map[string]struct {
						URL     string            `json:"url"`
						Headers map[string]string `json:"headers"`
					} `json:"mcpServers"`
				}
			}
			if data, err := os.ReadFile(path); err == nil && json.Unmarshal(scanner.WithoutMark(data), &doc) == nil {
				entry := doc.Projects[repoAbs].Servers[entryName]
				chk.RenderedURL = entry.URL
				if chk.RenderedURL == expectedURL || (legacyURL != "" && chk.RenderedURL == legacyURL) {
					if localToken != "" && entry.Headers["Authorization"] != "Bearer "+localToken {
						chk.OK = false
						chk.Detail = staleEntry
					} else if wantWorktree != "" && entry.Headers["X-MCPScope-Worktree"] != wantWorktree {
						chk.OK = false
						chk.Detail = staleEntry
					} else {
						chk.OK = true
						chk.Detail = "points to MCPScope"
					}
				}
				if _, exists := doc.Projects[repoAbs].Servers[excluded]; gateway && exists {
					chk.OK = false
					chk.Detail = "the entry for " + excluded + " is still there, next to the one for all servers. " + writeAgain
				}
			}
		} else {
			chk = checkRenderedVendorURL(repoAbs, v, entryName, expectedURL, legacyURL, localToken, wantWorktree, excluded)
		}
		if chk.OK && chk.RenderedURL == legacyURL {
			chk.Detail = "it points to an address of an older version. " + writeAgain
			rep.Warnings = append(rep.Warnings, v+" uses a legacy unscoped broker endpoint. Re-render this repository.")
		}
		rep.VendorChecks = append(rep.VendorChecks, chk)
		if !chk.OK {
			fail(fmt.Sprintf("%s config check failed: %s", v, chk.Detail))
		} else if chk.RenderedURL != "" {
			renderedEndpoint = chk.RenderedURL
		}
	}

	auditRep, err := audit.Run(audit.Options{
		RepoPath:        repoAbs,
		HomeDir:         opts.HomeDir,
		ClaudeConfigDir: opts.ClaudeConfigDir,
		CodexHome:       opts.CodexHome,
		Manifest:        m,
	})
	if err == nil {
		for _, c := range auditRep.Conflicts {
			matchesServer := c.Server == "" || c.Server == entryName || c.Server == opts.Server || c.MatchedServer == opts.Server ||
				c.Code == "codex_does_not_start" // because of another server too, and then Codex has none
			if !matchesServer {
				continue
			}
			switch c.Code {
			case "direct_url_bypassing_broker", "wrong_broker_endpoint", "global_direct_shadows_or_duplicates", "codex_does_not_start", "own_key_in_codex", "off_in_codex":
				rep.Conflicts = append(rep.Conflicts, c)
				if !slices.Contains(agents, c.Vendor) {
					rep.Warnings = append(rep.Warnings, c.Message)
					continue
				}
				fail(c.Message)
			case "claude_project_entry_shadows", "codex_missing_trust_row":
				if closed(c.Vendor) {
					continue
				}
				rep.Conflicts = append(rep.Conflicts, c)
				rep.Warnings = append(rep.Warnings, c.Message)
			}
		}
	}

	// Stage 2: Daemon REST status check.
	bc, err := broker.NewClient(m.Broker)
	if err != nil {
		fail(fmt.Sprintf("broker client config error: %v", err))
		return rep, nil
	}
	servers, err := bc.ListServers(ctx)
	if err != nil {
		fail(fmt.Sprintf("daemon unreachable (%s): %v", bc.Transport, err))
		return rep, nil
	}
	var found *broker.ServerStatus
	for i := range servers {
		if servers[i].Name == brokerID || servers[i].ID == brokerID {
			found = &servers[i]
			break
		}
	}
	if found == nil {
		fail(fmt.Sprintf("server %q is not registered in daemon", brokerID))
		return rep, nil
	}
	rep.BrokerStatus = found
	if !found.Enabled {
		fail(fmt.Sprintf("server %q is currently disabled (kill switch ON)", brokerID))
	}
	if !found.Authenticated {
		if sc.EffectiveAuthTier() == "vaulted_header" {
			fail(fmt.Sprintf("server %q is missing a vaulted header secret (status=%s); run `mcpscope vault set-header`", brokerID, found.EffectiveOAuthStatus()))
		} else {
			fail(fmt.Sprintf("server %q requires sign-in (oauth=%s)", brokerID, found.EffectiveOAuthStatus()))
		}
	}

	// Stage 3: Live Streamable HTTP loopback TCP probe against the EXACT rendered URL!
	if tokenErr != nil {
		fail(fmt.Sprintf("read local token: %v", tokenErr))
		return rep, nil
	}
	probeLive := func(ctx context.Context) *broker.MCPProbeResult {
		if gateway {
			return broker.ProbeGatewayMCPWithWorktree(ctx, renderedEndpoint, localToken, opts.Server, wantWorktree)
		}
		return broker.ProbeEndpointMCPWithWorktree(ctx, renderedEndpoint, localToken, wantWorktree)
	}
	probe := probeLive(ctx)
	rep.LiveProbe = probe
	if probe.Error != "" {
		fail(fmt.Sprintf("loopback MCP probe failed: %s", probe.Error))
		return rep, nil
	}
	if probe.InstanceHeader == "" {
		fail("loopback endpoint missing X-MCPScope-Instance header (another service may be on this port)")
	}
	// An older service has the same name at each address.
	if name := probe.ServerInfoName; name != broker.NameForAgents(opts.Server) && name != "mcpscope" && name != "mcpproxy-go" {
		fail(fmt.Sprintf("unexpected MCP serverInfo.name %q (expected mcpscope)", name))
	}
	if gateway && !probe.GatewayServerPresent {
		fail(fmt.Sprintf("mcpscope_list does not include %q", opts.Server))
	}
	if probe.UpstreamToolCount <= 0 {
		fail("loopback endpoint returned 0 upstream tools")
	}

	// Stage 4: the optional pause test.
	if opts.KillTest && rep.OK {
		t := pauseTest{client: bc, brokerID: brokerID, server: opts.Server, gateway: gateway}
		rep.KillTest = t.run(ctx, probe, probeLive)
		if rep.KillTest.Passed {
			rep.Verdict = "VERIFIED"
		} else {
			fail(rep.KillTest.Detail)
		}
	}

	return rep, nil
}

// pauseTest proves that a server really goes through MCPScope: when it is paused, its tools are
// gone, and after that they come back.
type pauseTest struct {
	client           *broker.Client
	brokerID, server string
	gateway          bool
}

// run pauses the server for a moment. The pause is for every agent and repository, so it has to
// end whatever happens: after an error, after the time limit of the caller, and also when
// somebody stops the command. Then the signal only ends the test, and the command goes on to
// its last step.
func (t pauseTest) run(ctx context.Context, before *broker.MCPProbeResult, probe func(context.Context) *broker.MCPProbeResult) *KillTestResult {
	ctx, release := signal.NotifyContext(ctx, os.Interrupt, syscall.SIGTERM, syscall.SIGHUP)
	defer release()
	kt := &KillTestResult{Attempted: true, ToolsBeforeKill: before.UpstreamToolCount}
	resumed := false
	defer func() {
		if !resumed { // a panic
			_ = t.resume(ctx)
		}
	}()
	err := t.client.DisableServer(ctx, t.brokerID)
	var paused *broker.MCPProbeResult
	if err == nil {
		paused = probe(ctx)
		kt.ToolsWhileKilled = paused.UpstreamToolCount
	}
	// Also after an error, because the service can have paused the server all the same.
	resumed = true
	if stuck := t.resume(ctx); stuck != nil {
		kt.Detail = fmt.Sprintf("MCPScope failed to re-enable %s after the test, so it is still paused. Resume it with: mcpscope resume %s (%v)", t.server, t.server, stuck)
		return kt
	}
	kt.RestoredEnabled = true
	back := err == nil && t.toolsComeBack(ctx, kt, probe)
	switch {
	case ctx.Err() != nil:
		kt.Detail = "the test was stopped. The server is on again"
	case err != nil:
		kt.Detail = fmt.Sprintf("MCPScope could not pause the server: %v", err)
	default:
		t.judge(kt, paused, back)
	}
	return kt
}

func (t pauseTest) resume(ctx context.Context) (err error) {
	own, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
	defer cancel()
	for range 3 {
		if err = t.client.EnableServer(own, t.brokerID); err == nil {
			return nil
		}
		time.Sleep(200 * time.Millisecond)
	}
	return err
}

// toolsComeBack looks for up to 8 seconds whether the server has its tools again.
func (t pauseTest) toolsComeBack(ctx context.Context, kt *KillTestResult, probe func(context.Context) *broker.MCPProbeResult) bool {
	for end := time.Now().Add(8 * time.Second); ctx.Err() == nil && time.Now().Before(end); {
		after := probe(ctx)
		kt.ToolsAfterRestore = after.UpstreamToolCount
		if after.UpstreamToolCount > 0 && after.Error == "" && (!t.gateway || after.GatewayServerPresent) {
			return true
		}
		select {
		case <-ctx.Done():
		case <-time.After(400 * time.Millisecond):
		}
	}
	return false
}

// judge compares what the probe saw. The gateway itself still has to answer during the pause,
// only without the server.
func (t pauseTest) judge(kt *KillTestResult, paused *broker.MCPProbeResult, back bool) {
	switch {
	case kt.ToolsWhileKilled > 0:
		kt.Detail = fmt.Sprintf("the server still had %d tools while it was paused", kt.ToolsWhileKilled)
	case t.gateway && paused.Error != "":
		kt.Detail = "the gateway did not answer while the server was paused: " + paused.Error
	case t.gateway && paused.GatewayServerPresent:
		kt.Detail = "the gateway still listed the server while it was paused"
	case !back:
		kt.Detail = "the tools did not come back within 8 seconds after the pause"
	default:
		kt.Passed = true
		kt.Detail = fmt.Sprintf("the pause took all tools away (%d), and they came back (%d)", kt.ToolsBeforeKill, kt.ToolsAfterRestore)
	}
}

func resolveRepo(m *manifest.Manifest, ref string) (string, manifest.RepoConfig, string, error) {
	if r, ok := m.Repos[ref]; ok {
		exp, err := manifest.ExpandHome(r.Path)
		if err != nil {
			return "", r, "", err
		}
		if realP, err := filepath.EvalSymlinks(exp); err == nil {
			exp = realP
		}
		return ref, r, exp, nil
	}
	exp, err := manifest.ExpandHome(ref)
	if err != nil {
		return "", manifest.RepoConfig{}, "", err
	}
	abs, err := filepath.Abs(exp)
	if err != nil {
		return "", manifest.RepoConfig{}, "", err
	}
	if realP, err := filepath.EvalSymlinks(abs); err == nil {
		abs = realP
	}
	for slug, r := range m.Repos {
		rp, _ := manifest.ExpandHome(r.Path)
		if realR, err := filepath.EvalSymlinks(rp); err == nil {
			rp = realR
		}
		if filepath.Clean(rp) == filepath.Clean(abs) {
			return slug, r, abs, nil
		}
	}
	return filepath.Base(abs), manifest.RepoConfig{Path: manifest.ContractHome(abs), Vendors: []string{"claude", "codex", "agy", "opencode"}}, abs, nil
}

func checkRenderedVendorURL(repoAbs, vendor, serverName, expectedURL, legacyURL, localToken, wantWorktree, excluded string) VendorConfigCheck {
	var cfgPath, format string
	switch vendor {
	case "claude":
		cfgPath = filepath.Join(repoAbs, ".mcp.json")
		format = "claude"
	case "codex":
		cfgPath = filepath.Join(repoAbs, ".codex", "config.toml")
		format = "codex"
	case "agy":
		cfgPath = filepath.Join(repoAbs, ".agents", "plugins", "mcpscope-repo", "mcp_config.json")
		format = "agy"
	case "opencode":
		cfgPath = filepath.Join(repoAbs, renderer.OpenCodeConfigRel)
		format = "opencode"
	default:
		return VendorConfigCheck{Vendor: vendor, OK: false, Detail: "MCPScope does not know this agent"}
	}
	chk := VendorConfigCheck{Vendor: vendor, ConfigPath: cfgPath}
	cfg, err := scanner.InspectConfigFile(repoAbs, cfgPath, format)
	if err != nil {
		if chk.Detail = "MCPScope cannot read the file: " + words.Printable(err.Error()); errors.Is(err, os.ErrNotExist) {
			chk.Detail = "the config file is missing. " + writeAgain
		}
		return chk
	}
	if excluded != "" {
		for _, s := range cfg.Servers {
			if s.Name == excluded {
				chk.Detail = "the entry for " + excluded + " is still there, next to the one for all servers. " + writeAgain
				return chk
			}
		}
	}
	for _, s := range cfg.Servers {
		if s.Name == serverName {
			chk.RenderedURL = s.URL
			if s.Disabled {
				chk.Detail = "the entry is switched off in the file"
				return chk
			}
			if s.URL == expectedURL || (legacyURL != "" && s.URL == legacyURL) {
				if localToken != "" && !renderedHasHeader(cfgPath, format, serverName, "Authorization", "Bearer "+localToken) {
					chk.Detail = staleEntry
					return chk
				}
				if wantWorktree != "" && !renderedHasHeader(cfgPath, format, serverName, "X-MCPScope-Worktree", wantWorktree) {
					chk.Detail = staleEntry
					return chk
				}
				chk.OK = true
				chk.Detail = "points to MCPScope"
				return chk
			}
			if chk.Detail = "it points to " + s.URL + ", not to " + expectedURL + ". " + writeAgain; s.URL == "" {
				chk.Detail = "the entry starts a command of its own. " + writeAgain
			}
			return chk
		}
	}
	chk.Detail = fmt.Sprintf("there is no entry for %s in %s. %s", serverName, words.Path(cfgPath), writeAgain)
	return chk
}

func renderedHasHeader(cfgPath, format, serverName, headerName, want string) bool {
	raw, err := os.ReadFile(cfgPath)
	if err != nil {
		return false
	}
	if format == "codex" {
		wantQuoted := fmt.Sprintf("%q", want)
		wantSingle := "'" + want + "'"
		headerLower := strings.ToLower(headerName)
		inTarget := false
		for _, line := range strings.Split(string(raw), "\n") {
			trimmed := strings.TrimSpace(line)
			if strings.HasPrefix(trimmed, "[") && strings.HasSuffix(trimmed, "]") {
				sec := strings.TrimSpace(trimmed[1 : len(trimmed)-1])
				id, ok := scanner.ParseCodexMCPTableServerID(sec)
				inTarget = ok && id == serverName
				continue
			}
			if inTarget && strings.HasPrefix(trimmed, "http_headers") && strings.Contains(strings.ToLower(line), headerLower) &&
				(strings.Contains(line, wantQuoted) || strings.Contains(line, wantSingle)) {
				return true
			}
		}
		return false
	}
	type entries map[string]struct {
		Headers map[string]string `json:"headers"`
	}
	var doc struct {
		MCPServers entries `json:"mcpServers"`
		MCP        struct {
			Servers entries `json:"servers"`
		} `json:"mcp"`
	}
	if err := json.Unmarshal(scanner.WithoutMark(raw), &doc); err != nil {
		return false
	}
	servers := doc.MCPServers
	if format == "opencode" {
		servers = doc.MCP.Servers
	}
	for k, v := range servers[serverName].Headers {
		if strings.EqualFold(k, headerName) && v == want {
			return true
		}
	}
	return false
}
