import Foundation
import MCPScopeCore
import MCPScopeUI

// What the Servers page and the Activity page say, sort and offer.
@MainActor
extension MCPScopeSmoke {
    static func checkServersAndActivity() async throws {
        let checks: [@MainActor () async throws -> Void] = [
            checkServerRows, checkServerListing, checkServerControls, checkServerKinds, checkPauseQuestion, checkServerAnswers, checkKeyRemoval,
            checkServiceProblem, checkTestWords, checkKeyHint, checkRequestWords, checkRequestErrors, checkRequestSearch, checkRequestFeed,
        ]
        for check in checks { try await check() }
    }

    // MARK: Servers

    private static func open(_ shelf: Shelf) async -> AppStore {
        let store = AppStore(backend: shelf, preferences: AppPreferences(defaults: MemoryDefaults()))
        await store.refresh().value
        return store
    }

    private static func row(_ store: AppStore, _ name: String) throws -> ServerRow {
        guard let row = store.serverRows.first(where: { $0.name == name }) else { throw Failure(description: "no row for \(name)") }
        return row
    }

    static func checkServerRows() async throws {
        let shelf = Shelf()
        let store = await open(shelf)
        let states = Dictionary(uniqueKeysWithValues: store.serverRows.map { ($0.name, $0.state?.word) })
        try expect(states["notion"] == .some(nil) && states["linear"] == "Signed out" && states["sentry"] == "Paused" && states["figma"] == "Key missing",
                   "a word only for a server that needs one: \(states)")
        try expect(["slack", "zapier", "vercel"].allSatisfy { states[$0] == "Signs in inside each agent" }, "every remote server without MCPScope in between")
        let notion = try row(store, "notion"), playwright = try row(store, "playwright")
        try expect(notion.type == "Remote" && notion.target == "https://mcp.notion.example/mcp" && notion.toolCount == 14
                   && notion.usedBy == ["api-server", "docs-site", "mobile-app", "web-app"], "a remote server")
        try expect(playwright.type == "Local" && playwright.target == "npx playwright" && playwright.toolCount == nil, "a local server without a number of tools")
        try expect(try row(store, "linear").needsAttention && !row(store, "sentry").needsAttention && !row(store, "slack").needsAttention,
                   "a pause and an own sign-in are no problem")
        let order = try ["linear", "sentry", "slack", "notion"].map { try row(store, $0).urgency }
        try expect(order == order.sorted() && Set(order).count == 4, "problem, pause, own sign-in, then what works")

        try expect(store.users(of: notion) == "All repositories" && store.users(of: playwright) == "web-app", "who uses a server")
        // Three of four repositories: the one that MCPScope only reads is among them, and another one is not.
        shelf.repos[2]["servers"] = [[String: Any]]()
        await store.refresh().value
        try expect(try store.users(of: row(store, "notion")) == "api-server, docs-site, web-app", "not all repositories")
        shelf.repos[1]["servers"] = [[String: Any]]()
        shelf.repos[2]["servers"] = [Shelf.use("notion", on: true)]
        await store.refresh().value
        try expect(try store.users(of: row(store, "notion")) == "All repositories", "all that can have it")
    }

    static func checkServerListing() async throws {
        let shelf = Shelf()
        let store = await open(shelf), listing = ServerListing()
        var query = ServerQuery()
        func names() -> [String] { listing.rows(of: store.serverRows, for: query).map(\.name) }

        shelf.catalog += [Shelf.remote("db10"), Shelf.remote("db2")]
        await store.refresh().value
        try expect(names().prefix(3) == ["db2", "db10", "figma"], "names in the order of people: \(names())")

        query.search = "PLAY npx"
        try expect(names() == ["playwright"], "each word in the name or the command")
        query.search = "signed"
        try expect(names() == ["linear"], "the word of the state")
        query.search = ""
        query.filter = .needsAttention
        try expect(names() == ["figma", "linear"], "the servers that need the user")
        query.filter = .inUse
        try expect(!names().contains("db2") && names().contains("slack"), "the servers of any repository")

        // Another account for linear, a switch, and a removed server.
        query.filter = .needsAttention
        _ = names()
        shelf.set("linear", ["oauth_status": "authenticated"])
        shelf.catalog.removeAll { $0["name"] as? String == "figma" }
        shelf.catalog.append(Shelf.remote("asana", ["oauth_status": "header_missing", "auth_tier": "vaulted_header"]))
        await store.refresh().value
        try expect(names() == ["asana", "linear"], "a row that keeps its place, a new one at its place, and none for a server that is gone: \(names())")
        query.search = " "
        try expect(names() == ["asana"], "a new list after another question")

        // The order of a repository: a switch must not move its row away from the pointer.
        query = ServerQuery()
        query.order = [KeyPathComparator(\.[rankIn: "api-server"])]
        let before = names()
        try expect(before.first == "notion", "the servers of the repository first")
        shelf.repos[0]["servers"] = [Shelf.use("notion", on: false), Shelf.use("github", on: true)]
        await store.refresh().value
        try expect(names() == before, "the same places after a switch")
        query.order = [KeyPathComparator(\.[rankIn: "api-server"], order: .reverse)]
        _ = names()
        query.order = [KeyPathComparator(\.[rankIn: "api-server"])]
        try expect(names().first == "github", "the new order when the user asks again")
    }

