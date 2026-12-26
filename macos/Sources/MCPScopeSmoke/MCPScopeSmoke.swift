import AppKit
import MCPScopeCore
import MCPScopeUI

// End-to-end Swift <-> Go JSON contract smoke test (runs with Command Line Tools; no Xcode required).
@main
struct MCPScopeSmoke {
    static func main() async {
        do {
            try await run()
            print("MCPScopeSmoke: PASS (all standalone Go <-> Swift JSON contracts verified)")
        } catch {
            fputs("MCPScopeSmoke: FAIL: \(error)\n", stderr)
            exit(1)
        }
    }

    /// The app looks for another copy when it does not find the tool that MCPSCOPE_BIN names, and so would these checks.
    /// Then they would pass with an old tool that is installed on this computer.
    static func checkNamedTool(_ environment: [String: String]) throws {
        guard let path = environment["MCPSCOPE_BIN"], !path.isEmpty else { return }
        var isFolder: ObjCBool = false
        guard FileManager.default.fileExists(atPath: path, isDirectory: &isFolder), !isFolder.boolValue,
              FileManager.default.isExecutableFile(atPath: path) else {
            throw Failure(description: "MCPSCOPE_BIN names \(path), and there is no program. Build it with: go build -o \(path) ./cmd/mcpscope")
        }
    }

    static func checkServiceStatus(_ runner: CLIRunner) async throws {
        let fixture = """
        {
          "platform": "darwin", "label": "dev.brandonwie.mcpscope.daemon",
          "plist_path": "/tmp/daemon.plist", "binary_path": "/tmp/mcpscope",
          "installed": true, "loaded": false, "socket_alive": true
        }
        """
        let service = try JSONDecoder().decode(ServiceStatus.self, from: Data(fixture.utf8))
        guard service.platform == "darwin", service.label == "dev.brandonwie.mcpscope.daemon",
              service.plistPath == "/tmp/daemon.plist", service.binaryPath == "/tmp/mcpscope",
              service.installed, !service.loaded, service.socketAlive else {
            throw NSError(domain: "MCPScopeSmoke", code: 11, userInfo: [NSLocalizedDescriptionKey: "unexpected service status"])
        }
        do {
            _ = try await runner.serviceStatus()
        } catch CLIRunnerError.executionFailed(_, let stderr) where stderr.contains("unknown subcommand \"service\"") {
            print("MCPScopeSmoke: pre-Phase 2 CLI, verified service status with fixture only")
        }
    }

    static func checkGatewayExposure() throws {
        struct Fixture: Decodable {
            let repo: RepoRow
            let toggle: ToggleResult
        }

        let gateway = """
        {
          "repo": {
            "slug": "demo", "path": "/tmp/demo", "vendors": ["codex"], "gateway_enabled": true,
            "servers": [{
              "name": "notion", "transport": "http", "auth_tier": "broker", "enabled": true,
              "broker_alive": true, "killed": false, "exposure": "gateway"
            }]
          },
          "toggle": {"repo": "demo", "server": "notion", "enabled": true, "applies_to": "live", "exposure": "gateway"}
        }
        """
        let decoder = JSONDecoder()
        let current = try decoder.decode(Fixture.self, from: Data(gateway.utf8))
        guard current.repo.gatewayEnabled == true, current.repo.isGatewayEnabled,
              let server = current.repo.servers.first, server.exposure == "gateway", server.isGateway,
              current.toggle.exposure == "gateway" else {
            throw NSError(domain: "MCPScopeSmoke", code: 12, userInfo: [NSLocalizedDescriptionKey: "unexpected gateway exposure"])
        }

        let phase2 = """
        {
          "repo": {
            "slug": "demo", "path": "/tmp/demo", "vendors": ["codex"],
            "servers": [{
              "name": "notion", "transport": "http", "auth_tier": "broker", "enabled": true,
              "broker_alive": true, "killed": false
            }]
          },
          "toggle": {"repo": "demo", "server": "notion", "enabled": true, "applies_to": "new_sessions"}
        }
        """
        let legacy = try decoder.decode(Fixture.self, from: Data(phase2.utf8))
        guard legacy.repo.gatewayEnabled == nil, !legacy.repo.isGatewayEnabled,
              let legacyServer = legacy.repo.servers.first, legacyServer.exposure == nil, !legacyServer.isGateway,
              legacy.toggle.exposure == nil else {
            throw NSError(domain: "MCPScopeSmoke", code: 13, userInfo: [NSLocalizedDescriptionKey: "unexpected Phase 2 exposure defaults"])
        }
    }

