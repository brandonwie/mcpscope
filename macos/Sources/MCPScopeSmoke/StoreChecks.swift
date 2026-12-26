import Foundation
import MCPScopeCore
import MCPScopeUI
import Observation

// `AppStore` with `FakeBackend`. Nothing here starts a process or touches the user's state.
@MainActor
extension MCPScopeSmoke {
    static func checkStore() async throws {
        let checks: [@MainActor () async throws -> Void] = [
            checkRefresh, checkOldAnswers, checkLaunch, checkServiceThatEnds, checkFirstRun, checkSwitch, checkQuickSwitches,
            checkComputerDefaults, checkDefaultUndo, checkMixedPause, checkCommandApproval, checkSignIn, checkEvents, checkActivityLog,
            checkConnect, checkImport, checkService, checkMigration,
            checkResults, checkNotices, checkPlaces,
        ]
        for check in checks { try await check() }
    }

    private static func makeStore(_ cli: FakeBackend, daemon: FakeDaemon? = nil, host: FakeHost? = nil,
                                  defaults: UserDefaults = MemoryDefaults(), signIn: Duration = .seconds(60)) -> AppStore {
        var timing = AppStore.Timing()
        timing.poll = .milliseconds(40)
        timing.hiddenPoll = .milliseconds(40)
        timing.success = .milliseconds(500)
        timing.info = .milliseconds(500)
        timing.signIn = signIn
        return AppStore(backend: cli, daemon: daemon, host: host, preferences: AppPreferences(defaults: defaults), timing: timing)
    }

    private static func isOn(_ store: AppStore, _ server: String, _ repo: String) -> Bool? {
        store.repo(repo)?.servers.first { $0.name == server }?.enabled
    }

    // MARK: Refreshing

    static func checkRefresh() async throws {
        let cli = FakeBackend()
        let store = makeStore(cli)
        try expect(store.overall == .starting && store.repos.isEmpty, "no alarm before the first status")
        let refresh = store.refresh()
        try expect(store.isPending(.global(.refresh)), "a spinner for a refresh that the user asked for")
        await refresh.value
        try expect(!store.isPending(.global(.refresh)) && store.lastUpdated != nil && store.cliLink != nil, "a finished refresh")
        try expect(store.repos.map(\.slug) == ["docs-site", "web-app"] && store.server("notion")?.usedBy == ["docs-site", "web-app"],
                   "the repos and servers of the status")
        try expect(store.overall == .needsAttention(1), "one thing that needs the user")

        // The same answer must not redraw a view.
        let isDrawnAgain = Flag()
        withObservationTracking { _ = store.repos } onChange: { isDrawnAgain.set() }
        await store.refresh().value
        try expect(!isDrawnAgain.isSet, "no change of repos without a difference")

        cli.failures["status"] = "broken"
        await store.refresh().value
        try expect(store.loadError == "broken" && store.repos.count == 2, "the error, and still the last state")
        cli.failures = [:]
        await store.refresh().value
        try expect(store.loadError == nil, "no error after a refresh that worked")
    }

    static func checkOldAnswers() async throws {
        let cli = FakeBackend()
        let store = makeStore(cli)
        cli.revision = 5
        await store.refresh().value
        cli.failures["status"] = "broken"
        await store.refresh().value
        let before = store.lastUpdated
        cli.failures = [:]
        (cli.revision, cli.paused) = (4, ["notion"])
        await store.refresh().value
        try expect(store.server("notion")?.isPaused == false, "the newer state instead of an old answer")
        try expect(store.loadError != nil && store.lastUpdated == before, "no recovery on the strength of an older answer")
        cli.revision = 5
        await store.refresh().value
        try expect(store.server("notion")?.isPaused == true, "an answer of the same revision")
        (cli.instance, cli.revision, cli.paused) = ("second", 1, [])
        await store.refresh().value
        try expect(store.server("notion")?.isPaused == false, "revision 1 of a service that started again")
    }

    static func checkLaunch() async throws {
        let cli = FakeBackend(), daemon = FakeDaemon(cli)
        cli.isRunning = false
        cli.hasManifest = false
        daemon.isSlow = true
        let store = makeStore(cli, daemon: daemon)
        let start = store.start()
        try expect(store.overall == .starting, "starting, not stopped")
        try await eventually("the repos while the service starts") { !store.repos.isEmpty }
        try expect(store.overall == .starting && store.attention.isEmpty, "no alarm while the service starts")
        daemon.isSlow = false
        await start.value
        try expect(cli.count("init") == 1 && store.snapshot?.brokerReachable == true && store.overall == .needsAttention(1),
                   "a new manifest and a running service")
        store.stop()

        // A service that cannot start is an alarm, and one click tries again.
        (cli.isRunning, daemon.canStart) = (false, false)
        let second = makeStore(cli, daemon: daemon)
        await second.start().value
        try expect(second.overall == .stopped && second.attention.first?.action == .startService, "a stopped service")
        second.fix(second.attention[0])
        try expect(second.overall == .starting && second.isFixing(second.attention[0]), "a service that starts again")
        try await eventually("an error with the place of the log") {
            second.notices.first?.detail?.contains("/tmp/state/logs/daemon.log") == true && second.overall == .stopped
        }
        daemon.canStart = true
        await second.startService().value
        try expect(second.overall == .needsAttention(1) && second.notices.isEmpty, "a service that started after all")
        second.stop()

        // Only launchd starts a service that is registered with it.
        (cli.isRunning, cli.isInstalled, daemon.canStart) = (false, true, false)
        let third = makeStore(cli, daemon: daemon)
        await third.refresh().value
        await third.startService().value
        try expect(cli.count("restart") == 1 && third.overall == .needsAttention(1), "a background service that runs again")
    }

