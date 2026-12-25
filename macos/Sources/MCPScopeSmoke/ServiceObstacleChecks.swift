import Foundation
import MCPScopeCore
import MCPScopeUI

// What keeps the service from starting, and what each page says and offers then. The words are those of the command line tool.
@MainActor
extension MCPScopeSmoke {
    static func checkServiceObstacles() async throws {
        try await checkDamagedKeyStore()
        try await checkNewerSettings()
        try await checkLostProgram()
    }

    /// A page store with one problem, after every check has ended once.
    private static func store(_ cli: PageBackend, daemon: FakeDaemon? = nil) async -> AppStore {
        let store = await makePageStore(cli, daemon: daemon)
        await store.loadHealth().value
        await store.loadAudit().value
        return store
    }

    private static let move = "mv ~/.mcpscope/vault ~/.mcpscope/vault-damaged"

    private static func checkDamagedKeyStore() async throws {
        let cli = PageBackend()
        let reason = "The key store in ~/.mcpscope/vault is damaged, or the key beside it is another one"
        let way = "Put back a copy of it if you have one. If not, move it away, restart the service, and sign in to your servers again"
        cli.state.isRunning = false
        cli.problem = ["code": "key_store_damaged", "title": "MCPScope cannot open its key store",
                       "detail": "\(reason). The service does not start without it. \(way).", "command": move]
        cli.checks = [("vault.open", "fail", "x", "\(reason), so the service does not start.", "\(way): \(move)"),
                      ("broker.health", "warn", "x", "The service is not running.", "Open the MCPScope app, or run: mcpscope service install")]
        let store = await store(cli)
        let finding = store.healthSummary.findings
        try expect(finding.map(\.title) == ["MCPScope cannot open its key store"] && finding[0].button == nil && finding[0].command == move,
                   "the reason once, with the command, and no button that starts the service: \(finding)")
        try expect(store.startObstacle != nil && store.problemHidingServers == nil && !store.isFirstStart, "the settings are still there")

        let panel = store.panelLines
        try expect(panel.map(\.title) == ["The key store does not open"] && panel[0].button == "Show Details", "short words for the panel: \(panel)")
        let note = ServiceNote(store.service, overall: store.overall, obstacle: store.startObstacle)
        try expect(note.repair == .showDetails && note.text == "The service cannot start. MCPScope cannot open its key store.", "no start from the settings: \(note)")
        let can = try store.controls(of: value(of: store.server("notion")))
        try expect(can.key != nil && can.keyObstacle == "MCPScope cannot open its key store.", "no form for a key that MCPScope could not save: \(can)")

        // The service has the keys in its memory, so it still runs. Only the check has looked at the file.
        (cli.state.isRunning, cli.problem) = (true, nil)
        cli.state.signedOut = []
        cli.state.revision += 1
        await store.refresh().value
        try expect(try store.controls(of: value(of: store.server("notion"))).keyObstacle == nil, "a key again")
        let found = store.healthSummary.findings
        try expect(found.map(\.title) == ["MCPScope cannot open its key store"] && found[0].glyph == .critical && found[0].command == move
            && found[0].detail == "\(reason), so the service does not start.\n\(way): \(move)", "the same words from the check: \(found)")
    }

    private static func checkNewerSettings() async throws {
        let cli = PageBackend()
        (cli.state.isRunning, cli.state.on) = (false, [:])
        cli.problem = ["code": "settings_newer", "title": "These settings are from a newer MCPScope", "detail": "Open the newer one again, or update this one."]
        cli.checks = [("manifest.validate", "fail", "x", "MCPScope's settings file ~/.mcpscope/manifest.json is from a newer MCPScope.",
                       "Open the newer one again, or update this one. Nothing is lost.")]
        let store = await store(cli)
        let finding = store.healthSummary.findings
        try expect(finding.map(\.title) == ["These settings are from a newer MCPScope"] && finding[0].button == nil && finding[0].command?.isEmpty != false,
                   "one line, and nothing to click, because only another version helps: \(finding)")
        try expect(!store.isFirstStart && store.startObstacle != nil, "a newer MCPScope has the repositories")
        try expect(store.panelLines.map(\.title) == ["The settings are from a newer version"], "short words for the panel: \(store.panelLines)")
    }

    /// The service still runs, but it could not start again.
    private static func checkLostProgram() async throws {
        let cli = PageBackend(), daemon = FakeDaemon(cli.state)
        cli.state.signedOut = []
        cli.checks = [("service.program", "warn", "missing: /tmp/mcpscope",
                       "The service does not start again after a restart of this computer, because its program is gone: /tmp/mcpscope.",
                       "Repair it with: mcpscope service install")]
        let store = await store(cli, daemon: daemon)
        let finding = store.healthSummary.findings
        try expect(finding.map(\.button) == ["Repair"] && finding[0].detail == "/tmp/mcpscope" && finding[0].command == "mcpscope service install", "a repair: \(finding)")
        cli.checks = []
        cli.state.calls = []
        await store.repairService().value
        try await eventually("a page without the problem") { store.healthSummary.findings.isEmpty }
        try expect(cli.state.calls.contains("install"), "the entry of the service with the program of this app: \(cli.state.calls)")

        // Without a service of its own the app can only say what helps.
        daemon.supportsLaunchAgent = false
        cli.checks = [("service.program", "warn", "missing: /tmp/mcpscope", "Its program is gone: /tmp/mcpscope.", "Repair it with: mcpscope service install")]
        await store.loadHealth().value
        let words = store.healthSummary.findings
        try expect(words.map(\.button) == [nil] && words[0].command == "mcpscope service install", "a command instead of the button: \(words)")
    }
}
