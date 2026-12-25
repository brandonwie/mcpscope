import Foundation
import MCPScopeCore
import MCPScopeUI

// `AppStore` with the real CLI and a real service, all in the temporary folder of `run()`.
@MainActor
extension MCPScopeSmoke {
    static func checkLiveStore(_ cli: CLIRunner, in home: URL) async throws {
        let root = home.appendingPathComponent("web-app"), config = root.appendingPathComponent(".mcp.json")
        _ = try await CLIRunner(binaryURL: URL(fileURLWithPath: "/usr/bin/git")).runRaw(["init", "--quiet", root.path])
        let original = #"{"mcpServers": {"linear": {"type": "http", "url": "https://mcp.linear.app/mcp"}}}"#
        try original.write(to: config, atomically: true, encoding: .utf8)
        func isConnectedInFile() throws -> Bool { try String(contentsOf: config, encoding: .utf8).contains("/r/web-app/") }

        let store = AppStore(backend: cli, preferences: AppPreferences(defaults: MemoryDefaults()))
        await store.refresh().value
        try expect(store.loadError == nil && store.overall == .stopped, "a readable state without a service, not \(store.loadError ?? "")")

        // Connect a repo and undo it, as the window does.
        await store.scan(folder: root).value
        guard let found = store.scan.value?.repos.first, store.scan.value?.repos.count == 1 else {
            throw Failure(description: "expected one repo in the scan: \(store.scan)")
        }
        try expect(found.name == "web-app" && found.canConnect && found.state == .hasOwnConfig, "a repo with its own config")
        await store.connect(found, options: found.suggestedOptions).value
        try expect(store.repo("web-app")?.servers.map(\.name) == ["linear"], "a connected repo, not: \(store.notices)")
        try expect(try isConnectedInFile() && store.scan.value?.repos.first?.connectedSlug == "web-app", "a config file that points at MCPScope")
        guard let notice = store.notices.first(where: { $0.backupID != nil }) else { throw Failure(description: "expected an undo") }
        await store.loadBackups().value
        guard let backup = store.backups.value?.first(where: { $0.id == notice.backupID }) else { throw Failure(description: "expected a backup") }
        try expect(backup.reason == .connectedRepo("web-app") && backup.date != nil && backup.restoredDate == nil
            && backup.configFiles.contains { $0.hasSuffix("/web-app/.mcp.json") }, "a backup of the config file, not \(backup)")
        await store.askToUndo(notice).value
        guard let undo = store.confirmation else { throw Failure(description: "expected a question") }
        try expect(undo.title == "Undo connecting web-app?" && undo.button == "Undo", "a question that names the change, not \(undo.title)")
        store.accept(undo)
        try await eventually("a repo as it was before") { store.repo("web-app") == nil && !store.isPending(.backup(backup.id)) }
        try expect(try String(contentsOf: config, encoding: .utf8) == original, "the original config file")
        await store.loadBackups().value
        try expect(store.backups.value?.first { $0.id == backup.id }?.restoredDate != nil, "a restored backup")
        guard let again = store.scan.value?.repos.first else { throw Failure(description: "expected a repo") }
        await store.connect(again, options: again.suggestedOptions).value
        try expect(store.repo("web-app") != nil, "a repo that is connected again")

        // Import a server that an agent has in its global config.
        let claude = home.appendingPathComponent(".claude")
        try FileManager.default.createDirectory(at: claude, withIntermediateDirectories: true)
        try #"{"mcpServers": {"sentry": {"type": "http", "url": "https://mcp.sentry.dev/mcp"}}}"#
            .write(to: claude.appendingPathComponent(".claude.json"), atomically: true, encoding: .utf8)
        await store.loadImports().value
        try expect(store.imports.value?.selected.map(\.name) == ["sentry"], "a server to import, not: \(store.imports)")
        store.importSelected()
        try await eventually("an imported server") { store.server("sentry") != nil }

        // Without a service a switch still works, for new sessions.
        await store.setServer("linear", in: "web-app", on: false).value
        let row = try await cli.status().repos.first { $0.slug == "web-app" }
        try expect(row?.servers.first?.enabled == false && store.server("linear")?.usedBy == [], "a switch that the CLI sees")
        await store.setServer("linear", in: "web-app", on: true).value

        await store.loadVersions().value
        if store.versions.value?.cliVersion == nil {
            print("MCPScopeSmoke: this CLI has no `version --json`, checked with a fixture only")
        }
        if store.snapshot?.cliVersion == nil {
            print("MCPScopeSmoke: this CLI has no 0.4 status fields, checked with a fixture only")
        } else {
            let repo = store.repo("web-app"), item = store.attention.first
            try expect(repo?.pathExists == true && repo?.absPath?.hasSuffix("/web-app") == true, "the 0.4 fields of a repo")
            try expect(item?.code == "service_offline" && item?.severity == .critical && item?.command.isEmpty == false, "a stopped service")
            // "Copy Command" must not teach a command that does not exist.
            let items: [PendingItem] = [
                .serverInRepo(server: "linear", repo: "web-app"), .server("linear"), .repo("web-app"), .repo("/tmp/x"), .backup("x"),
                .global(.refresh), .global(.service), .global(.cache), .global(.importing), .global(.migration), .global(.configFiles),
            ]
            for command in items.compactMap(store.command) + ["mcpscope login", "mcpscope resume"] {
                _ = try await cli.runRaw(["help", String(command.split(separator: " ")[1])])
            }
        }
        try await checkLiveService(cli, store)
    }

