import Foundation
import MCPScopeCore
import MCPScopeUI

// Answers that come late, or not at all: while a form or a question is open, while somebody types, while the page still shows
// the state from before.
@MainActor
extension MCPScopeSmoke {
    static func checkLateAnswers() async throws {
        let checks: [@MainActor () async throws -> Void] = [
            checkUnknownService, checkSeveralQuestions, checkOldPlan, checkListAfterImport, checkDeletedSelection,
            checkBrokenSettings, checkMoveOfOldData, checkLastPause, checkLateAdd, checkSecondUndo,
        ]
        for check in checks { try await check() }
    }

    private static func store(_ cli: any Backend, daemon: FakeDaemon? = nil, host: FakeHost? = nil) async -> AppStore {
        let store = AppStore(backend: cli, daemon: daemon, host: host, preferences: AppPreferences(defaults: MemoryDefaults()))
        await store.refresh().value
        return store
    }

    /// The first look at the installed service can fail. Then nobody knows who runs the service, and that is no "the app does".
    private static func checkUnknownService() async throws {
        let cli = FakeBackend(), daemon = FakeDaemon(cli)
        (cli.isInstalled, cli.signedOut, cli.failures) = (true, [], ["service": "launchd does not answer"])
        let store = await store(cli, daemon: daemon)
        try expect(store.service == nil && store.canKeepRunning && store.overall == .fine, "a service that nobody has looked at")

        cli.calls = []
        await store.restartService().value
        let notice = store.notices.last
        try expect(notice?.text == "Could not restart the service." && notice?.detail == "launchd does not answer", "a restart that says why: \(store.notices)")
        try expect(!cli.calls.contains("stopForHandoff") && !cli.calls.contains("restart") && cli.isRunning, "no restart on a guess: \(cli.calls)")

        // The next answer comes while the person has clicked already.
        (cli.failures, cli.calls) = ([:], [])
        await store.restartService().value
        try expect(cli.calls.contains("restart") && !cli.calls.contains("stopForHandoff") && store.keepsRunning && store.notices.isEmpty,
                   "only launchd restarts its service: \(cli.calls), \(store.notices)")

        // The same for Start: launchd starts its service, and the app waits for it.
        let other = FakeBackend(), waiting = FakeDaemon(other)
        (other.isInstalled, other.isRunning, other.failures, waiting.canStart) = (true, false, ["service": "launchd does not answer"], false)
        let page = await Self.store(other, daemon: waiting)
        other.failures = [:]
        await page.startService().value
        try expect(other.calls.contains("restart") && other.isRunning && page.notices.isEmpty, "a start through launchd: \(other.calls), \(page.notices)")
    }

    /// One question after the other. Two at once would mix: macOS keeps the text of the first one and takes the button of the
    /// second one.
    private static func checkSeveralQuestions() async throws {
        let cli = FakeBackend(), store = await store(cli, host: FakeHost())
        store.surfaceAppeared(.window)
        func title() -> String { store.confirmation?.title ?? "nothing" }

        store.askToSignOut(of: "notion")
        let first = try value(of: store.confirmation)
        store.drawnQuestion = first.id
        // Two answers of the CLI come while the user reads, and one of them twice.
        for _ in 1...2 { store.askToDisconnect("docs-site", removingFiles: true) }
        await store.setServer("playwright", in: "web-app", on: true, exposure: .gateway).value
        try expect(store.confirmation?.id == first.id, "the question that the user reads: \(title())")

        store.cancelConfirmation()
        try expect(store.confirmation == nil, "nothing before the window has let go of the first question: \(title())")
        store.drawnQuestion = nil
        let second = try value(of: store.confirmation)
        try expect(second.title.contains("docs-site"), "the second question: \(title())")
        store.drawnQuestion = second.id
        store.accept(second)
        store.accept(second)
        store.drawnQuestion = nil
        try expect(store.confirmation?.command == "npx @playwright/mcp", "the third question, and none twice: \(title())")
        try await eventually("the answer to the second question") { cli.count("remove-repo docs-site clean") == 1 }
        try expect(cli.count("logout") == 0 && !cli.calls.contains { $0.hasPrefix("toggle") }, "only what the user has accepted: \(cli.calls)")

        // A closed window takes its questions with it.
        store.askToSignOut(of: "notion")
        store.surfaceDisappeared(.window)
        store.cancelConfirmation()
        try expect(store.confirmation == nil, "no question after its window has closed: \(title())")
    }