    /// The command line tool only knows that the service of the app does not run. The app knows why.
    static func checkServiceThatEnds() async throws {
        let reason = "It ended with this error: node (process 4242) has the address of the service."
        let ran = "mcpscope service 0.4.0 listens on http://127.0.0.1:8787\n", ended = "mcpscope: node (process 4242) has the address of the service\n"
        for (log, words) in [("", nil), (ran, nil), (ended, reason), (ran + ended, reason), (ended + ran, nil), (ended + "\n", reason),
                             ("mcpscope: node (process 4242) has the address of the service.", reason),
                             (ran + "2026/12/25 12:00:00 sync web-app: no such file\n", nil)] {
            try expect(ServiceLog.whyItEnded(log) == words, "the end of the log \(log.debugDescription): \(ServiceLog.whyItEnded(log) ?? "nothing")")
        }

        let cli = FakeBackend(), daemon = FakeDaemon(cli)
        cli.signedOut = []
        (cli.isRunning, daemon.canStart, daemon.whyItEnded) = (false, false, reason)
        let store = makeStore(cli, daemon: daemon)
        await store.start().value
        let item = store.attention.first
        try expect(item?.title == "The MCPScope service cannot start" && item?.detail == reason && item?.severity == .critical
                   && store.serviceState == .cannotStart, "the reason in the first line: \(store.attention)")
        // The user can end the other program, so Start stays.
        try expect(item?.action == .startService && item?.command == "mcpscope service install" && store.startObstacle == nil, "a button that tries again")
        await store.startService().value
        try expect(store.notices.last?.kind == .error && store.notices.last?.detail == reason, "why the click changed nothing: \(store.notices)")

        // Somebody starts the service in a terminal, and ends it there. The old reason is no news then.
        cli.isRunning = true
        await store.refresh().value
        try expect(store.overall == .fine && store.attention.isEmpty, "a service that answers")
        cli.isRunning = false
        await store.refresh().value
        try expect(store.serviceState == .notRunning && store.attention.first?.detail != reason, "no old reason: \(store.attention)")

        // The other program has ended.
        (daemon.canStart, daemon.whyItEnded) = (true, nil)
        await store.startService().value
        try expect(store.overall == .fine && store.attention.isEmpty, "a service that starts after all: \(store.attention)")
        store.stop()
    }

    static func checkFirstRun() async throws {
        let cli = FakeBackend()
        cli.on = [:]
        let store = makeStore(cli)
        await store.refresh().value
        try await eventually("the servers that the agents have") { store.imports.value != nil }
        await store.refresh().value
        try expect(cli.count("onboard") == 1, "one look at the global configs")
    }

    // MARK: Switches

    static func checkSwitch() async throws {
        let cli = FakeBackend()
        let store = makeStore(cli)
        await store.refresh().value
        let item = PendingItem.serverInRepo(server: "notion", repo: "web-app")

        cli.held = ["toggle"]
        let off = store.setServer("notion", in: "web-app", on: false)
        try expect(isOn(store, "notion", "web-app") == false && store.server("notion")?.usedBy == ["docs-site"], "the new position at once")
        try expect(store.isPending(item) && !store.isPending(.server("notion"))
            && !store.isPending(.serverInRepo(server: "linear", repo: "web-app")), "progress only on that switch")
        await store.refresh().value
        try expect(isOn(store, "notion", "web-app") == false, "the new position also after a refresh with the old state")
        cli.release()
        await off.value
        try expect(!store.isPending(item) && isOn(store, "notion", "web-app") == false && cli.on["web-app"]?["notion"] == false,
                   "a finished switch")
        try expect(store.lastSwitch?.text == "notion is off in web-app from the next session"
            && store.waitsForNewSession("notion", in: "web-app"), "a note that running sessions do not see it")
        store.undoLastSwitch()
        try expect(isOn(store, "notion", "web-app") == true && store.lastSwitch == nil, "the old position after Undo, and no second Undo")
        await store.setServer("notion", in: "web-app", on: false).value

        // An answer from before a change can arrive after it. It must not move the switch back.
        cli.held = ["status"]
        let asked = cli.count("status")
        let slow = store.refresh()
        try await eventually("a slow status") { cli.count("status") == asked + 1 }
        let again = store.setServer("notion", in: "web-app", on: true)
        try await eventually("a change during the status") { cli.on["web-app"]?["notion"] == true && store.waitsForNewSession("notion", in: "web-app") }
        let isMoved = Flag()
        withObservationTracking { _ = store.repos } onChange: { isMoved.set() }
        cli.release()
        await slow.value
        await again.value
        try expect(!isMoved.isSet && isOn(store, "notion", "web-app") == true && cli.count("status") >= asked + 2, "a second look instead of the old answer")
        await store.setServer("notion", in: "web-app", on: false).value

        // A failure takes the switch back and says why.
        cli.failures["toggle"] = "the file is in Git"
        let on = store.setServer("notion", in: "web-app", on: true)
        try expect(isOn(store, "notion", "web-app") == true && store.notices.isEmpty, "the new position, without the old notice")
        await on.value
        try expect(isOn(store, "notion", "web-app") == false && store.notices.map(\.detail) == ["The file is in Git"]
            && store.notices.first?.kind == .error, "the old position and the reason")
        try expect(store.lastSwitch?.text == "notion is off in web-app from the next session" && store.waitsForNewSession("notion", in: "web-app"),
                   "Undo for the switch before, and the note about it")
        try await Task.sleep(for: .milliseconds(800))
        try expect(store.notices.count == 1, "an error that stays")
        store.dismiss(store.notices[0])
        try expect(store.notices.isEmpty, "a dismissed error")
        cli.failures = [:]

        // A server that the repo does not have yet.
        try expect(store.availableServers(for: "web-app").map(\.name) == ["sentry"], "the servers to add")
        let add = store.setServer("sentry", in: "web-app", on: true)
        try expect(store.repo("web-app")?.servers.map(\.name) == ["linear", "notion", "playwright", "sentry"], "the new server in its place")
        await add.value
        try expect(isOn(store, "sentry", "web-app") == true, "an added server")
    }