    static func checkServerControls() async throws {
        let shelf = Shelf()
        let store = await open(shelf)
        func controls(_ name: String) throws -> ServerControls {
            guard let server = store.server(name) else { throw Failure(description: "no server \(name)") }
            return store.controls(of: server)
        }

        let notion = try controls("notion")
        try expect(notion.canPause && notion.canClearCache && notion.canTest && notion.testObstacle == nil && notion.key == nil, "a remote server: \(notion)")
        try expect(notion.testRepos == ["api-server", "web-app"], "no test in a read-only repository or without a folder: \(notion.testRepos)")
        try expect(try controls("linear").testObstacle == "It is signed out" && controls("sentry").testObstacle == "It is paused"
                   && controls("figma").testObstacle == "Its key is missing" && controls("github").testRepos == ["web-app"], "why a test cannot pass")
        try expect(try controls("github").key == .replace && controls("figma").key == .enter, "the form for a key")

        for name in ["slack", "zapier", "vercel"] {
            let can = try controls(name)
            try expect(!can.canPause && !can.canClearCache && !can.canTest && can.testRepos.isEmpty && can.key == nil && !can.canWithdrawPermission
                       && can.permissionRepos.isEmpty, "nothing to control for \(name): \(can)")
            try expect(store.server(name)?.signIn == .byAgent && store.repo("web-app").map { repo in
                repo.servers.first { $0.name == name }.map { store.hasSwitch($0, in: repo) }
            } == false, "no switch for \(name)")
        }

        let playwright = try controls("playwright"), postgres = try controls("postgres-local"), files = try controls("files")
        try expect(playwright.canPause && !playwright.canTest && !playwright.canClearCache && !playwright.canWithdrawPermission
                   && playwright.permissionRepos == ["api-server", "web-app"], "a command that MCPScope may not run yet: \(playwright)")
        try expect(postgres.canTest && postgres.testRepos == ["web-app"] && postgres.canWithdrawPermission && postgres.permissionRepos.isEmpty,
                   "a command that MCPScope runs: \(postgres)")
        try expect(!files.canPause && !files.canTest, "a command that only the agents run")

        shelf.isRunning = false
        await store.refresh().value
        let stopped = try controls("notion")
        try expect(stopped.serviceObstacle == "The service is not running" && stopped.testObstacle == stopped.serviceObstacle && stopped.canPause,
                   "the reason of a stopped service, and still the control")
        try expect(try controls("github").key == .enter, "a key can be entered without the service")
    }

    static func checkServerKinds() async throws {
        let shelf = Shelf()
        let store = await open(shelf)
        func kind(_ name: String) -> String? { store.server(name).map(store.kind) }
        func why(_ name: String) -> String? { store.server(name).map(store.whyNoRequests) }
        try expect(kind("notion") == "Remote" && kind("playwright") == "Local, each agent starts it" && kind("memory") == "Local, MCPScope starts it"
                   && kind("postgres-local") == "Local, MCPScope starts it" && kind("files") == "Local, not controlled by MCPScope", "who starts a server")
        try expect(why("notion") == "No agent has used it since the service started." && why("playwright")?.hasPrefix("Each agent starts") == true,
                   "a local server of the agents never shows its requests")
        shelf.repos[0]["servers"] = [Shelf.use("postgres-local", on: true)]
        shelf.isRunning = false
        await store.refresh().value
        try expect(kind("postgres-local") == "Local, MCPScope starts it where it is live", "live in one repository only")
        try expect(why("notion") == "The service is not running.", "no promise about a stopped service")
    }

