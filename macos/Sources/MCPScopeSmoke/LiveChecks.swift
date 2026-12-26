import Foundation
import MCPScopeCore
import MCPScopeUI

// `AppStore` with the real CLI and a real service, all in the temporary folder of `run()`.
@MainActor
extension MCPScopeSmoke {
    static func checkLiveStore(_ cli: CLIRunner, in home: URL) async throws {
        let root = home.appendingPathComponent("web-app"), config = root.appendingPathComponent(".mcp.json")
        _ = try await CLIRunner(binaryURL: URL(fileURLWithPath: "/usr/bin/git")).runRaw(["init", "--quiet", root.path])
        // No computer has a name that ends with ".example", so the service below calls nobody.
        let original = #"{"mcpServers": {"linear": {"type": "http", "url": "https://linear.example/mcp"}}}"#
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
        await store.connect(found).value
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
        await store.connect(again).value
        try expect(store.repo("web-app") != nil, "a repo that is connected again")
        try await checkCodexTrust(cli, store, in: home)

        // Import a server that an agent has in its global config.
        let claude = home.appendingPathComponent(".claude")
        try FileManager.default.createDirectory(at: claude, withIntermediateDirectories: true)
        try #"{"mcpServers": {"sentry": {"type": "http", "url": "https://sentry.example/mcp"}}}"#
            .write(to: claude.appendingPathComponent(".claude.json"), atomically: true, encoding: .utf8)
        await store.loadImports().value
        try expect(store.imports.value?.selected.map(\.name) == ["sentry"], "a server to import, not: \(store.imports)")
        store.importSelected()
        try await eventually("an imported server") { store.server("sentry") != nil }
        try await checkKeyInsteadOfSignIn(store)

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
                .serverInRepo(server: "linear", repo: "web-app"), .server("linear"), .repo("web-app"), .repo("/tmp/x"), .codexTrust("web-app"), .backup("x"),
                .global(.refresh), .global(.service), .global(.cache), .global(.importing), .global(.migration), .global(.configFiles),
            ]
            for command in items.compactMap(store.command) + ["mcpscope login", "mcpscope resume"] {
                _ = try await cli.runRaw(["help", String(command.split(separator: " ")[1])])
            }
        }
        // `mcpscope open` and the links of the app name the same places.
        let help = String(decoding: try await cli.runRaw(["help", "open"]), as: UTF8.self)
        let named = help.firstMatch(of: #/The sections are (.+)\./#)?.1.split(separator: #/, | and /#).map(String.init) ?? []
        try expect(Set(named) == Set(Route.Section.allCases.map(\.rawValue)), "the places of the tool: \(named)")
        try await checkLiveService(cli, store)
        try await checkWorktreeSwitches(cli, in: home)
    }

    /// Exercise the same review, confirmation and switch used in the window against a real linked checkout.
    private static func checkWorktreeSwitches(_ cli: CLIRunner, in home: URL) async throws {
        let root = home.appendingPathComponent("web-app"), checkout = home.appendingPathComponent("web-app-fix")
        let git = try CLIRunner(binaryURL: URL(fileURLWithPath: "/usr/bin/git"))
        _ = try await git.runRaw(["-C", root.path, "-c", "user.name=Example", "-c", "user.email=dev@example.com",
                                  "-c", "commit.gpgSign=false", "commit", "--quiet", "--allow-empty", "-m", "Initial"])
        _ = try await git.runRaw(["-C", root.path, "worktree", "add", "--quiet", "-b", "fix/layout", checkout.path])
        let store = AppStore(backend: cli, preferences: AppPreferences(defaults: MemoryDefaults()))
        await store.refresh().value
        let parent = try value(of: store.repo("web-app"))
        let tree = try value(of: parent.worktrees.first { $0.branch == "fix/layout" })
        try expect(tree.owner == parent.slug, "the new checkout inherits its repository")
        await store.reviewWorktree(tree, in: parent).value
        let found = try value(of: store.scan.value?.repos.first)
        try expect(found.canConnect && found.root == tree.path, "a separate worktree preview: \(found.checkError ?? found.refusal ?? "no plan")")
        await store.connect(found).value
        let question = try value(of: store.confirmation)
        try expect(question.button == "Use Separate Switches" && store.repo("web-app-fix") == nil, "the preview writes nothing")
        store.accept(question)
        try await eventually("independent switches") { store.repo("web-app-fix") != nil && !store.isPending(.repo(tree.path)) }
        await store.setServer("linear", in: "web-app-fix", on: false).value
        let repos = try await cli.status().repos
        let main = try value(of: repos.first { $0.slug == "web-app" })
        let separate = try value(of: repos.first { $0.slug == "web-app-fix" })
        try expect(main.worktrees.first { $0.path == tree.path }?.owner == separate.slug
            && main.servers.first { $0.name == "linear" }?.enabled == true
            && separate.servers.first { $0.name == "linear" }?.enabled == false, "the parent keeps its switch")

        // The parent's override and the worktree's explicit off must both survive a computer-wide change.
        await store.setDefault("linear", on: true).value
        try expect(store.server("linear")?.defaultEnabled == true
            && store.repo(separate.slug)?.servers.first { $0.name == "linear" }?.enabled == false, "the worktree keeps its explicit off")
        await store.inheritServer("linear", in: separate.slug).value
        let inherited = store.repo(separate.slug)?.servers.first { $0.name == "linear" }
        try expect(inherited?.inherited == true && inherited?.enabled == true, "the worktree follows the computer again")
        await store.setDefault("linear", on: false).value
        let final = try await cli.status().repos
        try expect(final.first { $0.slug == separate.slug }?.servers.contains { $0.name == "linear" } == false
            && final.first { $0.slug == main.slug }?.servers.first { $0.name == "linear" }?.enabled == true,
            "switching off the default keeps the parent override")
    }

    /// The tool puts a key in the place of a sign-in only when the user has agreed, and brings the sign-in back without the key.
    private static func checkKeyInsteadOfSignIn(_ store: AppStore) async throws {
        // A real sign-in needs an account. The tool also asks when the settings say how to sign in.
        try editSentry(["oauth": ["client_id": "example"]])

        let agreed = await store.storeKey("example", header: "X-Api-Key", for: "sentry", replacesSignIn: false).value
        try expect(!agreed && store.server("sentry")?.authTier == "broker" && store.notices.last?.detail?.contains("--confirm sign-in") == true,
                   "no key without a question, not: \(store.notices)")
        store.notices.last.map(store.dismiss)
        let works = await store.storeKey("example", header: "X-Api-Key", for: "sentry", replacesSignIn: true).value
        try expect(works && store.server("sentry")?.keyHeaders == ["X-Api-Key"], "a key instead of a sign-in, not: \(store.notices)")
        try await checkOtherAddress(store)
        // The help of the command also ends well, but it saves nothing.
        let hasFlagName = await store.storeKey("example", header: "-h", for: "sentry").value
        try expect(hasFlagName && store.server("sentry")?.keyHeaders.contains("-h") == true, "a header with the name of a flag, not: \(store.notices)")
        store.askToRemoveKey(of: "sentry")
        store.confirmation.map(store.accept)
        try await eventually("a server that uses a sign-in again") { store.server("sentry")?.authTier == "broker" && !store.isPending(.server("sentry")) }
    }

    /// Another program moves the server while the form for its key is open, and later while a question about it is open.
    private static func checkOtherAddress(_ store: AppStore) async throws {
        let old = "https://sentry.example/mcp", new = "https://other.example/mcp", form = store.seen(.server("sentry"))
        try editSentry(["url": new])
        let works = await store.storeKey("example", header: "X-Api-Key", for: "sentry", seen: form).value
        try expect(!works && store.notices.last?.text == "sentry got another address in the meantime, \(new) in place of \(old), so nothing changed. "
            + "If the key is for the new one, save it again.", "no key for another address, not: \(store.notices)")
        store.notices.last.map(store.dismiss)

        store.askToRemoveServer("sentry")
        try editSentry(["url": old])
        store.confirmation.map(store.accept)
        try await eventually("the question again") { store.confirmation != nil }
        try expect(store.confirmation?.message.hasPrefix("sentry got another address in the meantime, \(old) in place of \(new), so nothing changed.\n\n") == true
            && store.server("sentry")?.url == old, "a server that is still there: \(String(describing: store.confirmation))")
        store.cancelConfirmation()
        try await eventually("the end of the change") { !store.isPending(.server("sentry")) }
    }

    /// Changes the settings file as another program does it.
    private static func editSentry(_ facts: [String: Any]) throws {
        let manifest = URL(fileURLWithPath: ProcessInfo.processInfo.environment["MCPSCOPE_MANIFEST"] ?? "")
        var settings = try JSONSerialization.jsonObject(with: Data(contentsOf: manifest)) as? [String: Any] ?? [:]
        var servers = settings["servers"] as? [String: [String: Any]] ?? [:]
        servers["sentry"]?.merge(facts) { $1 }
        settings["servers"] = servers
        // The tool looks for secrets in the text of the file, and there a reference to a key has plain slashes.
        try JSONSerialization.data(withJSONObject: settings, options: [.prettyPrinted, .withoutEscapingSlashes]).write(to: manifest)
    }

    private static func checkLiveService(_ cli: CLIRunner, _ store: AppStore) async throws {
        let service = try startService(cli)
        defer { service.stop() }
        try await eventually("a running service") { FileManager.default.fileExists(atPath: service.socket) }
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
        // Deleting a backup changes no settings, but the open list must still hear about it.
        await store.loadBackups().value
        let backup = try value(of: store.backups.value?.first { $0.onlyCopyOf.isEmpty })
        store.route = .backups(backup.id)
        _ = try await cli.deleteBackups(ids: [backup.id])
        try await eventually("a backup deleted in the terminal") { store.backups.value?.contains { $0.id == backup.id } == false }

        let repo = try value(of: store.repo("web-app"))
        let again = try await cli.adopt(repoPath: try value(of: repo.absPath), agents: repo.vendors, takeoverForeign: true)
        let newID = try value(of: again.backupID)
        try await eventually("a backup from reconnecting in the terminal") { store.backups.value?.first?.id == newID }

        // Another process changes something, and the app shows it.
        var begin = ContinuousClock.now
        _ = try await cli.toggle(repo: "web-app", server: "linear", enabled: false)
        try await eventually("a switch from the terminal") { store.repo("web-app")?.servers.first?.enabled == false }
        _ = try await cli.setKill(server: "linear", killed: true)
        try await eventually("a pause from the terminal") { store.server("linear")?.isPaused == true }
        print("MCPScopeSmoke: two changes from the terminal were in the store after \(ContinuousClock.now - begin)")
        // Even a default that does not change the repository's explicit off must reach the app.
        _ = try await cli.setDefault(server: "linear", enabled: true)
        try await eventually("a computer default from the terminal") { store.server("linear")?.defaultEnabled == true }
        try expect(store.repo("web-app")?.servers.first?.enabled == false && store.server("linear")?.isPaused == true,
                   "neither an explicit off nor a pause is lost")
        await store.setDefault("linear", on: false).value
        try expect(try await cli.status().catalog.first { $0.name == "linear" }?.defaultEnabled == false,
                   "the default set in the app reaches the terminal")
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

        let running = try await listeners()
        try expect(running == 1, "one listener, not \(running)")
        store.stop()
        for _ in 0..<100 {
            if try await listeners() == 0 { return }
            try await Task.sleep(for: .milliseconds(50))
        }
        try expect(false, "no listener after the store stopped")
    }

    /// The number of `mcpscope events` processes that this test has started and that still run.
    private static func listeners() async throws -> Int {
        let list = try await CLIRunner(binaryURL: URL(fileURLWithPath: "/bin/ps")).runRaw(["-axo", "ppid=,args="])
        return String(decoding: list, as: UTF8.self).split(separator: "\n").filter {
            $0.contains(" events --json ") && $0.split(separator: " ").first == "\(getpid())"
        }.count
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