    /// An option changes what Connect does. Until the page shows that, the button of the old plan does nothing.
    private static func checkOldPlan() async throws {
        let cli = FakeBackend(), store = await store(cli)
        await store.scan(folder: URL(fileURLWithPath: "/tmp/work")).value
        func found() throws -> FoundRepo { try value(of: store.scan.value?.repos.first { $0.name == "mobile-app" }) }
        var options = try found().options
        options.readOnly.toggle()

        (cli.held, cli.calls) = (["audit"], [])
        let check = store.setOptions(options, of: try found())
        try expect(found().options == options && found().canConnect, "the new choice with the old plan")
        let click = store.connect(try found())
        try await eventually("the question what the new choice does") { !cli.calls.isEmpty }
        for _ in 0..<100 { await Task.yield() }
        try expect(!cli.calls.contains { $0.hasPrefix("adopt") } && cli.on["mobile-app"] == nil, "no repository with a plan that nobody has seen: \(cli.calls)")
        cli.release()
        await check.value
        await click.value

        cli.calls = []
        await store.connect(try found()).value
        try expect(cli.calls.contains { $0.hasPrefix("adopt mobile-app") && !$0.contains("dry-run") }, "a connection with the plan on the page: \(cli.calls)")
    }

    /// An import uses up its list. While the page still shows that one, the button of the import must not come back.
    private static func checkListAfterImport() async throws {
        let cli = FakeBackend(), store = await store(cli)
        await store.loadImports().value
        (cli.held, cli.calls, cli.candidates) = (["onboard"], [], [])
        store.importSelected()
        try await eventually("a look at the new list") { cli.calls.contains("onboard") && store.notices.last?.backupID == "backup-2" }
        for _ in 0..<200 { await Task.yield() }
        try expect(store.isPending(.global(.importing)), "no button for a list that is used up: \(cli.calls)")
        cli.release()
        try await eventually("the end of the import") { !store.isPending(.global(.importing)) }
        try expect(store.imports.value?.selected.isEmpty == true, "the new list comes with the end of the import")
    }

    /// All backups of a selection are on their way out at once. Nobody can restore or delete one of them again.
    private static func checkDeletedSelection() async throws {
        let cli = PageBackend(), time = "2026-01-02T03:04:05Z"
        cli.records = (1...3).map {
            ["id": "backup-\($0)", "kind": "connect", "created_at": time, "completed_at": time, "repo_slug": "web-app", "repo_path": "/tmp/web-app"]
        }
        let store = await store(cli)
        store.surfaceAppeared(.window)
        await store.loadBackups().value
        let all = try value(of: store.backups.value)
        func busy() -> [String] { all.map(\.id).filter { store.isPending(.backup($0)) } }

        store.askToDelete([all[0], all[1]])
        store.accept(try value(of: store.confirmation))
        try expect(busy() == ["backup-1", "backup-2"], "both go: \(busy())")
        // The person has selected everything meanwhile. The tool deletes nothing when one of the backups is gone already.
        store.askToDelete(all)
        store.accept(try value(of: store.confirmation))
        try await eventually("an empty list") { store.backups.value?.isEmpty == true && busy().isEmpty }
        try expect(cli.calls.filter { $0.hasPrefix("delete") } == ["delete backup-1 backup-2 --confirm delete", "delete backup-3 --confirm delete"], "none goes twice: \(cli.calls)")
    }

    /// Without settings that it can use, MCPScope refuses every change. Without its service it still takes most of them.
    private static func checkBrokenSettings() async throws {
        func obstacle(_ code: String, _ action: String) async -> String? {
            let cli = PageBackend()
            cli.problem = ["code": code, "action": action, "title": "This is why"]
            return await store(cli).settingsObstacle
        }
        for (code, action) in [("settings_damaged", ""), ("settings_newer", ""), ("old_data", "move_data")] {
            let found = await obstacle(code, action)
            try expect(found == "This is why.", "no change with \(code): \(found ?? "nothing")")
        }
        for (code, action) in [("service_offline", "start_service"), ("service_offline", "restart_service"), ("key_store_damaged", "")] {
            let found = await obstacle(code, action)
            try expect(found == nil, "changes with \(code): \(found ?? "nothing")")
        }
    }