    static func checkQuickSwitches() async throws {
        let cli = FakeBackend()
        let store = makeStore(cli)
        await store.refresh().value
        cli.held = ["toggle"]
        store.setServer("notion", in: "web-app", on: false)
        let second = store.setServer("notion", in: "web-app", on: true)
        let other = store.setServer("linear", in: "web-app", on: false)
        try expect(isOn(store, "notion", "web-app") == true && isOn(store, "linear", "web-app") == false, "the last positions at once")
        func switches() -> [String] { cli.calls.filter { $0.hasPrefix("toggle") } }
        try await eventually("the first switch") { !switches().isEmpty }
        try await Task.sleep(for: .milliseconds(50))
        try expect(switches() == ["toggle web-app notion off"], "one change at a time")
        cli.release()
        await second.value
        await other.value
        try expect(switches() == ["toggle web-app notion off", "toggle web-app notion on", "toggle web-app linear off"], "every switch, in order")
        try expect(isOn(store, "notion", "web-app") == true && isOn(store, "linear", "web-app") == false, "the last positions in the end")

        // A failure does not drop the changes behind it.
        cli.failures["kill"] = "no answer"
        store.setPaused(true, server: "linear")
        let last = store.setServer("linear", in: "web-app", on: true)
        try expect(store.server("linear")?.isPaused == true, "a paused server at once")
        await last.value
        try expect(store.server("linear")?.isPaused == false && isOn(store, "linear", "web-app") == true, "only the failed change taken back")
        cli.failures = [:]

        await store.setPaused(true, server: "notion").value
        try expect(cli.paused == ["notion"] && store.repo("docs-site")?.servers.first?.isPaused == true && store.canPause("notion"),
                   "a server that is paused in every repo")
        try expect(store.overall == .needsAttention(1) && store.command(for: .server("notion")) == "mcpscope resume notion",
                   "a pause that the user chose is no alarm")
    }

    static func checkComputerDefaults() async throws {
        let cli = FakeBackend(), store = makeStore(cli)
        cli.serverFacts["sentry"] = ["default_enabled": false, "vendors": ["claude"]]
        cli.on["docs-site"]?["sentry"] = false
        cli.on["api"] = ["sentry": true]
        cli.on["archive"] = [:]
        cli.on["mobile"] = [:]
        cli.on["gone"] = [:]
        cli.repoFacts = ["archive": ["track_only": true], "mobile": ["vendors": ["codex"]], "gone": ["path_exists": false]]
        let item = PendingItem.serverInRepo(server: "sentry", repo: "web-app")
        func row(_ repo: String) -> RepoServerRow? { store.repo(repo)?.servers.first { $0.name == "sentry" } }
        await store.refresh().value
        try expect(store.server("notion")?.defaultEnabled == nil && row("docs-site")?.inherited == false,
                   "an older server and an explicit off choice")

        cli.held = ["default"]
        let enable = store.setDefault("sentry", on: true)
        try expect(store.isPending(.server("sentry")) && store.server("sentry")?.usedBy == ["api", "web-app"]
            && row("web-app")?.inherited == true && row("web-app")?.exposure == "native"
            && row("docs-site")?.enabled == false && row("api")?.inherited == false,
                   "a native grant for the eligible repo only, with both existing choices intact")
        let override = store.setServer("sentry", in: "web-app", on: false)
        await store.refresh().value
        try expect(row("web-app")?.enabled == false && row("web-app")?.inherited == false,
                   "the queued override survives a refresh before the default is saved")
        cli.release()
        await enable.value
        await override.value
        store.undoLastSwitch()
        try expect(row("web-app")?.inherited == true, "Undo restores inheritance right away")
        try await eventually("Undo restores the inherited row in the helper") {
            !store.isPending(item) && cli.inherited.contains("web-app/sentry")
        }

        await store.inheritServer("sentry", in: "docs-site").value
        guard let docs = store.repo("docs-site"), let inherited = row("docs-site") else {
            throw Failure(description: "expected the inherited server in docs-site")
        }
        try expect(inherited.inherited == true && store.lastSwitch?.text.hasSuffix("from the next session") == true
            && store.canUseNow(inherited, in: docs), "using the default offers Undo and Use Now for new-session changes")
        store.undoLastSwitch()
        try await eventually("Undo brings the explicit off choice back") {
            !store.isPending(.serverInRepo(server: "sentry", repo: "docs-site")) && row("docs-site")?.enabled == false
        }

        cli.failures["default"] = "could not write"
        await store.setDefault("sentry", on: false).value
        try expect(store.notices.last?.kind == .error && row("web-app")?.inherited == true && store.server("sentry")?.defaultEnabled == true,
                   "a failed default restores the catalog and the inherited rows")
        try expect(store.waitsForNewSession("sentry", in: "web-app") && store.waitsForNewSession("sentry", in: "docs-site"),
                   "a failed default preserves both timing notes")
        cli.failures = [:]
        cli.outdated = "a file changed"
        await store.setDefault("sentry", on: false).value
        try expect(store.notices.last?.kind == .warning && row("web-app") == nil && row("api")?.enabled == true
            && row("docs-site")?.enabled == false, "a saved default removes only inherited rows and reports late writes")
        try expect(!store.waitsForNewSession("sentry", in: "web-app") && store.waitsForNewSession("sentry", in: "docs-site"),
                   "a default change clears the old timing only for affected repositories")
        cli.outdated = nil
        await store.setServer("sentry", in: "web-app", on: true).value
        store.undoLastSwitch()
        try await eventually("Undo follows the off default even when there was no row") {
            !store.isPending(item) && row("web-app") == nil && cli.count("toggle web-app sentry inherit") == 2
        }
        await store.setServer("sentry", in: "web-app", on: false).value
        try expect(row("web-app")?.inherited == false && !store.waitsForNewSession("sentry", in: "web-app"),
                   "pinning the current value only changes its source")
        await store.setDefault("sentry", on: true).value
        store.undoLastSwitch()
        try await eventually("Undo restores the computer default and keeps the pinned choice") {
            !store.isPending(.server("sentry")) && store.server("sentry")?.defaultEnabled == false && row("web-app")?.enabled == false
        }
    }

