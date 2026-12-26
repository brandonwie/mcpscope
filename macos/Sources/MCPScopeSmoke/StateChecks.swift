import Foundation
import MCPScopeCore
import MCPScopeUI

// Answers that come in another order than the questions, work that nobody needs any more, and names that belong to something
// else by now.
@MainActor
extension MCPScopeSmoke {
    static func checkOrderOfAnswers() async throws {
        let checks: [@MainActor () async throws -> Void] = [
            checkStoppedScan, checkStoppedPlans, checkPlanFromOlderScan, checkChoiceDuringCheck, checkScanDuringChange,
            checkListFromBeforeImport, checkHealthFromBeforeTrust, checkOneLoadForMany, checkBusyService, checkStalledService, checkSetupDuringRead, checkTwoStarts,
            checkQuickModes, checkActivityRetries, checkTestBeforePauseTest, checkPauseAnswer, checkUndoOfReplacedServer, checkUndoAfterRemoval,
            checkReplacedServer, checkQuitAfterChanges, checkSlowQuit, checkQuitWithService,
            checkEndOfSession, checkManySwitches,
        ]
        for check in checks { try await check() }
    }

    private static let old = "https://notion.example/mcp", new = "https://other.example/mcp"

    private static func store(_ cli: FakeBackend, daemon: FakeDaemon? = nil, host: FakeHost? = nil,
                              defaults: UserDefaults = MemoryDefaults(), timing: AppStore.Timing = .init()) async -> AppStore {
        cli.signedOut = []
        cli.serverFacts["notion"] = ["url": old]
        let store = AppStore(backend: cli, daemon: daemon, host: host, preferences: AppPreferences(defaults: defaults), timing: timing)
        await store.refresh().value
        return store
    }

    private static func isOn(_ store: AppStore, _ server: String, _ repo: String) -> Bool? {
        store.repo(repo)?.servers.first { $0.name == server }?.enabled
    }

    /// Lets everything run that needs no answer.
    private static func settle() async { for _ in 0..<200 { await Task.yield() } }

    /// With many rows a click still shows at once, without waiting for the tool or starting a read of its own.
    private static func checkManySwitches() async throws {
        let cli = FakeBackend()
        let servers = Dictionary(uniqueKeysWithValues: (1...40).map { ("linear-\($0)", false) })
        cli.on = Dictionary(uniqueKeysWithValues: (1...50).map { ("web-app-\($0)", servers) })
        let store = await store(cli)
        let reads = cli.count("status")
        cli.held = ["toggle"]
        let first = store.setServer("linear-1", in: "web-app-1", on: true)
        let last = store.setServer("linear-40", in: "web-app-50", on: true)
        try expect(isOn(store, "linear-1", "web-app-1") == true && isOn(store, "linear-40", "web-app-50") == true
            && cli.count("status") == reads, "both switches before the first answer")
        try await eventually("the first of two switches") { cli.waits }
        try expect(cli.calls.filter { $0.hasPrefix("toggle ") }.count == 1, "one change at a time")
        cli.release()
        await first.value
        await last.value
        try expect(cli.on["web-app-50"]?["linear-40"] == true && !store.isChanging, "the last change was written")
    }

    // MARK: Connect

    /// Stop ends the search at once, and the next folder does not wait for the last one.
    private static func checkStoppedScan() async throws {
        let cli = FakeBackend(), store = await store(cli)
        cli.held = ["adopt"]
        store.scan(folder: URL(fileURLWithPath: "/tmp/first"))
        try await eventually("a plan for the first folder") { cli.calls.contains { $0.hasPrefix("adopt") } }
        store.cancelScan()
        try expect(!store.scan.isLoading, "no progress after Stop")
        store.scan(folder: URL(fileURLWithPath: "/tmp/second"))
        try await eventually("a look into the second folder") { cli.calls.contains("scan /tmp/second") }
        cli.release()
        try await eventually("the second folder") { !store.scan.isLoading }
        await settle()
        try expect(store.scan.value?.folder.path == "/tmp/second" && store.scan.error == nil, "only the second folder: \(store.scan)")

        // A change can take minutes, and a search that waits for it stops too.
        cli.held = ["toggle"]
        store.setServer("notion", in: "web-app", on: false)
        store.scan(folder: URL(fileURLWithPath: "/tmp/third"))
        store.cancelScan()
        try expect(!store.scan.isLoading, "no progress behind a change")
        cli.release()
    }