    static func checkOnboardModels() throws {
        struct Fixture: Decodable {
            let plan: OnboardPlan
            let result: OnboardApplyResult
            let catalog: CatalogServerRow
            let repo: RepoServerRow
        }

        let fixture = """
        {
          "plan": {
            "plan_sha256": "abc123", "sources_scanned": ["/tmp/config.toml"],
            "candidates": [{
              "id": "demo", "name": "demo", "transport": "http", "url": "https://example.com/mcp",
              "suggested_auth_tier": "vaulted_header", "header_keys": ["X-API-Key"],
              "has_inline_secrets": true, "vault_importable": true, "importable": false,
              "already_in_catalog": false,
              "sources": [{"vendor": "codex", "config_path": "/tmp/config.toml", "server_name": "demo"}]
            }],
            "project_hints": [{"vendor": "codex", "repo_path": "/tmp/repo", "servers": ["demo"]}]
          },
          "result": {
            "dry_run": false, "plan_sha256": "abc123", "backup_id": "backup-1",
            "imported_servers": ["demo"], "vaulted_servers": ["demo"],
            "skipped_servers": [], "pruned_global": ["demo"]
          },
          "catalog": {
            "name": "demo", "transport": "http", "auth_tier": "vaulted_header",
            "broker_alive": true, "killed": false, "oauth_status": "vaulted_header"
          },
          "repo": {
            "name": "demo", "transport": "http", "auth_tier": "vaulted_header", "enabled": true,
            "broker_alive": true, "killed": false, "oauth_status": "header_missing"
          }
        }
        """
        let data = try JSONDecoder().decode(Fixture.self, from: Data(fixture.utf8))
        guard data.plan.planSHA256 == "abc123", data.plan.sourcesScanned == ["/tmp/config.toml"],
              let candidate = data.plan.candidates.first, candidate.suggestedAuthTier == "vaulted_header",
              candidate.hasInlineSecrets, candidate.vaultImportable, !candidate.importable, !candidate.alreadyInCatalog,
              candidate.headerKeys == ["X-API-Key"], candidate.sources.first?.serverName == "demo",
              data.plan.projectHints?.first?.id == "codex:/tmp/repo", data.plan.warnings == nil,
              !data.result.dryRun, data.result.planSHA256 == data.plan.planSHA256, data.result.backupID == "backup-1",
              data.result.importedServers == ["demo"], data.result.vaultedServers == ["demo"],
              data.result.skippedServers.isEmpty, data.result.prunedGlobal == ["demo"],
              data.catalog.isDaemonProxied, data.catalog.oauthStatus == "vaulted_header",
              data.repo.isDaemonProxied, data.repo.oauthStatus == "header_missing" else {
            throw NSError(domain: "MCPScopeSmoke", code: 14, userInfo: [NSLocalizedDescriptionKey: "unexpected onboarding or vaulted header data"])
        }
    }

    static func checkStdioModels() throws {
        let fixture = """
        [
          {
            "name": "managed", "transport": "stdio", "auth_tier": "none", "enabled": true,
            "broker_alive": false, "killed": false, "stdio_mode": "daemon_managed", "allow_daemon_stdio": true,
            "command": "npx", "args": ["-y", "@modelcontextprotocol/server-memory"]
          },
          {
            "name": "direct", "transport": "stdio", "auth_tier": "none", "enabled": true,
            "broker_alive": false, "killed": false, "stdio_mode": "direct", "allow_daemon_stdio": false,
            "command": "uvx", "args": ["postgres-mcp"]
          },
          {
            "name": "legacy", "transport": "stdio", "auth_tier": "none", "enabled": true,
            "broker_alive": false, "killed": false
          },
          {
            "name": "remote", "transport": "http", "auth_tier": "broker", "enabled": true,
            "broker_alive": true, "killed": false
          }
        ]
        """
        let decoder = JSONDecoder()
        let data = Data(fixture.utf8)
        let catalog = try decoder.decode([CatalogServerRow].self, from: data)
        let repo = try decoder.decode([RepoServerRow].self, from: data)
        let modes: [String?] = ["daemon_managed", "direct", nil, nil]
        let approvals: [Bool?] = [true, false, nil, nil]
        let effective = ["daemon_managed", "direct", "shim", ""]
        let previews = ["npx -y @modelcontextprotocol/server-memory", "uvx postgres-mcp", "", ""]
        guard catalog.map(\.stdioMode) == modes, repo.map(\.stdioMode) == modes,
              catalog.map(\.allowDaemonStdio) == approvals, repo.map(\.allowDaemonStdio) == approvals,
              catalog.map(\.effectiveStdioMode) == effective, repo.map(\.effectiveStdioMode) == effective,
              catalog.map(\.commandPreview) == previews, repo.map(\.commandPreview) == previews else {
            throw NSError(domain: "MCPScopeSmoke", code: 15, userInfo: [NSLocalizedDescriptionKey: "unexpected stdio mode or daemon approval"])
        }
    }