    static func checkDefaultUndo() async throws {
        let cli = FakeBackend(), store = makeStore(cli)
        cli.serverFacts["sentry"] = ["default_enabled": true]
        cli.on["api"] = ["sentry": true]
        cli.inherited = ["api/sentry"]
        await store.refresh().value
        await store.setServer("sentry", in: "api", on: true).value
        cli.gateway.insert("api/sentry")
        store.undoLastSwitch()
        try await eventually("Undo leaves a later Live choice alone after pinning inherited On") {
            !store.isPending(.serverInRepo(server: "sentry", repo: "api"))
                && store.repo("api")?.servers.first?.isGateway == true && store.notices.last?.kind == .warning
        }
        try expect(cli.count("toggle api sentry inherit") == 0, "Undo refused before changing the Live server")

        // Both folders missed the grant while they were away. Neither had access before this click.
        await store.setServer("sentry", in: "web-app", on: true).value
        try expect(store.waitsForNewSession("sentry", in: "web-app"), "enabling an unapplied default is a new grant")
        store.undoLastSwitch()
        try await eventually("Undo turns off the new grant in a returning folder") {
            !store.isPending(.serverInRepo(server: "sentry", repo: "web-app")) && cli.on["web-app"]?["sentry"] == false
        }
        await store.inheritServer("sentry", in: "docs-site").value
        try expect(cli.inherited.contains("docs-site/sentry"), "the returning folder receives the default")
        store.undoLastSwitch()
        try await eventually("Undo turns off access after applying a missed default") {
            !store.isPending(.serverInRepo(server: "sentry", repo: "docs-site")) && cli.on["docs-site"]?["sentry"] == false
                && !cli.inherited.contains("docs-site/sentry")
        }
    }

    static func checkMixedPause() async throws {
        let cli = FakeBackend()
        cli.serverFacts["playwright"] = ["stdio_mode": "direct", "allow_daemon_stdio": true]
        cli.on = ["web-app": ["playwright": true], "api-server": ["playwright": true]]
        cli.gateway = ["api-server/playwright"]
        let store = makeStore(cli)
        await store.refresh().value
        try expect(store.canPause("playwright"), "the service handles Live calls")
        cli.held = ["kill"]
        let pause = store.setPaused(true, server: "playwright")
        guard let web = store.repo("web-app"), let direct = web.servers.first, let live = store.repo("api-server")?.servers.first else {
            throw Failure(description: "expected both repositories")
        }
        try expect(!direct.isPaused && live.isPaused && store.state(of: direct, in: web) == nil, "only Live calls pause")
        try expect(web.whenAgentsNotice.contains("End running chats") && !web.whenAgentsNotice.contains("at once"), "direct commands stay in running chats")
        let notice = store.attention.first { $0.isPause }
        try expect(notice?.repos == ["api-server"] && notice?.detail.contains("web-app") == true
            && notice?.detail.contains("Turn it off") == true, "the pause tells how to stop direct commands")
        cli.release()
        await pause.value
    }

    static func checkCommandApproval() async throws {
        let cli = FakeBackend(), host = FakeHost()
        cli.serverFacts["playwright"] = ["env_names": ["COLOR", "REGION"]]
        let store = makeStore(cli, host: host)
        await store.refresh().value
        store.surfaceAppeared(.panel)
        try expect(store.canRunLive("playwright", in: "web-app"), "a server that can run live")
        await store.setServer("playwright", in: "web-app", on: true, exposure: .gateway).value
        try expect(store.confirmation?.command == "npx @playwright/mcp" && cli.count("toggle") == 0
            && isOn(store, "playwright", "web-app") == false, "the command, before anything runs")
        try expect(host.opened == ["window"] && store.route == .repos("web-app"), "a question in the window, not in the panel")
        store.cancelConfirmation()
        try expect(store.confirmation == nil, "a cancelled question")

        store.setServer("playwright", in: "web-app", on: true, exposure: .gateway)
        guard let question = store.confirmation else { throw Failure(description: "expected a question") }
        try expect(["web-app", "every repository", "worktree", "Servers", "COLOR", "REGION"].allSatisfy { question.message.contains($0) },
                   "the permission covers all folders and names the environment variables")
        // SwiftUI can clear the binding first, and a fast double click can accept twice.
        store.cancelConfirmation()
        store.accept(question)
        store.accept(question)
        try await eventually("a server that runs live") { cli.gateway == ["web-app/playwright"] }
        try expect(cli.calls.filter { $0.hasPrefix("toggle") } == ["toggle web-app playwright on gateway approved"], "one approved switch")

        store.surfaceAppeared(.window)
        store.surfaceDisappeared(.panel)
        host.opened = []
        store.askToSignOut(of: "notion")
        try expect(host.opened.isEmpty && store.confirmation?.isDestructive == true, "a question where the user already is")
        store.surfaceDisappeared(.window)
        try expect(store.confirmation == nil, "no question after its window closed")
    }