    /// While the old data moves, no button may ask for it again: the second question would come after the move.
    private static func checkMoveOfOldData() async throws {
        let cli = FakeBackend()
        cli.hasLegacyHome = true
        let store = await store(cli)
        let problem: AttentionItem = try decode("""
            {"severity": "critical", "code": "old_data", "action": "move_data", "title": "", "detail": "", "command": ""}
            """)
        try expect(!store.isFixing(problem), "a button that nobody has pressed")
        cli.held = ["migrate-home"]
        let move = store.migrateLegacyHome()
        try expect(store.isFixing(problem), "no second move while the first one runs")
        cli.release()
        await move.value
        try expect(!store.isFixing(problem), "the end of the move")
    }

    /// The pointer is over the panel, so the lines keep their places. The last server that worked gets a pause there.
    private static func checkLastPause() async throws {
        let cli = FakeBackend()
        (cli.signedOut, cli.on) = ([], ["web-app": ["notion": true, "linear": false]])
        let store = await store(cli), panel = PanelModel(store: store, query: "")
        func titles() -> [String] { panel.lines.map(\.line.title) }
        panel.holdRows()
        panel.remember(panel.lines)
        try expect(titles() == ["Everything works"], "one server that works: \(titles())")

        panel.isPointerInside = true
        await store.setPaused(true, server: "notion").value
        try expect(titles() == ["notion is paused"], "nothing works any more: \(titles())")
        panel.remember(panel.lines)
        await store.setPaused(false, server: "notion").value
        try expect(titles() == ["notion works again"], "the line stays below the pointer: \(titles())")
        panel.remember(panel.lines)
        panel.isPointerInside = false
        try expect(titles() == ["Everything works"], "the header after the pointer has left: \(titles())")
    }

    /// Only the form leads to the server that it has added. When somebody has closed it before the answer came, the page stays.
    private static func checkLateAdd() async throws {
        let shelf = Shelf()
        shelf.catalog.removeAll { $0["name"] as? String == "figma" }
        let store = await shelf.open()
        store.route = .repos("web-app")
        var draft = ServerDraft()
        (draft.name, draft.address) = ("figma", "https://mcp.figma.com/mcp")
        let works = await store.addServer(draft).value
        try expect(works && store.server("figma") != nil && store.notices.last?.text == "Added figma.", "a new server: \(shelf.calls), \(store.notices)")
        try expect(store.route == .repos("web-app"), "the page where the user is by now: \(store.route)")
    }

    /// Undo needs a moment, first for the list of backups and then for the restore. A second click in that time does nothing.
    private static func checkSecondUndo() async throws {
        let cli = FakeBackend(), store = await store(cli, host: FakeHost())
        store.surfaceAppeared(.window)
        store.askToRemoveServer("notion")
        store.accept(try value(of: store.confirmation))
        try await eventually("a server that is gone") { store.notices.last?.backupID != nil && !store.isPending(.server("notion")) }
        let notice = try value(of: store.notices.last), backup = PendingItem.backup(try value(of: notice.backupID))

        cli.held = ["backups"]
        let clicks = [store.askToUndo(notice), store.askToUndo(notice)]
        try await eventually("a look at the backups") { cli.calls.contains("backups") }
        let isBusy = store.isPending(backup)
        cli.release()
        cli.held = ["backups"]
        await clicks[0].value
        try expect(isBusy && !store.isPending(backup) && store.confirmation != nil, "progress until the question is there")
        store.cancelConfirmation()
        cli.release()
        await clicks[1].value
        try expect(store.confirmation == nil, "no second question after Cancel")

        await store.askToUndo(notice).value
        cli.held = ["restore"]
        store.accept(try value(of: store.confirmation))
        try await eventually("a restore") { cli.calls.contains { $0.hasPrefix("restore") } }
        let late = store.askToUndo(notice)
        cli.release()
        await late.value
        try await eventually("the end of the restore") { !store.isPending(backup) }
        try expect(store.confirmation == nil && store.notices.last?.text == "The change is undone.", "no question about a change that is undone")
    }
}