    private static func checkLiveService(_ cli: CLIRunner, _ store: AppStore) async throws {
        let service = try startService(cli)
        defer { service.stop() }
        try await eventually("a running service") { FileManager.default.fileExists(atPath: service.socket) }
        let others = try await listeners(of: cli)
        store.surfaceAppeared(.window)
        await store.start().value
        defer { store.stop() }
        try expect(store.snapshot?.brokerReachable == true, "a service that answers")
        let requests = try await cli.activity()
        try expect(requests.isEmpty, "no requests yet")

        try await eventually("an answer about the event stream") { store.connection != .connecting }
        guard store.connection == .live else {
            var events: [StreamEvent] = []
            for await event in cli.events() { events.append(event) }
            try expect(store.connection == .polling && events == [.unsupported], "a timer instead of the event stream")
            print("MCPScopeSmoke: this CLI has no event stream, checked with a script only")
            return
        }
        // Another process changes something, and the app shows it.
        var begin = ContinuousClock.now
        _ = try await cli.toggle(repo: "web-app", server: "linear", enabled: false)
        try await eventually("a switch from the terminal") { store.repo("web-app")?.servers.first?.enabled == false }
        _ = try await cli.setKill(server: "linear", killed: true)
        try await eventually("a pause from the terminal") { store.server("linear")?.isPaused == true }
        print("MCPScopeSmoke: two changes from the terminal were in the store after \(ContinuousClock.now - begin)")
        // The app changes something, and the terminal shows it.
        await store.setPaused(false, server: "linear").value
        await store.setServer("linear", in: "web-app", on: true).value
        let status = try await cli.status()
        try expect(status.catalog.first { $0.name == "linear" }?.killed == false && status.repos.first?.servers.first?.enabled == true
            && status.instanceID == store.snapshot?.instanceID, "the same state in the terminal")

        service.stop()
        begin = .now
        try await eventually("a stopped service") { store.connection == .offline && store.overall == .stopped }
        let next = try startService(cli)
        defer { next.stop() }
        try await eventually("a service that is back") { store.connection == .live && store.snapshot?.brokerReachable == true }
        try expect(store.snapshot?.instanceID != status.instanceID, "a new instance of the service")
        print("MCPScopeSmoke: the store found the new service after \(ContinuousClock.now - begin)")

        let running = try await listeners(of: cli)
        try expect(running == others + 1, "one listener, not \(running - others)")
        store.stop()
        for _ in 0..<100 {
            if try await listeners(of: cli) == others { return }
            try await Task.sleep(for: .milliseconds(50))
        }
        try expect(false, "no listener after the store stopped")
    }

    /// The number of `mcpscope events` processes on this Mac. The app of a developer can have one too.
    private static func listeners(of cli: CLIRunner) async throws -> Int {
        let list = try await CLIRunner(binaryURL: URL(fileURLWithPath: "/bin/ps")).runRaw(["-axo", "args="])
        let command = "/\(cli.binaryURL.lastPathComponent) events --json"
        return String(decoding: list, as: UTF8.self).split(separator: "\n").filter { $0.contains(command) }.count
    }

    private struct Service {
        let process: Process
        let input: Pipe
        let socket: String

        func stop() {
            try? input.fileHandleForWriting.close()
            process.waitUntilExit()
        }
    }

    /// Starts `mcpscope serve` on a free port. `read` ends together with this test, also after a crash,
    /// so that the service never stays behind.
    private static func startService(_ cli: CLIRunner) throws -> Service {
        let state = ProcessInfo.processInfo.environment["MCPSCOPE_STATE_DIR"] ?? ""
        let service = Service(process: Process(), input: Pipe(), socket: "\(state)/run/mcpscope.sock")
        service.process.executableURL = URL(fileURLWithPath: "/bin/sh")
        service.process.arguments = ["-c", #""$@" >"$MCPSCOPE_STATE_DIR/serve.log" 2>&1 & read -r _; kill $!; wait"#,
                                     "sh", cli.binaryURL.path, "serve", "--listen", "127.0.0.1:0"]
        service.process.standardInput = service.input
        try service.process.run()
        return service
    }
}