    static func checkSignIn() async throws {
        let cli = FakeBackend(), host = FakeHost()
        let store = makeStore(cli, host: host)
        await store.refresh().value
        try expect(store.canSignIn(to: "linear") && !store.canSignIn(to: "notion")
            && !store.canSignIn(to: "playwright"), "who can sign in")
        store.fix(store.attention[0])
        try expect(store.isFixing(store.attention[0]), "a sign-in that starts")
        try await eventually("the sign-in page") { host.opened == ["https://example.com/authorize"] }
        try await eventually("a sign-in that waits for the browser") { store.isSigningIn(to: "linear") && !store.isPending(.server("linear")) }
        try expect(cli.calls.contains("login linear"), "the name in the sign-in")
        cli.signedOut = []
        await store.refresh().value
        try expect(!store.isSigningIn(to: "linear") && store.notices.last?.text == "Signed in to linear." && store.overall == .fine, "a finished sign-in")
        try await eventually("no notice after its time") { store.notices.isEmpty }

        // The address comes from a remote server. macOS would open anything.
        (cli.signedOut, host.opened) = (["linear"], [])
        for page in ["file:///Applications/Calculator.app", "x-apple.systempreferences:", "https:", ""] {
            cli.signInPage = page
            let careful = makeStore(cli, host: host)
            await careful.refresh().value
            await careful.signIn(to: "linear").value
            try expect(host.opened.isEmpty && !careful.isSigningIn(to: "linear") && careful.notices.map(\.kind) == [.error]
                && careful.notices[0].detail == "The address of the sign-in page is not a web address.", "nothing opens for “\(page)”: \(careful.notices)")
        }
        cli.signInPage = "HTTPS://example.com/"
        let impatient = makeStore(cli, host: host, signIn: .milliseconds(100))
        await impatient.refresh().value
        await impatient.signIn(to: "linear").value
        try expect(host.opened == ["HTTPS://example.com/"], "a web page: \(host.opened)")
        try await eventually("no endless wait for the browser") { !impatient.isSigningIn(to: "linear") }

        // Some servers let everybody in. The service can learn that only when somebody wants to sign in.
        host.opened = []
        let early = makeStore(cli, host: host)
        await early.refresh().value
        (cli.signedOut, cli.open) = ([], ["linear"])
        await early.signIn(to: "linear").value
        try expect(host.opened.isEmpty && !early.isSigningIn(to: "linear")
            && early.notices.map(\.text) == ["linear needs no sign-in. Agents can use it already."], "nothing to open: \(early.notices)")
        // Such a server can still want a key for one tool. Then nobody promises that agents can use it.
        func refuse(_ call: [String: Any]) async -> [String?] {
            cli.refusedCall = ["http_status": 401, "offers_sign_in": false].merging(call) { $1 }
            await early.signIn(to: "linear").value
            return [early.notices.last?.text, early.notices.last?.detail]
        }
        var words = await refuse(["method": "tools/call", "tool": "search"])
        try expect(words == ["linear shows its tools to everybody, but it refused the tool “search” (HTTP 401).", "If this tool needs an API key, save one."],
                   "a tool with a key: \(words)")
        words = await refuse(["method": "resources/read", "http_status": 403, "offers_sign_in": true])
        try expect(words == ["linear shows its tools to everybody, but it refused the request “resources/read” (HTTP 403).", "Sign in for this request."],
                   "a request with an account: \(words)")
        cli.refusedCall = nil
        try expect(!early.canSignIn(to: "linear") && early.overall == .fine
            && early.server("linear").flatMap(early.state) == nil && early.panelLines.allSatisfy { $0.button == nil },
                   "a server without an account is just ready: \(early.panelLines)")

        // The account of a paused server is known too.
        cli.paused = ["linear", "notion"]
        cli.revision += 1
        await early.refresh().value
        try expect(early.server("linear")?.signIn == .notNeeded && early.server("notion")?.signIn == .signedIn, "what a pause hides")

        // Agents cannot use a server that is on nowhere.
        cli.on = cli.on.mapValues { $0.merging(["linear": false]) { $1 } }
        cli.revision += 1
        await early.refresh().value
        await early.signIn(to: "linear").value
        try expect(early.notices.last?.text == "linear needs no sign-in. Turn it on in a repository to use it.", "what comes next: \(early.notices)")
    }

    // MARK: The event stream