    static func checkPauseQuestion() async throws {
        let shelf = Shelf()
        let store = await open(shelf)
        store.askToTestPause(of: "notion", in: "web-app")
        guard let question = store.confirmation else { throw Failure(description: "no question before the pause test") }
        try expect(question.title == "Test the pause of notion?" && question.button == "Run Test" && !question.isDestructive
                   && question.message == "MCPScope pauses notion in every repository for a few seconds and then turns it on again. "
                       + "Agents that use it at that moment get an error.", "the question: \(question.message)")
        store.cancelConfirmation()
        try expect(store.confirmation == nil && shelf.calls.isEmpty, "no test without an answer")
        store.askToTestPause(of: "notion", in: "web-app")
        store.confirmation.map(store.accept)
        try await eventually("the pause test") { shelf.calls == ["verify web-app notion pause"] && !store.connectionTest(of: "notion", in: "web-app").isLoading }
        try expect(store.connectionTest(of: "notion", in: "web-app").loadedAt != nil, "the time of the test")
    }

    static func checkServerAnswers() async throws {
        let shelf = Shelf()
        let store = await open(shelf)
        try expect(store.answer(for: .server("sentry")).lines.map(\.title) == ["sentry is paused everywhere"], "a paused server does not also work")
        try expect(store.answer(for: .server("notion")).headline.title == "Works", "a server that works")
        shelf.repos.removeLast()
        await store.refresh().value
        let unused = store.answer(for: .server("linear")).headline
        try expect(unused.title == "Signed out" && unused.detail == "It is off in every repository, so no agent misses it.", "trouble that nobody has: \(unused)")
    }

    static func checkKeyRemoval() async throws {
        let shelf = Shelf()
        let store = await open(shelf)
        store.askToSignOut(of: "github")
        try expect(store.confirmation?.title == "Remove the saved key for github?" && store.confirmation?.button == "Remove Key"
                   && store.confirmation?.isDestructive == true, "the question before a key is gone")
        store.confirmation.map(store.accept)
        try await eventually("a removed key") { shelf.calls == ["logout github"] && store.notices.last?.text == "Removed the key for github." }
        store.askToSignOut(of: "notion")
        try expect(store.confirmation?.title == "Sign out of notion?" && store.confirmation?.button == "Sign Out", "the question before a sign-out")
    }

    static func checkServiceProblem() async throws {
        let shelf = Shelf()
        let store = await open(shelf)
        try expect(store.serviceProblem == nil && store.problemHidingServers == nil, "a pause is no problem of the service")
        func show(_ code: String, _ action: String) async {
            shelf.attention = [["code": "server_error", "severity": "critical", "title": "t", "server": "linear", "action": "", "command": ""],
                               ["code": code, "severity": "critical", "title": "t", "action": action, "command": ""]]
            await store.refresh().value
        }
        await show("settings_damaged", "")
        try expect(store.serviceProblem?.code == "settings_damaged" && store.problemHidingServers == nil, "servers that are there are not hidden")
        shelf.catalog = []
        await show("settings_damaged", "")
        try expect(store.problemHidingServers?.code == "settings_damaged", "why there seems to be no server")
        await show("old_data", "move_data")
        try expect(store.problemHidingServers?.buttonTitle == "Move Data…", "the servers wait in the old folder")
        for action in ["start_service", "restart_service"] {
            await show("service_offline", action)
            try expect(store.serviceProblem?.code == "service_offline" && store.problemHidingServers == nil, "a stopped service hides no servers")
        }
    }