    /// Git shares the file of Claude Code, so each repository needs a second plan. Nobody makes one after Stop.
    private static func checkStoppedPlans() async throws {
        let cli = FakeBackend(), store = await store(cli)
        (cli.sharesClaudeFile, cli.held) = (true, ["adopt"])
        func plans() -> Int { cli.calls.filter { $0.hasPrefix("adopt") }.count }
        let scan = store.scan(folder: URL(fileURLWithPath: "/tmp/dev"))
        try await eventually("a plan for both repositories") { plans() == 2 }
        store.cancelScan()
        cli.release()
        await scan.value
        try expect(plans() == 2, "no further plan after Stop: \(cli.calls)")
    }

    private static func found(_ store: AppStore) throws -> FoundRepo {
        guard let repo = store.scan.value?.repos.first(where: { $0.name == "mobile-app" }) else { throw Failure(description: "expected a repo") }
        return repo
    }

    private static func choose(_ store: AppStore, _ edit: (inout ConnectOptions) -> Void) throws -> Task<Void, Never> {
        let repo = try found(store)
        var options = repo.options
        edit(&options)
        return store.setOptions(options, of: repo)
    }

    /// A plan that was asked for before a new scan of the same folder says nothing about the rows of that scan.
    private static func checkPlanFromOlderScan() async throws {
        let cli = FakeBackend(), store = await store(cli), folder = URL(fileURLWithPath: "/tmp/dev")
        await store.scan(folder: folder).value
        cli.held = ["adopt"]
        cli.calls = []
        let older = try choose(store) { $0.agents = ["claude"] }
        try await eventually("a slow plan") { cli.calls.contains { $0.hasPrefix("adopt") } }
        cli.held = []
        await store.scan(folder: folder).value
        await (try choose(store) { $0.readOnly = true }).value
        let newest = try found(store)
        try expect(newest.options.readOnly && newest.plan?.mode == "track_only", "the plan for the newest choice")
        cli.release()
        await older.value
        try expect(try found(store) == newest, "the older plan changes nothing: \(try found(store).options)")
    }

    /// The check of an older choice ends in the moment of the next click.
    private static func checkChoiceDuringCheck() async throws {
        let cli = FakeBackend(), store = await store(cli)
        await store.scan(folder: URL(fileURLWithPath: "/tmp/dev")).value
        cli.held = ["adopt"]
        cli.calls = []
        let older = try choose(store) { $0.agents = ["claude"] }
        try await eventually("a slow plan") { cli.calls.contains { $0.hasPrefix("adopt") } }
        cli.release()
        let newer = try choose(store) { $0.readOnly = true }
        await older.value
        await newer.value
        let repo = try found(store)
        try expect(repo.options.readOnly && repo.plan?.mode == "track_only" && !repo.isBeingChecked, "the last click counts: \(repo.options)")
    }

    /// Something changes while the scan makes its plans. They would name files as they were before.
    private static func checkScanDuringChange() async throws {
        let cli = FakeBackend(), store = await store(cli)
        cli.held = ["adopt"]
        let scan = store.scan(folder: URL(fileURLWithPath: "/tmp/dev"))
        try await eventually("a plan for both repositories") { cli.calls.filter { $0.hasPrefix("adopt") }.count == 2 }
        cli.planSHA = "plan-2"
        await store.setPaused(true, server: "notion").value
        cli.release()
        await scan.value
        let repo = try found(store)
        try expect(repo.audit?.planSHA256 == "plan-2" && repo.plan != nil && repo.refusal == nil, "plans of the state after it: \(repo.refusal ?? "none")")
    }

    // MARK: Lists