    static func checkEvents() async throws {
        let cli = FakeBackend()
        let store = makeStore(cli)
        await store.start().value
        cli.send(.hello(DaemonInfo(instanceID: "first", revision: 1)))
        try await eventually("a live connection with the recent requests") { store.connection == .live && store.activity.events.count == 1 }
        await store.refresh().value

        // Somebody changes something in a terminal, and the service reports it ten times.
        var before = cli.count("status")
        cli.paused = ["notion"]
        for revision in 2...11 {
            cli.revision = revision
            cli.send(.change(revision: UInt64(revision), topics: ["servers"]))
            try await Task.sleep(for: .milliseconds(5))
        }
        try await eventually("the change from outside") { store.server("notion")?.isPaused == true }
        try await Task.sleep(for: .milliseconds(250))
        // One is normal. A busy computer can stretch the burst beyond one debounce.
        try expect((1...3).contains(cli.count("status") - before), "few refreshes for ten events, not \(cli.count("status") - before)")

        // The refresh after our own change has read this revision already.
        await store.setPaused(false, server: "notion").value
        before = cli.count("status")
        cli.send(.change(revision: UInt64(cli.revision), topics: ["servers"]))
        try await Task.sleep(for: .milliseconds(250))
        try expect(cli.count("status") == before, "no refresh for a known revision")

        // Without the stream a timer finds the changes.
        cli.send(.interrupted("gone"))
        try await eventually("a timer") { store.connection == .polling }
        cli.paused = ["linear"]
        try await eventually("a change that the timer found") { store.server("linear")?.isPaused == true }

        cli.send(.hello(DaemonInfo(instanceID: "first", revision: UInt64(cli.revision))))
        try await eventually("a live connection again") { store.connection == .live }
        await store.refresh().value
        before = cli.count("status")
        try await Task.sleep(for: .milliseconds(150))
        try expect(cli.count("status") == before, "no timer with a live stream")

        cli.isRunning = false
        cli.send(.offline("no socket"))
        try await eventually("a stopped service") { store.connection == .offline && store.overall == .stopped }
        store.stop()

        let old = FakeBackend()
        let polling = makeStore(old)
        await polling.start().value
        old.send(.unsupported)
        try await eventually("a timer for an older CLI") { polling.connection == .polling }
        old.paused = ["notion"]
        try await eventually("a change without any event") { polling.server("notion")?.isPaused == true }
        polling.stop()
    }

    static func checkActivityLog() async throws {
        let cli = FakeBackend()
        let store = makeStore(cli)
        await store.start().value
        cli.send(.hello(DaemonInfo(instanceID: "first", revision: 1)))
        try await eventually("the recent requests") { store.activity.events.count == 1 }
        await store.refresh().value
        let isDrawnAgain = Flag()
        withObservationTracking { _ = (store.repos, store.attention, store.notices, store.lastUpdated) } onChange: { isDrawnAgain.set() }
        for second in 0..<600 {
            let time = Date(timeIntervalSince1970: 1_800_000_000 + Double(second)).formatted(.iso8601)
            let json = #"{"type":"activity","activity":{"timestamp":"\#(time)","server":"linear-id","method":"tools/call"}}"#
            guard let event = StreamEvent(jsonLine: Data(json.utf8)) else { throw Failure(description: "expected an event") }
            cli.send(event)
            cli.send(event)
        }
        try await eventually("the newest requests") { store.activity.events.count == ActivityLog.limit }
        let times = store.activity.events.map(\.time)
        try expect(times == times.sorted(by: >) && Set(store.activity.events.map(\.id)).count == ActivityLog.limit, "each request once, newest first")
        try expect(!isDrawnAgain.isSet, "no redraw of the rest of the app")
        try expect(store.serverName(for: store.activity.events[0]) == "linear", "the name of a server from its broker ID")
        store.stop()
    }

    // MARK: Setup flows

    static func checkConnect() async throws {
        let cli = FakeBackend(), host = FakeHost()
        host.folder = URL(fileURLWithPath: "/tmp/projects")
        let store = makeStore(cli, host: host)
        await store.refresh().value
        await store.chooseFolder().value
        guard let scan = store.scan.value, let repo = scan.repos.last else { throw Failure(description: "expected a scan") }
        try expect(host.opened == ["window"] && store.route == .connect && scan.repos.map(\.name) == ["api-server", "mobile-app"]
            && repo.state == .hasOwnConfig && repo.canConnect && repo.connectedSlug == nil, "two repos that can be connected")

        // A second folder ends the scan of the first one.
        cli.held = ["scan"]
        let slow = store.scan(folder: URL(fileURLWithPath: "/tmp/huge"))
        try await eventually("a running scan") { cli.count("scan /tmp/huge") == 1 }
        cli.release(keeping: ["scan"])
        let quick = store.scan(folder: URL(fileURLWithPath: "/tmp/projects"))
        await slow.value
        try expect(store.scan.isLoading && store.scan.value == scan, "the last result while the new scan runs")
        cli.release()
        await quick.value
        try expect(!store.scan.isLoading && store.scan.value == scan && store.scan.error == nil, "only the result of the last scan")

        // An effect outside of the repo needs an answer first.
        cli.risks = ["prune"]
        let item = PendingItem.repo(repo.root)
        store.surfaceAppeared(.window)
        await store.setOptions(ConnectOptions(removesGlobalEntries: true, agents: ["claude"]), of: repo).value
        guard let chosen = store.scan.value?.repos.last else { throw Failure(description: "expected a repo") }
        cli.calls = []
        let connect = store.connect(chosen)
        try expect(store.isPending(item), "progress on the repo")
        await connect.value
        guard let question = store.confirmation else { throw Failure(description: "expected a question") }
        try expect(question.title == "Also remove the global copies?" && question.button == "Connect and Remove" && question.item == item
            && question.message == "This affects prune." && store.repo("mobile-app") == nil, "the effect, before it happens")
        store.accept(question)
        try await eventually("a connected repo") { store.repo("mobile-app") != nil && !store.isPending(item) }
        let look = "adopt mobile-app plan-1 dry-run takeover prune agents=claude"
        try expect(cli.calls.filter { $0.hasPrefix("adopt mobile-app") } == [
            look, look, "adopt mobile-app plan-1 takeover prune confirm=prune agents=claude", "adopt mobile-app plan-1 dry-run takeover agents=claude",
        ], "a dry run before the question and after the answer, the accepted change, then a look at the new state")
        try expect(store.notices.first?.backupID == "backup-1" && store.scan.value?.repos.last?.connectedSlug == "mobile-app", "a backup to undo it")
        try await eventually("a new look at the other repo, because the global settings are not the same") {
            cli.calls.contains("audit /tmp/projects/api-server")
        }

        // Undo.
        await store.askToUndo(store.notices[0]).value
        guard let undo = store.confirmation else { throw Failure(description: "expected a question before the undo") }
        store.accept(undo)
        try await eventually("a repo that is gone again") { store.repo("mobile-app") == nil && cli.count("restore backup-1") == 1 }
        try await eventually("no more undo") { store.notices.allSatisfy { $0.backupID == nil } && store.scan.value?.repos.last?.connectedSlug == nil }

        // The files changed after the scan.
        guard let other = store.scan.value?.repos.first else { throw Failure(description: "expected a repo") }
        (cli.risks, cli.planSHA) = ([], "plan-2")
        await store.connect(other).value
        try expect(store.repo("api-server") == nil && store.notices.last?.kind == .warning
            && store.scan.value?.repos.first?.audit?.planSHA256 == "plan-2", "a new review instead of a change")
        await store.setOptions(ConnectOptions(readOnly: true), of: other).value
        guard let fresh = store.scan.value?.repos.first else { throw Failure(description: "expected a repo") }
        await store.connect(fresh).value
        try expect(cli.count("adopt api-server plan-2 shadow") == 1 && store.repo("api-server") != nil, "a read-only repo")

        store.askToDisconnect("api-server", removingFiles: true)
        guard let goodbye = store.confirmation else { throw Failure(description: "expected a question before the end") }
        store.accept(goodbye)
        try await eventually("a disconnected repo") { store.repo("api-server") == nil && cli.count("remove-repo api-server clean") == 1 }
    }