    static func checkCLILinkManagement() throws {
        let fm = FileManager.default
        let tmp = fm.temporaryDirectory.appendingPathComponent("mcpscope-cli-link-\(UUID().uuidString)")
        try fm.createDirectory(at: tmp, withIntermediateDirectories: true)
        defer { try? fm.removeItem(at: tmp) }

        let bin = tmp.appendingPathComponent("MCPScope.app/Contents/Helpers/mcpscope")
        try fm.createDirectory(at: bin.deletingLastPathComponent(), withIntermediateDirectories: true)
        try Data("#!/bin/sh\n".utf8).write(to: bin)

        let home = tmp.appendingPathComponent("home").path
        let initial = CLIRunner.cliLinkStatus(for: bin, homeDir: home, pathEnv: "\(home)/.local/bin:/usr/bin")
        guard !initial.installed, !initial.conflict, initial.inShellPath, initial.linkPath == "\(home)/.local/bin/mcpscope" else {
            throw NSError(domain: "MCPScopeSmoke", code: 16, userInfo: [NSLocalizedDescriptionKey: "unexpected initial CLI link status: \(initial)"])
        }

        try CLIRunner.installCLILink(binaryURL: bin, at: initial.linkPath)
        let linked = CLIRunner.cliLinkStatus(for: bin, homeDir: home, pathEnv: "\(home)/.local/bin:/usr/bin")
        guard linked.installed, !linked.conflict, linked.linkPath == initial.linkPath else {
            throw NSError(domain: "MCPScopeSmoke", code: 17, userInfo: [NSLocalizedDescriptionKey: "CLI link install not detected: \(linked)"])
        }

        try CLIRunner.uninstallCLILink(binaryURL: bin, at: initial.linkPath)
        let unlinked = CLIRunner.cliLinkStatus(for: bin, homeDir: home, pathEnv: "/usr/bin")
        guard !unlinked.installed, !unlinked.conflict, !unlinked.inShellPath else {
            throw NSError(domain: "MCPScopeSmoke", code: 18, userInfo: [NSLocalizedDescriptionKey: "CLI link uninstall failed: \(unlinked)"])
        }

        // Foreign regular file MUST be flagged as conflict and refused on install.
        try Data("foreign".utf8).write(to: URL(fileURLWithPath: initial.linkPath))
        let blocked = CLIRunner.cliLinkStatus(for: bin, homeDir: home, pathEnv: "\(home)/.local/bin")
        guard !blocked.installed, blocked.conflict else {
            throw NSError(domain: "MCPScopeSmoke", code: 19, userInfo: [NSLocalizedDescriptionKey: "foreign file conflict not detected: \(blocked)"])
        }
        var threw = false
        do {
            try CLIRunner.installCLILink(binaryURL: bin, at: initial.linkPath)
        } catch {
            threw = true
        }
        guard threw else {
            throw NSError(domain: "MCPScopeSmoke", code: 20, userInfo: [NSLocalizedDescriptionKey: "expected installCLILink to refuse overwriting foreign file"])
        }
    }