    /// The page has asked for the list before the import, and the answer comes after it.
    private static func checkListFromBeforeImport() async throws {
        let cli = FakeBackend(), store = await store(cli)
        await store.loadImports().value
        cli.held = ["onboard"]
        let slow = store.loadImports()
        try await eventually("a slow list") { cli.count("onboard") == 2 }
        (cli.held, cli.candidates) = ([], [])
        store.importSelected()
        try await eventually("the end of the import") { !store.isPending(.global(.importing)) && store.notices.last?.backupID == "backup-2" }
        try expect(store.imports.value?.selected.isEmpty == true, "the new list")
        cli.release()
        await slow.value
        try expect(store.imports.value?.selected.isEmpty == true, "still the new list, not \(store.imports.value?.selected.map(\.name) ?? [])")
    }

    /// Somebody says yes in Codex while the first health checks run. They still say that it does not trust the folder.
    private static func checkHealthFromBeforeTrust() async throws {
        let cli = FakeBackend(), store = await store(cli)
        cli.codexTrust["web-app"] = "not_trusted"
        await store.refresh().value
        cli.held = ["doctor"]
        let slow = store.loadHealth()
        try await eventually("slow checks") { cli.count("doctor") == 1 }
        cli.codexTrust["web-app"] = "trusted"
        await store.refresh().value
        cli.release()
        await slow.value
        try await eventually("the end of the checks") { !store.health.isLoading }
        try expect(store.health.value?.checks.isEmpty == true, "checks that know the yes: \(store.health.value?.checks.map(\.name) ?? [])")
    }

    /// A page asks again after each change. While its list still loads, one more look is enough for all of them.
    private static func checkOneLoadForMany() async throws {
        let cli = FakeBackend(), store = await store(cli)
        cli.held = ["backups"]
        store.loadBackups()
        try await eventually("a slow list") { cli.count("backups") == 1 }
        let more = (0..<5).map { _ in store.loadBackups() }
        cli.release()
        for load in more { await load.value }
        try expect(cli.count("backups") == 2 && !store.backups.isLoading && store.backups.value != nil, "one more look, not \(cli.count("backups") - 1)")
    }

    // MARK: The state

    /// The service stands still for some seconds, so the status says that it does not run. The stream of changes stays open and
    /// says nothing, also not when the service goes on.
    private static func checkStalledService() async throws {
        var timing = AppStore.Timing()
        (timing.poll, timing.hiddenPoll) = (.milliseconds(20), .milliseconds(20))
        let cli = FakeBackend(), store = await store(cli, timing: timing)
        await store.start().value
        cli.send(.hello(DaemonInfo(instanceID: "first", revision: 1)))
        try await eventually("a live connection") { store.connection == .live }
        cli.isRunning = false
        await store.refresh().value
        try expect(store.overall == .stopped && store.connection == .live, "no answer from the service: \(store.overall)")
        cli.isRunning = true
        try await eventually("a service that answers again") { store.overall == .fine }
        try await Task.sleep(for: .milliseconds(100))
        let reads = cli.count("status")
        try await Task.sleep(for: .milliseconds(100))
        try expect(cli.count("status") == reads, "no further look while the stream works")
        store.stop()
    }

    /// The service reports something new during each look at the state. A change still has an end.
    private static func checkBusyService() async throws {
        let cli = FakeBackend()
        var timing = AppStore.Timing()
        timing.debounce = .milliseconds(10)
        let store = await store(cli, timing: timing)
        await store.start().value
        cli.send(.hello(DaemonInfo(instanceID: "first", revision: 1)))
        try await eventually("a live connection") { store.connection == .live }
        cli.held = ["status"]
        let noise = Task {
            while !Task.isCancelled {
                for _ in 0..<5 {
                    cli.revision += 1
                    cli.send(.change(revision: UInt64(cli.revision), topics: ["servers"]))
                    try? await Task.sleep(for: .milliseconds(20))
                }
                cli.release(keeping: ["status"])
            }
        }
        defer {
            noise.cancel()
            cli.release()
            store.stop()
        }
        let ended = Flag(), change = store.setServer("notion", in: "web-app", on: false)
        Task {
            await change.value
            ended.set()
        }
        try await eventually("the end of a change while the service is busy") { ended.isSet }
        try expect(isOn(store, "notion", "web-app") == false && !store.isPending(.serverInRepo(server: "notion", repo: "web-app")), "a finished switch")
    }

