import Foundation
import MCPScopeCore
import MCPScopeUI

// What the panel says, finds and does with a key. Nothing here draws a view.
@MainActor
extension MCPScopeSmoke {
    static func checkPanel() async throws {
        try checkHangulKeys()
        try checkSearchScores()
        try checkPlacesOfRows()
        try checkHeldLines()
        let checks: [@MainActor () async throws -> Void] = [
            checkPanelLines, checkPanelWords, checkLostState, checkSolvedLines, checkOldErrors, checkPauseLine,
            checkRepoSummaries, checkPanelContent, checkScopeSwitches, checkDamagedSettings, checkPanelSearch, checkSearchWithoutSwitch,
            checkPanelKeys, checkHeldKeys, checkKeyboardOnButton, checkSpokenHighlight, checkUseNow, checkFailedUseNow,
            checkFailedSwitch, checkLeavingThePanel,
        ]
        for check in checks { try await check() }
    }

    private static func makePanel(_ cli: FakeBackend, open repo: String? = "web-app", query: String = "",
                                  isRead: Bool = true) async -> (panel: PanelModel, store: AppStore, host: FakeHost) {
        let host = FakeHost()
        let store = AppStore(backend: cli, host: host, preferences: AppPreferences(defaults: MemoryDefaults()))
        store.preferences.lastOpenedRepo = repo
        if isRead { await store.refresh().value }
        let panel = PanelModel(store: store, query: query)
        panel.holdRows()
        return (panel, store, host)
    }

    // MARK: Without a store

    static func checkHangulKeys() throws {
        for (typed, meant) in [("햐소ㅕㅠ", "github"), ("ㅣㅑㅜㄷㅁㄱ", "linear"), ("ㅜㅐ샤ㅐㅜ", "notion"), ("ㄴ두ㅅ교", "sentry"), ("릴", "flf"),
                               ("닭 과 까 왜", "ekfr rhk Rk dho"), ("web-app 2", "web-app 2"), ("", "")] {
            try expect(HangulKeys.latin(typed) == meant, "\(typed) is \(meant) on a Latin keyboard, not \(HangulKeys.latin(typed))")
            try expect(HangulKeys.latin(typed.decomposedStringWithCanonicalMapping) == meant, "the same for single letters of \(typed)")
        }
    }

    static func checkSearchScores() throws {
        func score(_ text: String, _ server: String, in repo: String = "web-app") -> Int { ServerSearch(text).score(server: server, repo: repo) ?? 0 }
        try expect(score("notion", "notion") > score("notion", "notion-calendar"), "the whole name before a longer one")
        try expect(score("ana", "analytics") > score("ana", "google-analytics"), "the beginning of the name before the beginning of a word")
        try expect(score("ana", "google_analytics") > score("ana", "banana"), "the beginning of a word before any other place")
        try expect(score("web", "web-search", in: "docs") > score("web", "github", in: "web-app"), "a server before a repository")
        try expect(score("github web", "github") > 0 && score("WEB  Git", "github") > 0, "words for both names, in any order")
        try expect(score("github docs", "github") == 0 && score("githubs", "github") == 0, "every word must fit")
        try expect(score("햐소 ㅈㄷㅠ", "github") > 0, "words from a Korean keyboard")
    }