    static func checkTestWords() throws {
        func summary(_ failures: [String], ok: Bool = false, more: String = "") throws -> TestSummary {
            let list = String(decoding: try JSONEncoder().encode(failures), as: UTF8.self)
            return TestSummary(try decode("""
            {"ok": \(ok), "verdict": "", "repo_slug": "web-app", "server": "notion", "expected_endpoint": "", "failures": \(list), "warnings": []\(more)}
            """))
        }
        let probe = #", "live_probe": {"endpoint": "", "http_status": 200, "upstream_tool_count": 1, "latency_ms": 87}"#
        let pause = #", "kill_test": {"attempted": true, "passed": true, "tools_before_kill": 1, "tools_while_killed": 0, "tools_after_restore": 1, "restored_enabled": true, "detail": ""}"#
        try expect(try summary([], ok: true).text == "Works.", "a test without numbers")
        try expect(try summary([], ok: true, more: probe + pause).text == "Works: 1 tool in 87 ms. The pause works too.", "a test with a pause")
        try expect(try summary([]).text == "The test failed.", "a failure without a reason")
        let failed = try summary(["codex config check failed: no entry", "server \"notion-id\" requires sign-in (status=sign_in_required)",
                                  "codex config check failed: wrong address", "something new"])
        try expect(!failed.works && failed.text == "The Codex settings here do not point to MCPScope. Rewrite the config files.\nnotion needs a sign-in.\nsomething new",
                   "each reason once: \(failed.text)")
        try expect(failed.source.split(separator: "\n").count == 4, "all words of the test for Copy")
        try expect(try summary(["loopback MCP probe failed: connection refused"]).text == "notion did not answer: connection refused", "the reason of the server")
    }

    static func checkKeyHint() throws {
        try expect(KeyHint.text(header: "authorization ", key: "abc") != nil, "a hint for a key without Bearer")
        try expect(KeyHint.text(header: "Authorization", key: "Bearer abc") == nil && KeyHint.text(header: "X-API-Key", key: "abc") == nil
                   && KeyHint.text(header: "Authorization", key: "") == nil, "no hint when there is nothing to say")
    }

    // MARK: Activity

    private static func event(_ more: [String: Any] = [:], at time: String = "2026-01-02T03:04:05Z") throws -> ActivityEvent {
        let json: [String: Any] = ["timestamp": time, "server": "notion-id", "repo": "web-app", "method": "tools/call", "tool": "search",
                                   "cache_status": "MISS", "status_code": 200, "latency_ms": 412]
        return try JSONDecoder().decode(ActivityEvent.self, from: JSONSerialization.data(withJSONObject: json.merging(more) { $1 }))
    }

    private static func request(_ more: [String: Any] = [:]) throws -> RequestRow { RequestRow(try event(more), names: ["notion-id": "notion"]) }

    static func checkRequestWords() throws {
        let plain = try request()
        try expect(plain.server == "notion" && plain.request == "search" && plain.repo == "web-app" && plain.result == nil && plain.glyph == nil
                   && plain.duration == "412 ms" && !plain.isProblem, "a request that got its answer: \(plain)")
        try expect(try request(["server": "old"]).server == "old", "a server that is no longer in the catalog")
        try expect(try request(["cache_status": "HIT"]).result == "From cache" && request(["cache_status": "COALESCED"]).result == "Shared answer", "the cache")
        try expect(try request(["tool": "", "method": "tools/list"]).request == "List of tools" && request(["tool": "", "method": "ping"]).request == "ping",
                   "words for a method, and the method when there are none")

        let live = try request(["server": "gateway:web-app", "repo": "", "method": "gateway/mcpscope_list", "tool": ""])
        try expect(live.server == "Gateway" && live.repo == "web-app" && live.request == "List of live servers", "a question to the gateway: \(live)")
        let sync = try request(["server": "web-app", "repo": "", "method": "worktree/sync", "tool": "2 attachment(s) updated"])
        try expect(sync.server == "MCPScope" && sync.repo == "web-app" && sync.request == "Update of worktree files", "work of MCPScope itself: \(sync)")

        for (reason, words, glyph) in [("paused", "Blocked: paused", StateGlyph.paused), ("off", "Blocked: off", nil),
                                       ("signed_out", "Blocked: signed out", .problem), ("key_missing", "Blocked: key missing", .problem), ("new", "Blocked", .problem)] {
            let row = try request(["blocked": reason, "status_code": 503, "error": "MCPScope: no", "latency_ms": 0])
            try expect(row.result == words && row.glyph == glyph && row.isProblem && row.duration == nil, "the reason \(reason): \(row)")
        }
        let times: [(Int64, String)] = [(0, "< 1 ms"), (999, "999 ms"), (2_310, "2.3 s"), (59_940, "59.9 s"), (61_000, "1 min 1 s")]
        for (milliseconds, words) in times {
            let text = try request(["latency_ms": milliseconds]).duration
            try expect(text == words || text == words.replacingOccurrences(of: ".", with: ","), "\(milliseconds) ms as \(words): \(text ?? "nothing")")
        }

        let now = Date(), yesterday = Calendar.current.date(byAdding: .day, value: -1, to: now)!
        try expect(RequestRow.time(yesterday).hasSuffix(", " + RequestRow.time(now)) && !RequestRow.time(now).contains(","), "the day only when it is not today")
        let report = try request(["error": "HTTP 502 from the server", "status_code": 502]).report
        try expect(report.contains("Server: notion") && report.contains("Request: tools/call search") && report.contains("Duration: 412 ms")
                   && report.hasSuffix("Error: HTTP 502 from the server"), "everything for Copy: \(report)")
    }