    /// Somebody asks for the setup while an older look at it is almost done.
    private static func checkSetupDuringRead() async throws {
        let cli = FakeBackend(), store = await store(cli, daemon: FakeDaemon(cli))
        cli.held = ["service"]
        let asked = cli.count("status"), older = store.refresh()
        try await eventually("a look at the setup") { cli.count("status") == asked + 1 && cli.waits }
        cli.hasLink = true
        let newer = store.refresh()
        cli.release()
        await older.value
        await newer.value
        try expect(store.cliLink?.installed == true, "the setup after the second question")
    }

    /// The app has started its service, and a click starts the one of launchd. Only the last of both ends the wait.
    private static func checkTwoStarts() async throws {
        let cli = FakeBackend(), daemon = FakeDaemon(cli)
        (cli.isInstalled, cli.isRunning, daemon.canStart, daemon.isSlow) = (true, false, false, true)
        let store = AppStore(backend: cli, daemon: daemon, preferences: AppPreferences(defaults: MemoryDefaults()))
        let launch = store.start()
        cli.held = ["restart"]
        let click = store.startService()
        try await eventually("a start by launchd") { cli.calls.contains("restart") }
        daemon.isSlow = false
        await launch.value
        try expect(store.isServiceStarting && store.overall == .starting, "no alarm while the service starts: \(store.overall)")
        cli.release()
        await click.value
        try expect(!store.isServiceStarting && store.overall == .needsAttention(1) || store.overall == .fine, "a service that runs: \(store.overall)")
        store.stop()
    }

    // MARK: Switches and tests

    /// Somebody adds a server for new sessions and wants it live at once. The answers come one after the other.
    private static func checkQuickModes() async throws {
        let cli = FakeBackend(), store = await store(cli)
        func isLate() -> Bool { store.waitsForNewSession("sentry", in: "web-app") }
        cli.held = ["toggle"]
        store.setServer("sentry", in: "web-app", on: true)
        let live = store.setServer("sentry", in: "web-app", on: true, exposure: .gateway)
        cli.release()
        await live.value
        try expect(store.repo("web-app")?.servers.first { $0.name == "sentry" }?.isGateway == true && !isLate(), "live, and not from the next session")

        // The second one fails, so the first one counts.
        cli.gateway = []
        cli.held = ["toggle"]
        cli.calls = []
        let off = store.setServer("notion", in: "web-app", on: false)
        let other = store.setServer("notion", in: "web-app", on: true, exposure: .gateway)
        try await eventually("the first switch") { cli.calls.contains { $0.hasPrefix("toggle") } }
        cli.release(keeping: ["toggle"])
        try await eventually("the second switch") { cli.calls.filter { $0.hasPrefix("toggle") }.count == 2 }
        cli.failures["toggle"] = "the file is in Git"
        cli.release()
        await off.value
        await other.value
        try expect(isOn(store, "notion", "web-app") == false && store.waitsForNewSession("notion", in: "web-app"), "what the first switch has done")
    }

    /// Try Again twice: the first answer comes last.
    private static func checkActivityRetries() async throws {
        let cli = FakeBackend(), store = await store(cli)
        cli.held = ["activity"]
        let slow = store.loadActivity()
        try await eventually("a slow look") { cli.count("activity") == 1 }
        cli.held = []
        await store.loadActivity().value
        try expect(store.activity.hasLoaded && store.activity.error == nil && !store.activity.isLoading, "the requests")
        cli.failures["activity"] = "no answer"
        cli.release()
        await slow.value
        try expect(store.activity.error == nil, "no error of an older look: \(store.activity.error ?? "")")

        // The older answer comes first. The newer look still runs, and only that one can say that it does not work.
        (cli.held, cli.failures, cli.calls) = (["activity"], [:], [])
        let older = store.loadActivity()
        try await eventually("a slow look") { cli.count("activity") == 1 }
        cli.release(keeping: ["activity"])
        let newer = store.loadActivity()
        await older.value
        try expect(store.activity.isLoading, "progress until the newest look has ended")
        cli.failures["activity"] = "no answer"
        cli.release()
        await newer.value
        try expect(store.activity.error == "No answer" && !store.activity.isLoading, "the error of the newest look")
    }

