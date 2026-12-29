import Foundation
import MCPScopeCore
import MCPScopeUI

@MainActor
extension MCPScopeSmoke {
    /// Exercise the same preview, confirmation and status refresh as the window,
    /// using the bundled tool and the throwaway project from checkLiveStore.
    static func checkLiveGlobal(_ store: AppStore, in home: URL) async throws {
        let project = home.appendingPathComponent("web-app/.mcp.json")
        let personal = home.appendingPathComponent(".claude.json")
        func text(_ url: URL) throws -> String {
            guard FileManager.default.fileExists(atPath: url.path) else { return "" }
            return try String(contentsOf: url, encoding: .utf8)
        }
        for saved in [true, false] {
            if !saved {
                await store.setServer("linear", in: "web-app", on: false).value
            }
            let before = try text(project)
            let preview = try await store.previewGlobal(server: "linear", enabled: true, agents: ["claude"])
            try expect(preview.dryRun && !preview.isBlocked && preview.planSHA256.count == 64, "usable Global preview: \(preview.blocked)")
            try expect(preview.projectOn.contains("web-app") == saved && preview.projectOff.contains("web-app") != saved,
                       "the review names the stored project choice")
            try expect(try text(project) == before && !text(personal).contains("/mcp/g/"), "review must not change settings")
            guard case .applied(let result) = await store.applyGlobal(preview: preview).value, let id = result.backupID else {
                throw Failure(description: "expected Global to apply with a backup")
            }
            try expect(store.server("linear")?.isGlobal == true, "the catalog reports Global")
            let row = store.repo("web-app")?.servers.first { $0.name == "linear" }
            try expect(row?.savedEnabled == saved && row?.coveredByGlobal == "linear", "the stored project choice survives Global")
            try expect(try !text(project).contains("linear") && text(personal).contains("/mcp/g/"), "the project entry moved to personal settings")
            await store.loadBackups().value
            try expect(store.backups.value?.first(where: { $0.id == id })?.reason == .globalServer("linear"), "a named Global backup")
            let off = try await store.previewGlobal(server: "linear", enabled: false)
            guard case .applied = await store.applyGlobal(preview: off).value else {
                throw Failure(description: "expected to restore project settings")
            }
            try expect(store.server("linear")?.isGlobal == false, "the catalog reports project scope")
            try expect(store.repo("web-app")?.servers.first { $0.name == "linear" }?.enabled == saved, "the original switch is restored")
            try expect(try text(project) == before && !text(personal).contains("/mcp/g/"), "project files restored")
        }
        await store.setServer("linear", in: "web-app", on: true).value
    }
}

@MainActor
extension MCPScopeSmoke {
    static func checkGlobalReview() async throws {
        let cli = FakeBackend()
        let store = AppStore(backend: cli, preferences: AppPreferences(defaults: MemoryDefaults()))
        cli.globalSuggestedAgents["notion"] = ["claude", "codex"]
        cli.globalProblems["sentry"] = "This agent manages its own sign-in."
        cli.globalBlockers["notion"] = [
            ["agent": "claude", "path": "/tmp/.claude.json", "reason": "Check the account.", "replace": true],
        ]
        await store.refresh().value
        guard let notion = store.server("notion") else { throw Failure(description: "missing sample catalog") }
        try expect(Set(store.initialGlobalAgents(for: notion)) == ["claude", "codex"], "use the agents suggested by the CLI")
        try expect(store.server("sentry")?.globalBlockReason != nil, "show unsupported reason")
        let blocked = try await store.previewGlobal(server: "notion", enabled: true, agents: ["claude"])
        try expect(blocked.canUnblockWithReplace && blocked.replaceableBlockers.count == 1, "personal entries require approval")
        let previousCalls = cli.calls.count
        guard case .blocked = await store.applyGlobal(preview: blocked).value else {
            throw Failure(description: "blocked Global request was submitted")
        }
        try expect(cli.calls.count == previousCalls && cli.globalServers.isEmpty, "no write before consent")
        let preview = try await store.previewGlobal(server: "notion", enabled: true, agents: ["claude"], replace: true)
        try expect(preview.files.first?.kind == .replace && !preview.isBlocked, "approved replacement is previewed")
        cli.globalPlanSHA = "updated-plan"
        guard case .stalePreview = await store.applyGlobal(preview: preview, replaceApproved: true).value else {
            throw Failure(description: "expected to review stale settings again")
        }
        try expect(cli.globalServers.isEmpty, "a stale plan must leave the old settings alone")
        let latest = try await store.previewGlobal(server: "notion", enabled: true, agents: ["claude"], replace: true)
        guard case .applied(let result) = await store.applyGlobal(preview: latest, replaceApproved: true).value else {
            throw Failure(description: "fresh approved preview should succeed")
        }
        try expect(result.backupID != nil && store.globalCatalogServers.first?.name == "notion", "active servers are first, with Undo")
        guard let repo = store.repo("web-app"), let row = repo.servers.first(where: { $0.name == "notion" }) else {
            throw Failure(description: "missing project after switching Global")
        }
        try expect(!store.hasSwitch(row, in: repo) && store.globalOwner(of: row, in: repo) == "notion", "open Global from a managed project row")
        let off = try await store.previewGlobal(server: "notion", enabled: false)
        guard case .applied = await store.applyGlobal(preview: off).value else {
            throw Failure(description: "expected Global to switch off")
        }
        try expect(cli.globalServers.isEmpty && cli.on["web-app"]?["notion"] == true, "stored switches are unchanged")

        cli.repoFacts["web-app"] = ["vendors": ["claude", "codex"]]
        cli.on["web-app"]?["notion"] = false
        cli.globalServers["notion"] = ["claude"]
        cli.signedOut = []
        cli.revision += 1
        await store.refresh().value
        guard let mixed = store.repo("web-app"), let entry = mixed.servers.first(where: { $0.name == "notion" }) else {
            throw Failure(description: "missing partially covered server")
        }
        try expect(entry.partialGlobalBy == "notion" && !entry.enabled && entry.savedEnabled == false,
                   "partial coverage keeps the project setting for other agents")
        let beforeRemoval = cli.calls.count
        await store.takeOff("notion", from: "web-app").value
        try expect(cli.calls.count == beforeRemoval && store.whyNotTested(entry) != nil, "no project action for a saved Global choice")
        cli.on = [:]
        cli.globalServers["notion"] = ["claude"]
        cli.revision += 1
        await store.refresh().value
        try expect(!store.isFirstStart && store.overviewAnswer.headline.id == "global-ready", "a Global server needs no project")
        try expect(store.panelLines.first?.detail?.contains("every folder") == true, "Global-only setup in the panel")
        try expect(store.serversToPause.map(\.name) == ["notion"], "a Global server can be paused with no projects")
        var query = ServerQuery()
        query.filter = .inUse
        try expect(store.serverRows.filter(query.matches).map(\.name) == ["notion"], "Global servers stay in the In Use filter")
        if let server = store.server("notion") {
            let controls = store.controls(of: server)
            try expect(controls.canClearCache && !controls.canTest, "cache clearing does not need a project connection")
        }
        let data = Data(#"{"kind":"restore","global_server":"notion","id":"restore","created_at":"2026-01-01T00:00:00Z","repo_slug":"","repo_path":"","items":[],"created_paths":[]}"#.utf8)
        let undo = try JSONDecoder().decode(BackupRecord.self, from: data)
        try expect(undo.reason == .restoredGlobalServer("notion") && undo.changeTitle.contains("Global"), "Undo identifies a Global change")
    }
}