    private static func repo(_ slug: String, _ servers: [String], _ more: String = "") throws -> RepoRow {
        let rows = servers.map { #"{"name":"\#($0)","transport":"http","auth_tier":"broker","enabled":true,"broker_alive":true,"killed":false}"# }
        return try decode(#"{"slug":"\#(slug)","path":"/tmp/\#(slug)","vendors":["claude"],"servers":[\#(rows.joined(separator: ","))]\#(more)}"#)
    }

    static func checkPlacesOfRows() throws {
        let places = PanelOrder([try repo("api", ["b", "d"]), try repo("docs", []), try repo("web", ["a"])], first: "web")
        let now = [try repo("api", ["a", "b", "c", "d"]), try repo("cli", []), try repo("web", [])]
        try expect(places.arrange(now).map(\.slug) == ["web", "api", "cli"], "the last opened repo on top, and a new one at the end")
        try expect(places.servers(of: now[0]).map(\.name) == ["b", "d", "a", "c"], "new servers below the others")
        try expect(places.had("b", in: "api") && !places.had("a", in: "api") && !places.had("a", in: "cli"), "what was there at the opening")
    }

    static func checkHeldLines() throws {
        func line(_ id: String, _ severity: AttentionItem.Severity = .warning) -> PanelLine {
            let problem = AttentionItem(code: "x", severity: severity, title: id, detail: "", server: id, command: "")
            return PanelLine(id: id, glyph: .problem, title: id, problem: problem, button: "Repair")
        }
        let fine = PanelLine(id: "fine", glyph: .fine, title: "fine"), starting = PanelLine(id: "starting", glyph: .working, title: "starting")
        func next(_ now: [PanelLine], after shown: [HeldLine], isHeld: Bool = true, expected: String = "", keeps: Bool = true) -> [HeldLine] {
            HeldLine.next(now, after: shown, isHeld: isHeld, isExpected: { $0.id == expected }, solved: { old in
                var words = old
                (words.title, words.button) = (old.id + " works again", nil)
                return keeps ? words : nil
            })
        }
        func words(_ lines: [HeldLine]) -> [String] { lines.map(\.line.title) }

        let shown = next([line("a"), line("b")], after: [])
        try expect(words(shown) == ["a", "b"] && shown.allSatisfy { $0.solvedFrom == nil }, "the lines as they are at the opening")
        let solved = next([line("b"), line("c")], after: shown)
        try expect(words(solved) == ["a works again", "b"] && solved[0].solvedFrom == line("a"), "a solved line stays, and a new one waits")
        try expect(next([line("b"), line("c")], after: solved) == solved, "nothing moves when nothing changes")
        try expect(words(next([line("a"), line("b")], after: solved)) == ["a", "b"], "a problem that is back")
        try expect(words(next([line("b"), line("c")], after: solved, isHeld: false)) == ["b", "c"], "everything settles when the pointer leaves")
        try expect(words(next([fine], after: solved)) == ["a works again", "b works again"], "everything is solved")
        try expect(words(next([fine, line("p", .info)], after: next([fine], after: []), expected: "p")) == ["fine", "p"], "a line that the user wanted")
        try expect(words(next([line("p", .info), line("r", .info)], after: next([fine, line("r", .info)], after: []), expected: "p")) == ["p", "r"],
                   "a line in the place of the headline that is wrong now, so that nothing below it moves")
        try expect(words(next([line("a")], after: next([fine], after: []))) == ["fine"], "a new problem waits under the pointer")
        try expect(words(next([line("b")], after: shown, keeps: false)) == ["b"], "a line that should not stay")
        try expect(words(next([fine], after: next([line("a")], after: []), keeps: false)) == ["fine"], "never an empty header")
        try expect(words(next([starting], after: shown)) == ["starting"] && words(next([line("a")], after: next([starting], after: []))) == ["a"],
                   "a state of the service shows at once, and its end too")
        try expect(words(next([line("s", .critical)], after: shown)) == ["s"], "a stopped service shows at once")
    }

    // MARK: The lines at the top

    static func checkPanelLines() async throws {
        let cli = FakeBackend()
        let (panel, store, _) = await makePanel(cli)
        try expect(panel.lines.map(\.line.detail) == ["web-app can’t use it."] && panel.lines[0].line.addition != nil, "who misses the server")
        cli.on["docs-site"]?["linear"] = true
        cli.signedOut = ["linear", "notion"]
        await store.refresh().value
        try expect(panel.lines.map(\.line.detail) == Array(repeating: "docs-site and web-app can’t use it.", count: 2)
            && panel.lines[0].line.addition == nil, "two problems")

        // A lot is wrong at once.
        for number in 1...8 { cli.on["web-app"]?["server-\(number)"] = true }
        cli.signedOut = Set((1...8).map { "server-\($0)" })
        await store.refresh().value
        try expect(panel.lines.count == 8 && panel.furtherLines.count == 4 && panel.hiddenLines == 3, "a header that leaves room for the list")

        cli.isRunning = false
        await store.refresh().value
        try expect(panel.lines.map(\.line.title) == ["The service is not running"] && panel.isDimmed, "a stopped service")
        try expect(panel.handle(.enter) && store.isServiceStarting, "Return starts the service")
    }

    /// The panel is narrow, so every problem needs a title that is short also with a long name.
    static func checkPanelWords() async throws {
        let cli = FakeBackend()
        let lines: [(code: String, facts: [String: Any], title: String, detail: String)] = [
            ("header_missing", ["server": "notion", "action": "set_header"], "notion needs its key", "docs-site and web-app can’t use it."),
            ("server_error", ["server": "notion", "action": "set_header"], "notion rejects its key", "docs-site and web-app can’t use it."),
            ("server_error", ["server": "linear", "action": "restart_service"], "linear is not loaded",
             "web-app can’t use it until the service restarts."),
            ("server_error", ["server": "linear"], "linear is not working", "A long reason."),
            ("repo_missing", ["repo": "web-app", "action": "remove_repo"], "web-app is missing", "/tmp/web-app was moved or deleted."),
            ("service_outdated", ["action": "restart_service"], "The service needs a restart", "It runs a different version of MCPScope."),
            // The status names the repositories, which can be others than those with a switch that is on.
            ("codex_does_not_start", ["server": "linear", "repos": ["docs-site", "web-app"]], "A long title", "Codex does not start in docs-site and web-app."),
            ("own_key_in_codex", ["server": "linear", "repos": ["web-app"]], "A long title", "Codex cannot use linear in web-app."),
            ("off_in_codex", ["server": "linear", "repos": ["web-app"]], "A long title", "Codex leaves it out in web-app."),
            ("off_in_codex", ["server": "postgres-local", "repos": [String]()], "A long title", "Codex leaves it out in your repositories."),
            ("git_sees_token", ["repo": "web-app"], "Git sees the access token in web-app", "Whoever gets a commit with it gets the token too."),
            ("files_old", ["repo": "web-app"], "A long title", "Agents there may not get the right servers."),
            ("file_changed", ["repo": "web-app"], "A long title", "MCPScope leaves it alone. Agents there may not follow the switches."),
            ("service_offline", ["detail": "Agents cannot use the servers that go through MCPScope, because the path of the control socket is too long."],
             "A long title", "The path of the control socket is too long."),
            // Nobody knows whether this service runs. A code of a newer tool is unknown here too.
            ("service_offline", [:], "A long title", "A long reason."), ("something_new", ["server": "linear"], "A long title", "A long reason."),
        ]
        for wanted in lines {
            let item: [String: Any] = ["code": wanted.code, "severity": "warning", "title": "A long title", "detail": "A long reason."]
            cli.attention = [item.merging(wanted.facts) { $1 }]
            let line = await makePanel(cli).panel.lines[0].line
            try expect(line.title == wanted.title && line.detail == wanted.detail, "\(wanted.code) says \(line.title): \(line.detail ?? "nothing")")
            try expect(line.fullTitle == "A long title" && line.fullDetail == (wanted.facts["detail"] as? String ?? "A long reason."), "the tooltip of \(wanted.code)")
        }
        for (title, action, words) in [
            ("The MCPScope service is not running", "start_service", "The service is not running|Agents can’t reach your servers.|Start"),
            ("The MCPScope service does not answer", "restart_service", "The service does not answer|Agents can’t reach your servers.|Restart"),
            ("The MCPScope service cannot start", "start_service", "The service cannot start|It ended with this error: x.|Start"),
        ] {
            cli.attention = [["code": "service_offline", "severity": "critical", "title": title, "detail": "It ended with this error: x.", "action": action]]
            let line = await makePanel(cli).panel.lines[0].line
            try expect("\(line.title)|\(line.detail ?? "")|\(line.button ?? "")" == words, "\(title): \(line)")
        }
    }

    /// A state that could be read before.
    static func checkLostState() async throws {
        let cli = FakeBackend()
        let (panel, store, host) = await makePanel(cli)
        panel.remember(panel.lines)
        panel.isPointerInside = true
        cli.failures["status"] = "a comma is missing"
        await store.refresh().value
        let line = panel.lines[0].line
        try expect(line.title == "MCPScope cannot read its state" && line.detail?.hasSuffix("A comma is missing") == true && line.button == "Show Details",
                   "the reason at once, also under the pointer")
        try expect(panel.lines.count == 2 && panel.lines[1].line.problem?.server == "linear" && panel.content == .list && !panel.isDimmed,
                   "the last state below it")
        try expect(panel.handle(.enter) && store.route == .health && host.opened == ["window", "no panel"], "Return shows the details")

        panel.remember(panel.lines)
        (cli.failures, cli.signedOut) = ([:], [])
        await store.refresh().value
        try expect(panel.lines.map(\.line.title) == ["Everything works"], "a state that can be read again")
        cli.failures["status"] = "a comma is missing"
        await store.refresh().value
        try expect(panel.lines.count == 1 && panel.lines[0].line.glyph == .problem, "nobody can say that everything works")
    }

    /// An error is about a try. When somebody has solved the problem in another way, it is only confusing.
    static func checkOldErrors() async throws {
        let cli = FakeBackend()
        cli.signedOut = ["linear", "notion"]
        let (panel, store, _) = await makePanel(cli)
        cli.failures["login"] = "no browser"
        await store.signIn(to: "linear").value
        await store.signIn(to: "notion").value
        try expect(store.notices.map(\.kind) == [.error, .error] && panel.lines.allSatisfy { store.failure(of: $0.line) != nil }, "why Sign In did nothing")
        cli.signedOut = ["notion"]
        await store.refresh().value
        try expect(store.notices.map(\.item) == [.server("notion")] && panel.otherFailures.isEmpty, "only the error of the other server stays")

        cli.isRunning = false
        await store.refresh().value
        cli.failures["restart"] = "no answer"
        await store.restartService().value
        try expect(store.notices.last?.item == .global(.service), "why the service did not start")
        cli.isRunning = true
        await store.refresh().value
        try expect(!store.notices.contains { $0.item == .global(.service) }, "the service runs again")
    }

    static func checkSolvedLines() async throws {
        let cli = FakeBackend()
        let (panel, store, _) = await makePanel(cli)
        panel.remember(panel.lines)
        panel.isPointerInside = true
        cli.signedOut = []
        await store.refresh().value
        try expect(panel.lines.map(\.line.title) == ["linear is signed in"] && panel.lines[0].line.button == nil, "a solved line")
        await store.setServer("linear", in: "web-app", on: false).value
        try expect(panel.lines.map(\.line.title) == ["linear is off everywhere"], "a problem that ended with the switch")
        panel.isPointerInside = false
        try expect(panel.lines.map(\.line.title) == ["Everything works"], "the header after the pointer has left")
    }

    static func checkPauseLine() async throws {
        let cli = FakeBackend()
        cli.signedOut = []
        let (panel, store, _) = await makePanel(cli)
        panel.remember(panel.lines)
        panel.isPointerInside = true
        cli.held = ["kill"]
        let pause = store.setPaused(true, server: "notion")
        try expect(panel.lines.map(\.line.title) == ["Everything works", "notion is paused everywhere"] && panel.lines[1].line.button == "Resume",
                   "a pause shows at once, also under the pointer")
        cli.release()
        await pause.value
        try expect(panel.lines.count == 2, "still one line when the CLI has answered")
        panel.remember(panel.lines)
        await store.setPaused(false, server: "notion").value
        try expect(panel.lines.map(\.line.title) == ["Everything works", "notion works again"], "the line after Resume")

        panel.isPointerInside = false
        panel.remember(panel.lines)
        panel.isPointerInside = true
        cli.failures["kill"] = "no"
        await store.setPaused(true, server: "notion").value
        try expect(panel.lines.map(\.line.title) == ["Everything works"] && panel.otherFailures.map(\.detail) == ["No"], "a pause that failed")
        try expect(store.serversToPause.map(\.name) == ["linear", "notion"], "only servers in use can be paused")
    }

    // MARK: The list

    static func checkRepoSummaries() async throws {
        let cli = FakeBackend()
        cli.on["web-app"]?["figma"] = true
        cli.paused = ["figma"]
        let (_, store, _) = await makePanel(cli)
        guard let web = store.repo("web-app") else { throw Failure(description: "no web-app") }
        try expect(store.summary(of: web).names.map(\.name) == ["linear", "figma", "notion"], "what does not work, then what is paused, then the rest")
        try expect(store.summary(of: web).names.map(\.glyph) == [.problem, .paused, nil], "a symbol only where something is to say")
        let readOnly = store.summary(of: try repo("docs", ["linear"], #","track_only":true"#))
        try expect(readOnly.note == "Read only" && readOnly.names.map(\.name) == ["linear"] && readOnly.names[0].glyph == nil,
                   "a read-only repository has no states")
        try expect(store.summary(of: try repo("old", ["linear"], #","path_exists":false"#)).names.isEmpty, "a missing folder has no servers")
        try expect(store.addableServers(for: web).map(\.name) == ["sentry"], "the servers that the repository does not have")
    }

    static func checkPanelContent() async throws {
        let cli = FakeBackend()
        let (panel, store, _) = await makePanel(cli, isRead: false)
        try expect(panel.content == .reading && panel.lines[0].line.title == "Reading the state…", "before the first state")
        cli.failures["status"] = "broken"
        await store.refresh().value
        try expect(panel.content == .nothing && panel.lines[0].line.button == "Show Details", "a state that cannot be read")
        (cli.failures, cli.on, cli.signedOut) = ([:], [:], [])
        await store.refresh().value
        try expect(panel.content == .noRepository && panel.lines[0].line.title == "No repository yet", "a new user")
        cli.on = ["web-app": ["notion": true, "figma": true], "docs-site": [:]]
        await store.refresh().value
        panel.holdRows()
        try expect(panel.content == .list && panel.repos.map(\.slug) == ["web-app", "docs-site"] && panel.openRepo?.slug == "web-app", "the list")

        // Nothing changes its place while the panel is open.
        cli.on["web-app"]?["asana"] = true
        await store.refresh().value
        store.preferences.lastOpenedRepo = "docs-site"
        try expect(panel.repos.map(\.slug) == ["web-app", "docs-site"] && panel.openRepo?.slug == "docs-site", "another open repository at its place")
        try expect(store.repo("web-app").map(panel.servers)?.map(\.name) == ["figma", "notion", "sentry", "asana"], "a new server at the end")

        try expect(!panel.hasLongLists, "no search field for a short list")
        cli.on["docs-site"] = Dictionary(uniqueKeysWithValues: (1...11).map { ("server-\($0)", false) })
        await store.refresh().value
        try expect(panel.hasLongLists, "a search field for more than 12 servers")

        let defaults = MemoryDefaults()
        AppPreferences(defaults: defaults).panelListHeight = 321
        try expect(AppPreferences(defaults: defaults).panelListHeight == 321, "the height of the list for the next start of the app")
    }

    static func checkDamagedSettings() async throws {
        let state = #"{"version":"0.4.0","manifest_path":"/tmp/manifest.json","has_legacy_home":false,"broker_reachable":false,"#
            + #""broker_transport":"unix","broker_url":"","catalog":[],"repos":[],"attention":[{"code":"settings_damaged","severity":"critical","#
            + #""title":"MCPScope cannot read its settings","detail":"A comma is missing in line 41.","command":"mcpscope doctor"}]}"#
        let snapshot = try await withFolder { try await CLIRunner(binaryURL: script("echo '\(state)'; exit 1", in: $0)).status() }
        try expect(snapshot.attention.map(\.code) == ["settings_damaged"], "the state that comes with exit code 1")
    }

    // MARK: The search

    static func checkScopeSwitches() async throws {
        let cli = FakeBackend()
        cli.on["empty"] = [:]
        cli.serverFacts["linear"] = ["vendors": ["codex"]]
        cli.ownSignIn = ["playwright"]
        cli.repoFacts["web-app"] = ["worktrees": [
            ["path": "/tmp/web-checkout", "branch": "feat/cart", "scope": "web-app"],
            ["path": "/tmp/urgent", "branch": "fix/invoice", "scope": "docs-site"],
            ["path": "/tmp/unknown", "branch": "unowned", "scope": ""],
        ]]
        let (panel, store, _) = await makePanel(cli, open: "empty")
        let empty = store.repo("empty")!, web = store.repo("web-app")!
        try expect(web.sharedWorktreeCount == 1 && web.worktreeSummary == "1 of 3 shares these switches", "count only shared folders")
        try expect(panel.servers(of: empty).map(\.name) == ["notion", "sentry"], "only servers usable by the selected agent")
        try expect(store.serverRows(in: empty).allSatisfy { !$0.enabled } && empty.servers.isEmpty, "showing off switches writes nothing")
        let order = panel.rows
        await store.setServer("sentry", in: "empty", on: true).value
        try expect(panel.rows == order && store.enabledCount(in: store.repo("empty")!) == 1, "the first switch stays in place")
        try expect(store.repo("web-app") == web, "a click changes just the selected repository")
        panel.query = "notion feat/cart"
        try expect(panel.results.map(\.repo.slug) == ["web-app"], "a branch finds its shared switches")
        panel.query = "notion urgent"
        try expect(panel.results.map(\.repo.slug) == ["docs-site"], "an independent checkout finds its own switches")
        panel.query = "notion unowned"
        try expect(panel.results.isEmpty, "never offer a switch via an unmanaged worktree")
    }

    static func checkPanelSearch() async throws {
        let cli = FakeBackend()
        let (panel, store, _) = await makePanel(cli, query: "not")
        func found() -> [String] { panel.results.map { "\($0.server.name) \($0.repo.slug)" } }
        try expect(found() == ["notion web-app", "notion docs-site"], "the open repository first")
        try expect(panel.hint == "Return turns off notion in web-app" && panel.placeToOpen?.route == .repos("web-app"), "what Return does")
        try expect(panel.handle(.enter) && !panel.isOn("notion", in: "web-app"), "Return flips the best result")
        try expect(found() == ["notion web-app", "notion docs-site"] && panel.hint == "Return turns on notion in web-app",
                   "the results keep their places")
        panel.query = "ㄴ두"
        try expect(found() == ["sentry web-app", "sentry docs-site"], "a server that no repository has yet, from a Korean keyboard")
        _ = panel.handle(.enter)
        try expect(found() == ["sentry web-app", "sentry docs-site"] && panel.hint == "Return turns off sentry in web-app",
                   "it is in the repository now")
        panel.query = "sen docs"
        try expect(found() == ["sentry docs-site"], "one word for each name")
        panel.query = "nothing"
        try expect(found().isEmpty && !panel.handle(.enter) && !panel.handle(.down) && panel.miss == nil && panel.placeToOpen == nil,
                   "nothing to press without a result")
        panel.query = " "
        try expect(!panel.isSearching && panel.content == .list, "a space is no search")
        for number in 1...20 { cli.on["web-app"]?["server-\(number)"] = true }
        await store.refresh().value
        panel.query = "server"
        try expect(panel.results.count == 12, "at most 12 results")
    }

    /// Names that exist, but have no switch.
    static func checkSearchWithoutSwitch() async throws {
        let cli = FakeBackend()
        cli.on = ["web-app": ["notion": true, "slack": true], "docs-site": ["notion": true], "old-app": [:]]
        cli.ownSignIn = ["slack"]
        cli.repoFacts = ["docs-site": ["track_only": true], "old-app": ["path_exists": false]]
        let (panel, _, _) = await makePanel(cli)
        for (text, reason, place) in [
            ("docs", "docs-site is read only, so it has no switches.", Route.repos("docs-site")),
            ("notion docs", "docs-site is read only, so it has no switches.", .repos("docs-site")),
            ("old", "The folder of old-app is missing, so it has no switches.", .repos("old-app")),
            ("님차", "slack signs in inside each agent, so it has no switch.", .servers("slack")),
            ("slack docs", "slack signs in inside each agent, so it has no switch.", .servers("slack")),
        ] {
            panel.query = text
            try expect(panel.results.isEmpty && panel.miss?.reason == reason && panel.placeToOpen?.route == place, "the reason for \(text): \(String(describing: panel.miss))")
        }
        panel.query = "notion"
        try expect(panel.miss == nil && panel.results.map(\.repo.slug) == ["web-app"], "a switch needs no reason")
    }

    // MARK: The keyboard

    static func checkPanelKeys() async throws {
        let cli = FakeBackend()
        cli.signedOut = []
        let (panel, store, host) = await makePanel(cli)
        try expect(panel.rows == [.repo("web-app"), .server("linear", repo: "web-app"), .server("notion", repo: "web-app"),
                                  .server("playwright", repo: "web-app"), .server("sentry", repo: "web-app"), .repo("docs-site")], "the rows from top to bottom")
        try expect(panel.current == nil && !panel.handle(.enter) && panel.handle(.space) && !panel.handle(.right) && store.lastSwitch == nil,
                   "no key changes something without a highlight")
        _ = (panel.handle(.down), panel.handle(.down))
        try expect(panel.current == .server("linear", repo: "web-app") && panel.handle(.space) && !panel.isOn("linear", in: "web-app"),
                   "Space flips a switch")
        _ = (panel.handle(.up), panel.handle(.up))
        try expect(panel.current == nil && panel.handle(.up) && panel.current == .repo("docs-site"), "up from the header goes to the last row")
        try expect(panel.handle(.down) && panel.current == .repo("docs-site"), "the end of the list")
        try expect(panel.handle(.right) && panel.openRepo?.slug == "docs-site" && store.preferences.lastOpenedRepo == "docs-site",
                   "right opens a repository")
        try expect(panel.handle(.right) && panel.current == .server("notion", repo: "docs-site"), "right again goes into it")
        try expect(panel.handle(.left) && panel.current == .repo("docs-site") && panel.openRepo == nil, "left closes it")
        try expect(panel.handle(.enter) && panel.openRepo?.slug == "docs-site", "Return opens it again")

        panel.query = "lin"
        try expect(!panel.handle(.left) && !panel.handle(.right) && !panel.handle(.space), "in a text these keys write")
        try expect(panel.handle(.escape) && panel.query.isEmpty && host.opened.isEmpty, "Escape clears the search")
        try expect(panel.handle(.escape) && host.opened == ["no panel"], "the next Escape closes the panel")

        // Without a highlight Return presses the prominent button.
        cli.signedOut = ["notion"]
        await store.refresh().value
        let (next, _, _) = await makePanel(cli)
        try expect(next.handle(.enter), "Return signs in")
        try await eventually("the sign-in") { cli.calls.contains("login notion") }
    }

    static func checkHeldKeys() async throws {
        let cli = FakeBackend()
        cli.signedOut = []
        let (panel, _, host) = await makePanel(cli)
        _ = (panel.handle(.down), panel.handle(.down, isRepeat: true))
        try expect(panel.current == .server("linear", repo: "web-app"), "a held arrow goes on")
        try expect(panel.handle(.space) && panel.handle(.space, isRepeat: true) && panel.handle(.enter, isRepeat: true)
            && !panel.isOn("linear", in: "web-app"), "a held key flips the switch once")
        panel.query = "lin"
        try expect(!panel.handle(.space, isRepeat: true) && !panel.handle(.left, isRepeat: true), "in a text it writes on")
        try expect(panel.handle(.escape) && panel.query.isEmpty && panel.handle(.escape, isRepeat: true) && host.opened.isEmpty,
                   "a long Escape clears the search, and the panel stays")
    }

    /// With "Keyboard navigation" on in the System Settings, the Tab key brings the keyboard to a button.
    static func checkKeyboardOnButton() async throws {
        let cli = FakeBackend()
        let (panel, store, host) = await makePanel(cli)
        _ = (panel.handle(.down), panel.handle(.down))
        panel.isKeyboardOnButton = true
        try expect(panel.current == nil && !panel.handle(.space) && !panel.handle(.enter) && !panel.handle(.left) && !panel.handle(.right),
                   "the button gets its keys, and no row looks as if it had them")
        try expect(store.lastSwitch == nil && !store.isPending(.server("linear")) && panel.openRepo?.slug == "web-app", "nothing else happens")
        _ = panel.handle(.down)
        panel.isKeyboardOnButton = false
        try expect(panel.current == .server("notion", repo: "web-app"), "the arrows go on in the list")
        panel.query = "no"
        panel.isKeyboardOnButton = true
        try expect(!panel.handle(.space) && panel.hint == "Escape clears the search" && panel.placeToOpen?.name == "web-app", "the same during a search")
        try expect(panel.handle(.escape) && panel.query.isEmpty && panel.handle(.escape) && host.opened == ["no panel"], "Escape works everywhere")
    }

    /// VoiceOver stays in the search field.
    static func checkSpokenHighlight() async throws {
        let cli = FakeBackend()
        let (panel, _, _) = await makePanel(cli)
        try expect(panel.spokenHighlight == nil, "nothing to say without a highlight")
        _ = panel.handle(.down)
        try expect(panel.spokenHighlight == "web-app, open", "an open repository")
        _ = panel.handle(.down)
        try expect(panel.spokenHighlight == "linear, Signed out, on", "a server with its state")
        _ = panel.handle(.space)
        try expect(panel.spokenHighlight == "linear, off", "what the key has done")
        _ = panel.handle(.up)
        _ = panel.handle(.up)
        _ = panel.handle(.up)
        try expect(panel.spokenHighlight == "docs-site, notion", "a closed repository with its servers")
        panel.query = "sen"
        try expect(panel.spokenHighlight == "sentry in web-app, off", "a result of the search")
    }

    static func checkUseNow() async throws {
        let cli = FakeBackend()
        cli.signedOut = []
        let (_, store, host) = await makePanel(cli)
        func can(_ name: String) -> Bool {
            guard let repo = store.repo("web-app"), let server = repo.servers.first(where: { $0.name == name }) else { return false }
            return store.canUseNow(server, in: repo)
        }
        try expect(!can("sentry") && !can("linear"), "no offer without a switch")
        await store.setServer("sentry", in: "web-app", on: true).value
        await store.setServer("linear", in: "web-app", on: false).value
        await store.setServer("playwright", in: "web-app", on: true).value
        try expect(can("sentry") && !can("linear"), "an offer for a server that was turned on")
        guard let repo = store.repo("web-app"), let sentry = repo.servers.first(where: { $0.name == "sentry" }) else {
            throw Failure(description: "no sentry")
        }
        try expect(store.state(of: sentry, in: repo)?.shortWord == "Next session", "a shorter word for a narrow row")
        await store.setServer("sentry", in: "web-app", on: true, exposure: .gateway).value
        try expect(!can("sentry") && cli.calls.contains("toggle web-app sentry on gateway"), "it runs now")

        // MCPScope may not run this local command yet.
        try expect(can("playwright") && store.confirmation == nil, "nothing asks before the click")
        store.setServer("playwright", in: "web-app", on: true, exposure: .gateway)
        try expect(store.confirmation?.command == "npx @playwright/mcp" && host.opened == ["window"], "the window asks about a local command")
    }

    static func checkFailedUseNow() async throws {
        let cli = FakeBackend()
        cli.signedOut = []
        let (_, store, _) = await makePanel(cli)
        func offers() -> Bool {
            guard let repo = store.repo("web-app"), let server = repo.servers.first(where: { $0.name == "sentry" }) else { return false }
            return store.canUseNow(server, in: repo) && store.state(of: server, in: repo)?.word == "From the next session"
        }
        await store.setServer("sentry", in: "web-app", on: true).value
        let undo = store.lastSwitch
        try expect(offers() && undo?.text == "sentry is on in web-app from the next session", "what the switch offers")
        cli.failures = ["toggle": "no answer", "kill": "no answer"]
        await store.setServer("sentry", in: "web-app", on: true, exposure: .gateway).value
        try expect(offers() && store.lastSwitch == undo && store.notices.last?.detail == "No answer", "the same offers after a failed Use Now")
        await store.setPaused(true, server: "notion").value
        try expect(store.lastSwitch == undo, "the same after a failed pause")

        // Two clicks before the first answer, and both fail.
        await store.setServer("notion", in: "docs-site", on: false).value
        let first = store.setServer("notion", in: "web-app", on: false), second = store.setServer("linear", in: "web-app", on: false)
        await first.value
        await second.value
        try expect(store.lastSwitch == undo, "never the offer of a switch that has failed")

        // The same, but only the second one fails.
        cli.failures = ["kill": "no answer"]
        let good = store.setServer("notion", in: "docs-site", on: false), bad = store.setPaused(true, server: "linear")
        await good.value
        await bad.value
        try expect(store.lastSwitch?.text == "notion is off in docs-site from the next session", "the offer of the first one with all its words")
        cli.failures = [:]
        store.undoLastSwitch()
        try expect(store.lastSwitch == nil, "one Undo and no second one")
    }

    static func checkFailedSwitch() async throws {
        let cli = FakeBackend()
        cli.signedOut = []
        cli.failures["toggle"] = "the disk is full"
        let (panel, store, host) = await makePanel(cli)
        await store.setServer("notion", in: "web-app", on: false).value
        let item = PendingItem.serverInRepo(server: "notion", repo: "web-app")
        try expect(panel.isOn("notion", in: "web-app") && store.failure(of: item)?.detail == "The disk is full",
                   "the switch is back, and the row says why")
        try expect(panel.otherFailures.isEmpty, "the reason stands only once")
        panel.query = "linear"
        guard let failure = panel.otherFailures.first else { throw Failure(description: "a failure whose row is not visible is lost") }
        store.leavePanel(for: store.place(of: failure))
        try expect(store.route == .repos("web-app") && host.opened == ["window", "no panel"], "Details opens the window at the repository")
        store.dismiss(failure)
        try expect(panel.otherFailures.isEmpty, "a closed message")

        // The switch works, but a config file does not have it. The status does not tell that.
        (cli.failures, cli.outdated) = ([:], "the settings changed, but not every config file did: web-app: permission denied")
        panel.query = ""
        await store.setServer("notion", in: "web-app", on: false).value
        try expect(!panel.isOn("notion", in: "web-app")
            && store.failure(of: item)?.detail == "The settings changed, but not every config file did: web-app: permission denied",
                   "the row says what is missing: \(store.notices)")
    }

    static func checkLeavingThePanel() async throws {
        let cli = FakeBackend()
        let (panel, store, host) = await makePanel(cli)
        store.leavePanel(for: .settings)
        try expect(host.opened == ["settings", "no panel"], "the settings close the panel")
        host.opened = []
        cli.failures["status"] = "broken"
        let (broken, _, otherHost) = await makePanel(cli)
        try expect(broken.handle(.enter) && otherHost.opened == ["window", "no panel"], "Show Details closes the panel")

        let gone = AttentionItem(code: "repo_missing", severity: .warning, title: "x", detail: "", repo: "web-app", action: .removeRepo, command: "")
        store.fixFromPanel(PanelLine(id: "gone", glyph: .problem, title: "x", problem: gone))
        try expect(store.confirmation?.isDestructive == true && host.opened == ["window", "no panel"], "the window asks before a repository goes")
        store.cancelConfirmation()
        host.opened = []
        (cli.failures, cli.on, cli.signedOut) = ([:], [:], [])
        await store.refresh().value
        try expect(panel.handle(.enter) && host.opened == ["window", "no panel"] && store.route == .connect, "Return connects the first repository")
    }
}