    /// The test of a pause takes the place of a test that still runs.
    private static func checkTestBeforePauseTest() async throws {
        let cli = FakeBackend(), store = await store(cli)
        cli.held = ["verify"]
        let plain = store.testConnection(of: "notion", in: "web-app")
        try await eventually("a test") { cli.calls.contains("verify web-app notion") }
        cli.release(keeping: ["verify"])
        let pause = store.testConnection(of: "notion", in: "web-app", includingPause: true)
        await plain.value
        try expect(store.connectionTest(of: "notion", in: "web-app").isLoading, "progress until the pause test has ended")
        try await eventually("the pause test") { cli.calls.contains("verify web-app notion kill-test") }
        cli.release()
        await pause.value
        let test = store.connectionTest(of: "notion", in: "web-app")
        try expect(!test.isLoading && test.value != nil, "its result")
    }

    /// The status sees the pause while the test is running. A failure belongs to the same server, never its replacement.
    private static func checkPauseAnswer() async throws {
        for (replaced, fails) in [(false, true), (true, true), (true, false)] {
            let cli = FakeBackend(), store = await store(cli)
            cli.held = ["verify"]
            let pause = store.testConnection(of: "notion", in: "web-app", includingPause: true)
            try await eventually("a pause in progress") { cli.calls.contains("verify web-app notion kill-test") }
            cli.paused = ["notion"]
            await store.refresh().value
            cli.paused = []
            if replaced { cli.serverFacts["notion"] = ["url": new] }
            if fails { cli.failures["verify"] = "the service did not answer" }
            cli.release()
            await pause.value
            let answer = store.connectionTest(of: "notion", in: "web-app")
            try expect(!answer.isLoading && answer.value == nil && answer.error == (replaced ? nil : "The service did not answer"),
                       "the answer of a pause test, replaced: \(replaced), failed: \(fails): \(answer)")
        }
    }

    // MARK: Names of something else

    /// Another program puts a server with another address in the place of the one that the user has switched. No status has told it yet.
    private static func checkUndoOfReplacedServer() async throws {
        let news = "notion got another address in the meantime, \(new) in place of \(old), so nothing changed."
        let cases: [(what: String, act: @MainActor (AppStore) -> Task<Void, Never>, never: String)] = [
            ("a switch", { $0.setServer("notion", in: "web-app", on: false) }, "toggle web-app notion on native"),
            ("a pause", { $0.setPaused(true, server: "notion") }, "kill notion off"),
            ("an added server", { $0.setServer("sentry", in: "web-app", on: true) }, "take off web-app sentry"),
        ]
        for (what, act, never) in cases {
            let cli = FakeBackend(), store = await store(cli)
            cli.serverFacts["sentry"] = ["url": old]
            await store.refresh().value
            await act(store).value
            cli.serverFacts["notion"] = ["url": new]
            cli.serverFacts["sentry"] = ["url": new]
            store.undoLastSwitch()
            let busy = [PendingItem.server("notion")] + ["notion", "sentry"].map { .serverInRepo(server: $0, repo: "web-app") }
            try await eventually("the end of the undo of \(what)") { !busy.contains(where: store.isPending) }
            try expect(!cli.calls.contains(never), "nothing is sent about \(what): \(cli.calls)")
            try expect(store.notices.last?.kind == .warning
                       && store.notices.last?.text == news.replacingOccurrences(of: "notion got", with: what == "an added server" ? "sentry got" : "notion got"),
                       "the reason for \(what): \(store.notices)")
        }

        for removed in [true, false] {
            let cli = FakeBackend(), store = await store(cli)
            await store.setServer("notion", in: "web-app", on: false).value
            if removed { cli.on["web-app"]?["notion"] = nil } else { cli.gateway.insert("web-app/notion") }
            store.undoLastSwitch()
            try await eventually("the switch was checked again") { !store.isPending(.serverInRepo(server: "notion", repo: "web-app")) }
            try expect(cli.on["web-app"]?["notion"] == (removed ? nil : true) && !cli.calls.contains("toggle web-app notion on native"),
                       "Undo respects a removed row and a later Live choice")
        }

        // The same server is still there, and Undo works as before.
        let cli = FakeBackend(), store = await store(cli)
        await store.setServer("sentry", in: "web-app", on: true).value
        store.undoLastSwitch()
        try await eventually("a server that has left again") { cli.calls.contains("take off web-app sentry") && isOn(store, "sentry", "web-app") == nil }
    }