    static func checkRequestErrors() throws {
        let texts = [
            "Post \"https://mcp.notion.example\": context canceled": "Cancelled by the agent",
            "server \"notion\" was disabled or revoked while calling search": "Turned off meanwhile",
            "MCPScope: server \"notion\" is currently disabled. Re-enable it in MCPScope.": "Blocked: off or paused",
            "MCPScope: server \"notion\" is routed through the Plane B gateway (mcpscope)": "Blocked: live through the gateway",
            "MCPScope: server \"notion\" requires sign-in. Open MCPScope in your menu bar -> Accounts -> Sign In.": "Signed out",
            "oauth sign-in required": "Signed out",
            "server \"notion\" is missing a vaulted header secret": "Key missing",
            "upstream rejected vaulted header": "Key not accepted",
            "context deadline exceeded": "No answer in time",
            "dial tcp: lookup mcp.notion.example: no such host": "Not reachable",
            "upstream answered HTTP 429 Too Many Requests": "Too many requests (HTTP 429)",
            "upstream answered HTTP 403": "Not allowed (HTTP 403)",
            "upstream answered HTTP 502": "Failed (HTTP 502)",
            "MCPScope: tool search\n  is unknown": "tool search is unknown",
        ]
        for (error, words) in texts {
            // Nearly every failure has the status 200, because the answer itself is one of the protocol.
            let row = try request(["error": error])
            try expect(row.result == words && row.glyph == .problem && row.isProblem, "\(error) as \(words): \(row.result ?? "nothing")")
        }
        try expect(try request(["status_code": 504]).result == "No answer in time (HTTP 504)", "only a number")
    }

    static func checkRequestSearch() throws {
        let row = try request(["error": "HTTP 502 Bad Gateway", "status_code": 502])
        try expect(["", "NOTION", "web sea", "tools/call", "gateway failed"].allSatisfy(row.matches), "each word in any column or in the error")
        try expect(!row.matches("notion linear"), "no row when one word is missing")
    }

    static func checkRequestFeed() throws {
        func events(_ seconds: Range<Int>) throws -> [ActivityEvent] {
            try seconds.reversed().map { try event(at: Date(timeIntervalSince1970: Double($0)).formatted(.iso8601)) }
        }
        var feed = RequestFeed()
        let first = try events(0 ..< 10), more = try events(0 ..< 15)
        try expect(feed.shown(of: more) == more && feed.waiting(of: more).isEmpty, "a list that follows the log")
        feed.hold(first)
        feed.hold(more)
        try expect(feed.shown(of: more) == first && feed.waiting(of: more) == Array(more.prefix(5)), "five new requests wait")
        let full = try events(100 ..< 600)
        try expect(feed.shown(of: full) == first && feed.waiting(of: full).count == 500, "the list stays when the log has dropped all of it")
        feed.bringIn(more)
        try expect(feed.shown(of: full) == more && !feed.waiting(of: full).isEmpty, "the new ones come in, and later ones wait again")
        feed.release()
        feed.bringIn(more)
        try expect(feed.shown(of: full) == full, "the list follows the log again")
    }
}

/// Answers with the servers and the repositories that a check lists. There is one server of every kind.
@MainActor
private final class Shelf: PartialBackend {
    var isRunning = true
    var attention: [[String: Any]] = [["code": "server_paused", "severity": "info", "title": "sentry is paused everywhere", "server": "sentry",
                                       "action": "resume", "command": "mcpscope resume sentry"]]
    var calls: [String] = []
    private var revision = 0