    static func checkImport() async throws {
        let cli = FakeBackend()
        let store = makeStore(cli)
        await store.refresh().value
        await store.loadImports().value
        func names() -> [String]? { store.imports.value?.selected.map(\.name) }
        func candidate(_ name: String) throws -> OnboardCandidate {
            guard let found = store.imports.value?.plan.candidates.first(where: { $0.name == name }) else {
                throw Failure(description: "expected \(name)")
            }
            return found
        }
        try expect(names() == ["notion", "sentry"] && store.imports.value?.isEverythingSelected == true, "only what can be imported")
        store.setImportStoresSecrets(true)
        try expect(names() == ["notion", "sentry", "github"], "also a server with a key, after the user agreed")
        store.setImportStoresSecrets(false)
        store.setImport(try candidate("figma"), selected: true)
        store.setImport(try candidate("sentry"), selected: false)
        try expect(names() == ["notion"], "no server that cannot be imported")
        await store.loadImports().value
        try expect(names() == ["notion"], "the same choices for the same list")

        // Removing global entries needs one more answer.
        store.setImportRemovesGlobalEntries(true)
        store.importSelected()
        guard let question = store.confirmation else { throw Failure(description: "expected a question") }
        try expect(cli.calls.allSatisfy { !$0.hasPrefix("import") }, "no import before the answer")
        try expect(question.title == "Add notion and remove it from your global settings?" && question.message.contains(" loses it.")
            && !question.message.contains("Local servers"), "a question about one server: \(question.message)")

        // The global configs change while the question is open.
        (cli.planSHA, cli.candidates) = ("plan-2", ["sentry"])
        store.accept(question)
        try await eventually("a new list to review") { store.imports.value?.plan.planSHA256 == "plan-2" }
        try expect(names() == [] && store.imports.value?.removesGlobalEntries == false, "the same choices, but the user must agree again")
        try await eventually("the reason") { store.notices.last?.kind == .warning }
        // The button is off until then, and the store takes no second import.
        try await eventually("the end of that import") { !store.isPending(.global(.importing)) }

        store.setImport(try candidate("sentry"), selected: true)
        (cli.importWarnings, cli.importSkips) = (["MCPScope does not keep timeout of sentry in ~/.claude.json."], ["github"])
        store.importSelected()
        try await eventually("an import") { store.notices.last?.backupID == "backup-2" }
        try expect(cli.calls.filter { $0.hasPrefix("import") } == ["import plan-1 notion prune", "import plan-2 sentry"], "the exact choices")
        try expect(store.notices.last?.kind == .warning && store.notices.last?.detail == """
            Turn it on in a repository to use it.
            MCPScope does not keep timeout of sentry in ~/.claude.json.
            MCPScope left out github.
            """, "what the list did not say before: \(store.notices)")
    }

    static func checkService() async throws {
        let cli = FakeBackend(), daemon = FakeDaemon(cli)
        let store = makeStore(cli, daemon: daemon)
        await store.refresh().value
        cli.calls = []
        func steps() -> [String] { cli.calls.filter { !["status", "activity"].contains($0) } }

        let on = store.setKeepsRunning(true)
        try expect(store.keepsRunning && store.canKeepRunning && store.overall == .starting, "the new position at once")
        await on.value
        try expect(steps() == ["stopForHandoff", "install", "ensureRunning"] && store.keepsRunning && store.notices.isEmpty,
                   "the app's service stops before the other one starts")
        cli.calls = []
        await store.restartService().value
        try expect(steps() == ["restart", "ensureRunning"], "a restart of the background service")
        cli.calls = []
        await store.setKeepsRunning(false).value
        try expect(steps() == ["uninstall", "ensureRunning after uninstall", "ensureRunning"] && !store.keepsRunning, "back to the app's service")

        // A service that somebody else started holds the socket.
        daemon.strangerHoldsSocket = true
        cli.calls = []
        await store.setKeepsRunning(true).value
        try expect(steps() == ["stopForHandoff", "ensureRunning"] && !store.keepsRunning && store.notices.last?.kind == .error
            && store.overall == .needsAttention(1), "the old state and an error")

        let link = store.setCommandLineTool(installed: true)
        try expect(store.cliLink?.installed == true, "the new position at once")
        await link.value
        try expect(cli.hasLink && store.notices.last?.detail?.contains("/tmp/bin") == true, "a hint about the PATH")

        // The cache switch goes back, because this backend cannot change it.
        let cache = store.setCachesReadOnlyResults(true)
        try expect(store.cache?.tier2Enabled == true, "the new position at once")
        await cache.value
        try expect(store.cache?.tier2Enabled == false, "the old position after a failure")
    }