    /// What the app has removed itself takes everything with it that somebody could still press.
    private static func checkUndoAfterRemoval() async throws {
        let cli = FakeBackend(), store = await store(cli, host: FakeHost())
        store.surfaceAppeared(.window)
        await store.setServer("notion", in: "web-app", on: false).value
        cli.failures["toggle"] = "the file is in Git"
        await store.setServer("notion", in: "docs-site", on: false).value
        cli.failures = [:]
        try expect(store.lastSwitch != nil && store.waitsForNewSession("notion", in: "web-app") && store.notices.count == 1, "a switch, and one that failed")
        store.askToRemoveServer("notion")
        store.accept(try value(of: store.confirmation))
        try await eventually("a removed server") { store.server("notion") == nil && !store.isPending(.server("notion")) }
        try expect(store.lastSwitch == nil, "no Undo for a server that is gone: \(store.lastSwitch?.text ?? "")")
        // A new one gets the old name.
        cli.on["web-app"]?["notion"] = false
        await store.refresh().value
        try expect(!store.waitsForNewSession("notion", in: "web-app"), "nothing waits for a new session")
        try expect(!store.notices.contains { $0.kind == .error }, "no old error at the new server: \(store.notices)")
        try expect(store.notices.last?.text == "Removed notion.", "the message about the removal, with its Undo: \(store.notices)")

        await store.setServer("linear", in: "web-app", on: false).value
        store.askToDisconnect("web-app", removingFiles: false)
        store.accept(try value(of: store.confirmation))
        try await eventually("a disconnected repository") { store.repo("web-app") == nil && !store.isPending(.repo("web-app")) }
        try expect(store.lastSwitch == nil, "no Undo in a repository that is gone: \(store.lastSwitch?.text ?? "")")
    }

    /// Another program has replaced a server, and the status tells it.
    private static func checkReplacedServer() async throws {
        let cli = FakeBackend(), store = await store(cli)
        await store.setServer("notion", in: "web-app", on: false).value
        await store.testConnection(of: "notion", in: "docs-site").value
        try expect(store.connectionTest(of: "notion", in: "docs-site").value != nil && store.lastSwitch != nil, "a test and a switch")
        cli.serverFacts["notion"] = ["url": new]
        await store.refresh().value
        try expect(store.connectionTest(of: "notion", in: "docs-site").value == nil, "no result of the other server")
        try expect(store.lastSwitch == nil && !store.waitsForNewSession("notion", in: "web-app"), "nothing to take back")
    }

    // MARK: The end of the app

    /// The app ends when everything is written that the person has seen on the screen.
    private static func checkQuitAfterChanges() async throws {
        let cli = FakeBackend(), host = FakeHost(), store = await store(cli, host: host)
        let now = await store.finishChanges()
        try expect(now && host.opened.isEmpty, "nothing to wait for")

        cli.held = ["toggle"]
        store.setServer("notion", in: "web-app", on: false)
        store.setServer("linear", in: "web-app", on: false)
        let quit = Task { await store.finishChanges() }
        try await eventually("the first switch") { cli.waits }
        // The panel can open again meanwhile.
        store.setServer("playwright", in: "web-app", on: true)
        cli.release()
        let works = await quit.value
        try expect(works && cli.on["web-app"] == ["notion": false, "linear": false, "playwright": true] && host.opened.isEmpty,
                   "every switch is written: \(cli.on["web-app"] ?? [:])")

        cli.held = ["toggle"]
        store.setServer("notion", in: "web-app", on: true)
        let other = Task { await store.finishChanges() }
        try await eventually("a slow switch") { cli.waits }
        cli.failures["toggle"] = "the disk is full"
        cli.release()
        let stays = await other.value
        try expect(!stays && host.opened == ["window"] && store.notices.last?.detail == "The disk is full",
                   "the app stays and says why: \(host.opened), \(store.notices)")

        // A question changes nothing before its answer.
        (cli.failures, cli.risks, host.opened) = ([:], ["prune"], [])
        await store.scan(folder: URL(fileURLWithPath: "/tmp/dev")).value
        store.connect(try found(store))
        let third = await store.finishChanges()
        try expect(!third && store.confirmation != nil && host.opened.contains("window"), "the app stays for a question: \(host.opened)")
    }