    var catalog = [
        remote("notion", ["broker_id": "notion-id", "tool_count": 14]), remote("linear", ["oauth_status": "sign_in_required"]),
        remote("sentry", ["oauth_status": "disabled", "killed": true]),
        remote("github", ["auth_tier": "vaulted_header", "oauth_status": "vaulted_header", "key_headers": ["Authorization"]]),
        remote("figma", ["auth_tier": "vaulted_header", "oauth_status": "header_missing", "key_headers": ["Authorization"]]),
        remote("slack", ["auth_tier": "vendor_managed"]), remote("zapier", ["auth_tier": "byo"]), remote("vercel", ["auth_tier": "none"]),
        local("playwright"), local("postgres-local", ["allow_daemon_stdio": true]),
        local("memory", ["allow_daemon_stdio": true, "stdio_mode": "daemon_managed"]), local("files", ["stdio_mode": "direct"]),
    ]
    var repos: [[String: Any]] = [
        ["slug": "api-server", "servers": [use("notion", on: true), use("github", on: false)]],
        ["slug": "docs-site", "track_only": true, "servers": [use("notion", on: true)]],
        ["slug": "mobile-app", "path_exists": false, "servers": [use("notion", on: true)]],
        ["slug": "web-app", "servers": ["notion", "linear", "sentry", "github", "figma", "slack", "zapier", "vercel", "playwright", "memory", "files"]
            .map { use($0, on: true) } + [use("postgres-local", on: true, "gateway")]],
    ]

    static func remote(_ name: String, _ more: [String: Any] = [:]) -> [String: Any] {
        ["name": name, "transport": "http", "auth_tier": "broker", "oauth_status": "authenticated", "url": "https://mcp.\(name).example/mcp",
         "broker_alive": true, "killed": false].merging(more) { $1 }
    }
    static func local(_ name: String, _ more: [String: Any] = [:]) -> [String: Any] {
        ["name": name, "transport": "stdio", "auth_tier": "none", "stdio_mode": "shim", "command": "npx", "args": [name], "tool_count": 0,
         "broker_alive": false, "killed": false].merging(more) { $1 }
    }
    static func use(_ name: String, on: Bool, _ exposure: String = "native") -> [String: Any] { ["name": name, "enabled": on, "exposure": exposure] }

    func set(_ name: String, _ more: [String: Any]) {
        catalog = catalog.map { $0["name"] as? String == name ? $0.merging(more) { $1 } : $0 }
    }

    func status() async throws -> StatusSnapshot {
        revision += 1
        func uses(_ repo: [String: Any]) -> [[String: Any]] { repo["servers"] as? [[String: Any]] ?? [] }
        func name(_ row: [String: Any]) -> String { row["name"] as? String ?? "" }
        let servers = catalog.map { server -> [String: Any] in
            var row = server
            row["used_by"] = repos.filter { uses($0).contains { name($0) == name(server) && $0["enabled"] as? Bool == true } }.map { $0["slug"] ?? "" }
            if !isRunning, row["transport"] as? String == "http" { row["oauth_status"] = "daemon_offline" }
            return row
        }
        let rows = repos.map { repo in
            ["path": "/tmp", "vendors": ["claude"], "gateway_enabled": true].merging(repo) { $1 }.merging(["servers": uses(repo).compactMap { use in
                servers.first { name($0) == name(use) }?.merging(use) { $1 }
            }]) { $1 }
        }
        return try JSONDecoder().decode(StatusSnapshot.self, from: JSONSerialization.data(withJSONObject: [
            "version": "0.4.0", "manifest_path": "/tmp/manifest.json", "broker_reachable": isRunning, "broker_transport": "unix",
            "broker_url": "http://127.0.0.1:1", "instance_id": "shelf", "revision": revision, "catalog": servers, "repos": rows,
            "attention": attention,
        ] as [String: Any]))
    }

    func verify(repo: String, server: String, killTest: Bool) async throws -> VerifyReport {
        calls.append("verify \(repo) \(server)" + (killTest ? " pause" : ""))
        throw CommandUnavailable()
    }

    func logoutBroker(server: String) async throws { calls.append("logout \(server)") }
}