    static func checkMigration() async throws {
        let cli = FakeBackend(), daemon = FakeDaemon(cli)
        cli.hasLegacyHome = true
        daemon.migrationWarning = "an old service still runs"
        let store = makeStore(cli, daemon: daemon)
        await store.refresh().value
        try expect(store.hasLegacyHome, "files of an old version")
        await store.migrateLegacyHome().value
        try expect(cli.calls.filter { ["migrate-home", "restartAfterMigration"].contains($0) } == ["migrate-home", "restartAfterMigration"]
            && !store.hasLegacyHome, "moved files, then a new start of the service")
        try expect(store.notices.last?.kind == .warning && store.notices.last?.backupID == "backup-3"
            && store.notices.last?.detail == "1 file did not move. an old service still runs", "what did not work")
    }

    static func checkResults() async throws {
        let cli = FakeBackend()
        let store = makeStore(cli)
        await store.refresh().value
        cli.held = ["doctor"]
        let health = store.loadHealth()
        try expect(store.health.isLoading && store.health.value == nil, "a first load")
        // A slow check must not hold up a switch.
        await store.setServer("notion", in: "web-app", on: false).value
        try expect(store.health.isLoading, "a switch that did not wait for the health")
        cli.release()
        await health.value
        try expect(!store.health.isLoading && store.health.value?.ok == true, "a result")
        cli.failures["doctor"] = "broken"
        await store.loadHealth().value
        try expect(store.health.error == "broken" && store.health.value?.ok == true, "the error next to the last result")

        await store.testConnection(of: "notion", in: "docs-site", includingPause: true).value
        let test = store.connectionTest(of: "notion", in: "docs-site")
        try expect(test.value?.failures == ["no answer"] && !test.isLoading && store.connectionTest(of: "notion", in: "web-app").value == nil,
                   "the test of one server in one repo")
        for code in ["files_old", "file_changed", "files_not_written"] {
            await store.testConnection(of: "linear", in: "web-app").value
            try expect(store.connectionTest(of: "linear", in: "web-app").value != nil, "a result before a file problem")
            cli.attention = [["code": code, "severity": "warning", "title": "Check the files", "repo": "web-app", "command": ""]]
            await store.refresh().value
            try expect(store.connectionTest(of: "linear", in: "web-app").value == nil, "a file problem invalidates a test")
            await store.testConnection(of: "linear", in: "web-app").value
            try expect(store.connectionTest(of: "linear", in: "web-app").value != nil, "a result during a file problem")
            cli.attention = []
            await store.refresh().value
            try expect(store.connectionTest(of: "linear", in: "web-app").value == nil
                && store.connectionTest(of: "notion", in: "docs-site").value != nil, "a repair invalidates only this repository's tests")
        }
        await store.loadVersions().value
        try expect(store.versions.error != nil && store.versions.value == nil, "an error without a result")
    }

    static func checkNotices() async throws {
        let cli = FakeBackend()
        let store = makeStore(cli)
        await store.refresh().value
        cli.failures["toggle"] = "broken"
        await store.setServer("notion", in: "web-app", on: false).value
        for name in ["linear", "notion", "playwright", "sentry"] { await store.signIn(to: name).value }
        try expect(store.notices.count == 4 && store.notices.first?.kind == .error
            && store.notices.last?.item == .server("sentry"), "the error and the newest messages")
        try await eventually("only the error in the end") { store.notices.map(\.kind) == [.error] }
    }

    static func checkPlaces() async throws {
        let cli = FakeBackend(), host = FakeHost(), defaults = MemoryDefaults()
        let store = makeStore(cli, host: host, defaults: defaults)
        try expect(store.route == .overview && store.preferences.showsMenuBarIcon, "the defaults")
        store.route = .repos("web-app")
        store.section = .servers
        store.route = .servers("notion")
        store.section = .repos
        try expect(store.route == .repos("web-app"), "a section with the item from last time")
        store.open(URL(string: "mcpscope://show/settings")!)
        try expect(host.opened == ["settings"] && store.route == .repos("web-app"), "the settings in their own window")
        store.open(URL(string: "mcpscope://toggle/notion")!)
        try expect(host.opened == ["settings", "window"] && store.route == .overview && cli.calls.isEmpty, "the overview for an unknown link")
        store.section = .servers
        store.preferences.showsMenuBarIcon = false
        await store.refresh().value

        let next = makeStore(cli, defaults: defaults)
        try expect(next.route == .servers("notion") && next.preferences.lastOpenedRepo == "web-app"
            && !next.preferences.showsMenuBarIcon, "the choices after a new start")
        try expect(store.command(for: .serverInRepo(server: "notion", repo: "web-app")) == "mcpscope off notion --repo web-app"
            && store.command(for: .server("linear")) == "mcpscope login linear"
            && store.command(for: .repo("/tmp/it's")) == #"mcpscope adopt '/tmp/it'\''s'"#, "the same in the terminal")
    }
}