    /// "Keep Service Running and Quit", but the service of launchd ends as soon as it starts.
    private static func checkQuitWithService() async throws {
        let cli = FakeBackend(), daemon = FakeDaemon(cli), host = FakeHost(), store = await store(cli, daemon: daemon, host: host)
        cli.held = ["install"]
        let on = store.setKeepsRunning(true), quit = Task { await store.finishChanges() }
        try await eventually("an install") { cli.calls.contains("install") }
        (cli.isInstalled, daemon.canStart) = (true, false)
        cli.failures["install"] = "the service is installed, but it does not answer"
        cli.release()
        let works = await quit.value
        await on.value
        try expect(!works && host.opened == ["window"] && store.keepsRunning && store.overall == .stopped && store.notices.last?.kind == .error,
                   "the app stays without a service: \(works), \(host.opened), \(store.overall)")

        (cli.failures, daemon.canStart, host.opened) = ([:], true, [])
        store.setKeepsRunning(true)
        let second = await store.finishChanges()
        try expect(second && host.opened.isEmpty && cli.isRunning, "a service that goes on without the app")
    }

    /// The panel closes with Quit. So after a moment the window says why the app is still there.
    private static func checkSlowQuit() async throws {
        let cli = FakeBackend(), host = FakeHost()
        var timing = AppStore.Timing()
        timing.quit = .milliseconds(20)
        let store = await store(cli, host: host, timing: timing)
        cli.held = ["toggle"]
        store.setServer("notion", in: "web-app", on: false)
        let quit = Task { await store.finishChanges() }
        try await eventually("the window") { host.opened == ["window"] }
        try expect(store.notices.map(\.text) == ["MCPScope quits as soon as your last changes are written."], "the reason: \(store.notices)")
        cli.release()
        let works = await quit.value
        try expect(works && host.opened == ["window"] && store.notices.isEmpty, "the app goes after the change")
    }

    /// The Mac shuts down and waits for nobody. The next start tells what is missing, and only once.
    private static func checkEndOfSession() async throws {
        let cli = FakeBackend(), defaults = MemoryDefaults(), store = await store(cli, defaults: defaults)
        try expect(!store.isChanging, "nothing to write")
        cli.failures["kill"] = "the disk is full"
        await store.setPaused(true, server: "linear").value
        let end = Date()
        await store.setPaused(true, server: "notion").value
        cli.outdated = "web-app: permission denied"
        await store.setServer("linear", in: "web-app", on: false).value
        cli.held = ["toggle"]
        store.setServer("notion", in: "web-app", on: false)
        try expect(store.isChanging, "a switch that is not written")
        store.stop(sessionEnded: end)

        // The first error was on the screen for the user before.
        let next = AppStore(backend: FakeBackend(), preferences: AppPreferences(defaults: defaults))
        next.start()
        try expect(next.notices.map(\.kind) == [.error] && next.notices.first?.detail
                   == "Could not pause notion.\nlinear is off in web-app, but not every config file is up to date.\nCould not turn notion off in web-app.",
                   "what the last run could not write: \(next.notices)")
        try expect(PanelModel(store: next).otherFailures.count == 1, "the panel tells it too")
        next.stop()
        let third = AppStore(backend: FakeBackend(), preferences: AppPreferences(defaults: defaults))
        third.start()
        try expect(third.notices.isEmpty, "nothing to tell: \(third.notices)")
        third.stop()
        cli.release()
    }
}