    static func run() async throws {
        try checkNamedTool(ProcessInfo.processInfo.environment)
        try checkGatewayExposure()
        try checkOnboardModels()
        try checkStdioModels()
        try checkCLILinkManagement()
        try checkStatusFields()
        try checkRecords()
        try checkStreamLines()
        try await checkMenuBarIcon()
        try await checkPanelPlacement()
        try await checkUndoStep()
        try await checkOpenForm()
        try await checkRoutes()

        // Build the events only. No copy of the app runs in these checks.
        let date = Date(), first = AppLaunch(pid: 42, date: date), second = AppLaunch(pid: 21, date: date.addingTimeInterval(1))
        try expect(first.precedes(second) && !second.precedes(first) && !first.precedes(first), "the earliest copy keeps the service")
        try expect(first.precedes(AppLaunch(pid: 43, date: date)), "one winner even when two copies start together")
        try expect(first.request(link: nil, background: true) == nil, "no window at login")
        try expect(first.request(link: nil, background: false)?.eventID == AEEventID(kAEReopenApplication), "a window of the first copy")
        let link = URL(string: "mcpscope://show/repos/web-app")!
        let request = first.request(link: link, background: false)
        try expect(request?.eventID == AEEventID(kAEGetURL) && request?.paramDescriptor(forKeyword: AEKeyword(keyDirectObject))?.stringValue == link.absoluteString,
                   "the first copy gets the link too")
        try await checkRunner()
        try await checkCancellation()
        try await checkLinkToTool()
        try await checkEventStream()
        try await checkPanel()
        try await checkStore()
        try await checkLateAnswers()
        try await checkOrderOfAnswers()
        try await checkChangesInTheMeantime()
        try await checkLeftovers()
        try await checkServiceObstacles()
        try await checkInfoRows()
        try await checkRowsOfNewerTool()
        try await checkTwoRowsOfOneServer()
        try await checkLeftOutServers()
        try await checkCodexTrust()
        try await checkUnwrittenFiles()
        try await checkWaysOut()
        try await checkRepository()
        try await checkServersAndActivity()
        try await checkOverviewPages()
        try await checkConnectPage()
        let fm = FileManager.default
        // The path is short, because the socket of the service below it may have at most 104 characters.
        let tmpDir = fm.temporaryDirectory.appendingPathComponent("ms-\(UUID().uuidString.prefix(8))")
        try fm.createDirectory(at: tmpDir, withIntermediateDirectories: true)
        defer { try? fm.removeItem(at: tmpDir) }

        // Keep migration discovery, vendor configs and backups away from the user's home.
        let store = tmpDir.appendingPathComponent(".mcpscope")
        setenv("HOME", tmpDir.path, 1)
        setenv("MCPSCOPE_HOME", store.path, 1)
        setenv("MCPSCOPE_STATE_DIR", tmpDir.appendingPathComponent("state").path, 1)
        setenv("CLAUDE_CONFIG_DIR", tmpDir.appendingPathComponent(".claude").path, 1)
        setenv("CODEX_HOME", tmpDir.appendingPathComponent(".codex").path, 1)
        let manifestPath = store.appendingPathComponent("manifest.json").path
        setenv("MCPSCOPE_MANIFEST", manifestPath, 1)

        let repoDir = tmpDir.appendingPathComponent("demo-repo")
        let git = try CLIRunner(binaryURL: URL(fileURLWithPath: "/usr/bin/git"))
        _ = try await git.runRaw(["init", "--quiet", repoDir.path])

        // Write a sample untracked .mcp.json containing Notion + safe secret:/ ref
        let sampleMCP = """
        {
          "mcpServers": {
            "notion": { "type": "http", "url": "https://mcp.notion.com/mcp" },
            "pg": { "command": "uvx", "args": ["postgres-mcp", "--dsn", "secret:/acme-prod/readonly"] }
          }
        }
        """
        try sampleMCP.write(to: repoDir.appendingPathComponent(".mcp.json"), atomically: true, encoding: .utf8)

        // Discover a legacy manifest before creating its destination, just like first launch.
        let runner = try CLIRunner()
        try await checkServiceStatus(runner)
        let legacyPath = tmpDir.appendingPathComponent(".config/mcpscope/manifest.json").path
        _ = try await runner.runRaw(["init", "--manifest", legacyPath])
        let initial = try await runner.status()
        let preview = try await runner.migrateHome(dryRun: true)
        guard initial.homeDir == store.path, initial.hasLegacyHome == true,
              preview.dryRun, preview.homeDir == store.path, !preview.migratedFiles.isEmpty,
              !fm.fileExists(atPath: manifestPath) else {
            throw NSError(domain: "MCPScopeSmoke", code: 8, userInfo: [NSLocalizedDescriptionKey: "unexpected migration preview: \(preview)"])
        }
        let migration = try await runner.migrateHome()
        guard !migration.dryRun, !migration.alreadyMigrated, migration.backupID?.isEmpty == false,
              migration.migratedFiles == preview.migratedFiles, fm.fileExists(atPath: manifestPath) else {
            throw NSError(domain: "MCPScopeSmoke", code: 9, userInfo: [NSLocalizedDescriptionKey: "home migration failed: \(migration)"])
        }

        // 1. Scan must mark secret ref safely (NOT containsSecrets!)
        let scan = try await runner.scan(rootPath: tmpDir.path)
        guard let firstCfg = scan.configs.first, firstCfg.hasSecretRefs == true, !firstCfg.containsSecrets else {
            throw NSError(domain: "MCPScopeSmoke", code: 1, userInfo: [NSLocalizedDescriptionKey: "scan secret-ref classification failed"])
        }

        // 2. Audit returns valid RepoAudit with plan_sha256
        let aud = try await runner.audit(repoPath: repoDir.path)
        guard let repoAud = aud.repos.first, !repoAud.planSHA256.isEmpty else {
            throw NSError(domain: "MCPScopeSmoke", code: 2, userInfo: [NSLocalizedDescriptionKey: "audit missing repo or plan_sha256"])
        }

        // 3. Adopt with backup + restore round-trip
        let adopted = try await runner.adopt(
            repoPath: repoDir.path,
            planSHA: repoAud.planSHA256,
            takeoverForeign: true
        )
        guard adopted.mode == "adopted", let backupID = adopted.backupID, !backupID.isEmpty else {
            throw NSError(domain: "MCPScopeSmoke", code: 3, userInfo: [NSLocalizedDescriptionKey: "adopt failed: \(adopted)"])
        }

        let liveStatus = try await runner.status()
        guard liveStatus.repos.contains(where: { $0.slug == "demo-repo" }) else {
            throw NSError(domain: "MCPScopeSmoke", code: 4, userInfo: [NSLocalizedDescriptionKey: "status missing adopted repo"])
        }

        // 4. The CLI reports the canonical home even when runtime state is elsewhere.
        guard liveStatus.homeDir == store.path, liveStatus.hasLegacyHome == false else {
            throw NSError(domain: "MCPScopeSmoke", code: 7, userInfo: [NSLocalizedDescriptionKey: "unexpected home or legacy status"])
        }
        let repeatPreview = try await runner.migrateHome(dryRun: true)
        guard repeatPreview.alreadyMigrated, repeatPreview.migratedFiles.isEmpty,
              repeatPreview.cleanedLegacyStubs.isEmpty, repeatPreview.skipped.isEmpty else {
            throw NSError(domain: "MCPScopeSmoke", code: 10, userInfo: [NSLocalizedDescriptionKey: "migration still pending: \(repeatPreview)"])
        }

        let doc = try await runner.doctor()
        guard doc.checks.contains(where: { $0.name == "manifest.validate" && $0.status == "ok" }) else {
            throw NSError(domain: "MCPScopeSmoke", code: 5, userInfo: [NSLocalizedDescriptionKey: "doctor missing manifest.validate ok"])
        }

        // 5. Track Only on a managed repo must name its effect and wait for a confirmation.
        let risky = try await runner.adopt(repoPath: repoDir.path, shadowOnly: true, dryRun: true)
        guard risky.risks?.map(\.code) == ["untrack"] else {
            throw NSError(domain: "MCPScopeSmoke", code: 21, userInfo: [NSLocalizedDescriptionKey: "missing untrack risk: \(risky)"])
        }
        var refused = false
        do {
            _ = try await runner.adopt(repoPath: repoDir.path, shadowOnly: true)
        } catch CLIRunnerError.executionFailed(_, let stderr) where stderr.contains("--confirm untrack") {
            refused = true
        }
        guard refused else {
            throw NSError(domain: "MCPScopeSmoke", code: 22, userInfo: [NSLocalizedDescriptionKey: "unconfirmed Track Only was not refused"])
        }

        try await checkOverviewPages(with: runner)
        let restored = try await runner.restore(backupID: backupID)
        guard !restored.restoredItems.isEmpty else {
            throw NSError(domain: "MCPScopeSmoke", code: 6, userInfo: [NSLocalizedDescriptionKey: "restore returned no restored items"])
        }

        // 6. The app's store does the same through the real CLI, first without and then with a service.
        try await checkLiveStore(runner, in: tmpDir)
        try await checkLeftovers(with: runner, in: tmpDir)
    }
}
