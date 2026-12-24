import Foundation
import MCPScopeCore
import MCPScopeUI

// The page of a repository and the sidebar: what they say, and which controls exist.
@MainActor
extension MCPScopeSmoke {
    static func checkRepository() async throws {
        try checkRepositoryTestWords()
        try checkRepositoryAgents()
        try await checkRepositoryPages()
        try await checkRepositoryModes()
        try await checkRepositoryTestReasons()
        try await checkRepositoryTestResults()
        try await checkRepositoryRepairs()
        try await checkSidebar()
    }

    private static func makeStore(_ cli: any Backend, host: FakeHost? = nil) -> AppStore {
        AppStore(backend: cli, host: host, preferences: AppPreferences(defaults: MemoryDefaults()))
    }

    private static func row(_ store: AppStore, _ server: String, _ repo: String) throws -> RepoServerRow {
        guard let row = store.repo(repo)?.servers.first(where: { $0.name == server }) else {
            throw Failure(description: "no \(server) in \(repo)")
        }
        return row
    }

    // MARK: Words

    static func checkRepositoryTestWords() throws {
        func report(_ failures: [String] = [], _ warnings: [String] = [], tools: Int = 14, time: Int = 212) throws -> VerifyReport {
            let json: [String: Any] = [
                "ok": failures.isEmpty, "verdict": "", "repo_slug": "web-app", "server": "notion", "expected_endpoint": "",
                "failures": failures, "warnings": warnings,
                "live_probe": ["endpoint": "", "http_status": 200, "upstream_tool_count": tools, "latency_ms": time] as [String: Any],
            ]
            return try JSONDecoder().decode(VerifyReport.self, from: JSONSerialization.data(withJSONObject: json))
        }
        try expect(try report().success == "14 tools, 212 ms" && report().problems.isEmpty, "a result in a few words")
        try expect(try report(tools: 1, time: 2310).success == "1 tool, \(2.3.formatted(.number.precision(.fractionLength(1)))) s", "one tool, seconds")

        // The texts of `mcpscope verify`, and what the page says instead.
        let words: [(String, String, TestProblem.Repair)] = [
            (#"daemon unreachable (unix): dial unix: connect: no such file"#, "The service is not running.", .startService),
            (#"server "notion-id" is not registered in daemon"#, "The service does not know notion yet.", .restartService),
            (#"server "notion-id" is currently disabled (kill switch ON)"#, "notion is paused everywhere.", .resume),
            (#"server "notion-id" requires sign-in (oauth=sign_in_required)"#, "notion needs a sign-in.", .signIn),
            (#"server "notion-id" is missing a vaulted header secret (status=header_missing); run `mcpscope vault set-header`"#,
             "notion needs a key.", .enterKey),
            // The answer of a server can hold any other text.
            ("loopback MCP probe failed: server says it requires sign-in", "notion did not answer: server says it requires sign-in", .tryAgain),
            ("loopback endpoint returned 0 upstream tools", "notion offers no tools. Is it on in this repository?", .tryAgain),
            (#"mcpscope_list does not include "notion""#, "The gateway does not offer notion here.", .tryAgain),
            ("loopback endpoint missing X-MCPScope-Instance header (another service may be on this port)",
             "Another program answers on MCPScope's port.", .tryAgain),
            (#"Global codex server "notion" (https://mcp.notion.com/mcp) shadows or duplicates "notion" across all repos"#,
             "notion is also set up outside MCPScope, in the global settings of Codex.", .review),
            ("notion (claude) still points directly to https://mcp.notion.com/mcp instead of MCPScope",
             "notion is also set up outside MCPScope, in the Claude Code settings here.", .review),
            ("notion (agy) uses the wrong repo or broker ID", "A config file here points to another repository.", .rewriteFiles),
            ("CRITICAL: failed to re-enable notion-id (run `mcpscope kill notion off`): timeout", "notion is still paused after the test.", .resume),
            ("something new", "something new", .tryAgain),
        ]
        for (failure, text, repair) in words {
            let problems = try report([failure]).problems
            try expect(problems.map(\.text) == [text] && problems.map(\.repair) == [repair], "\(text), not \(problems)")
        }
        let old = try report(["claude config check failed: no", "loopback MCP probe failed: x", "codex config check failed: no"])
        try expect(old.problems.map(\.text) == ["The \(["Claude Code", "Codex"].formatted()) settings here do not point to MCPScope.",
                                                "notion did not answer: x"], "one line for two agents, and every reason")
        try expect(old.success == nil, "no success")
        let notes = try report([], [#"Codex global config lacks trust_level = "trusted" for /tmp/web-app"#, "something else"]).notes
        try expect(notes.first?.hasPrefix("Codex does not trust this folder yet") == true && notes.last == "something else", "notes: \(notes)")
    }

    static func checkRepositoryAgents() throws {
        func repo(_ vendors: [String]) throws -> RepoRow {
            let list = vendors.map { "\"\($0)\"" }.joined(separator: ",")
            return try decode(#"{"slug":"web-app","path":"/tmp/web-app","vendors":[\#(list)],"servers":[],"worktrees":[]}"#)
        }
        let two = try repo(["codex", "claude"])
        try expect(two.agentChoices.map(\.name) == ["Claude Code", "Codex", "Antigravity", "OpenCode"], "always the same order")
        try expect(two.agentChoices.map(\.isOn) == [true, true, false, false] && two.agentChoices.allSatisfy(\.canChange), "two agents")
        try expect(two.agents(turning: "claude", on: false) == ["codex"] && two.agents(turning: "agy", on: true) == ["claude", "codex", "agy"],
                   "the agents after a click")
        let one = try repo(["codex"])
        try expect(one.agentChoices.filter { !$0.canChange }.map(\.id) == ["codex"], "the last agent stays")
        try expect(one.agentChoices[1].explanation(in: "web-app").contains("disconnect"), "why the last agent stays")
        let new = try repo(["claude", "robot"])
        try expect(new.agentChoices.last?.name == "robot" && new.agents(turning: "claude", on: false) == ["robot"], "an agent of a newer version")
        for file in [".mcp.json", ".codex/config.toml", ".agents/plugins/mcpscope-repo", ".opencode/opencode.json"] {
            try expect(new.agentFiles.contains(file), file)
        }
    }

    // MARK: Pages

    static func checkRepositoryPages() async throws {
        let cli = RepositoryBackend()
        let store = makeStore(cli)
        try expect(store.repositoryPage(for: "web-app") == .noState, "nothing is known yet")
        await store.refresh().value
        try expect(store.repositoryPage(for: nil) == .noRepository, "no repository")

        cli.repos = [
            cli.repo("repo-10", servers: [cli.remote("notion")]), cli.repo("repo-9"),
            cli.repo("docs-site", servers: [cli.remote("notion")], ["track_only": true, "vendors": [String]()]),
            cli.repo("mobile-app", servers: [cli.remote("notion")], ["path_exists": false]),
        ]
        await store.refresh().value
        func kind(_ slug: String?) -> String { String(describing: store.repositoryPage(for: slug)).prefix { $0 != "(" }.description }
        try expect(kind("repo-10") == "normal" && kind("repo-9") == "withoutServers" && kind("docs-site") == "readOnly"
            && kind("mobile-app") == "missing", "the four forms of the page")
        try expect(store.repositoryPage(for: "gone") == .notConnected("gone"), "a link to an unknown repository")
        try expect(store.reposByName.map(\.slug) == ["docs-site", "mobile-app", "repo-9", "repo-10"], "9 before 10")
        try expect(kind(nil) == "readOnly", "the first one without a last one")
        store.route = .repos("repo-10")
        store.route = .repos()
        try expect(kind(nil) == "normal", "the last one")

        cli.repos = []
        cli.attention = [["code": "home_legacy", "severity": "critical", "title": "Your data must move once"]]
        await store.refresh().value
        try expect(store.repositoryPage(for: nil) == .noState, "a problem that hides the repositories")
    }

    // MARK: Modes

    static func checkRepositoryModes() async throws {
        let cli = RepositoryBackend()
        let own = cli.remote("slack", ["auth_tier": "vendor_managed"]), command = cli.local("playwright", isAllowed: false)
        cli.catalog = [cli.remote("figma"), cli.remote("notion"), command, own, cli.remote("other", ["auth_tier": "none"])]
        cli.repos = [
            cli.repo("web-app", servers: [cli.remote("notion"), command, cli.local("postgres-local"), own]),
            cli.repo("api-server", servers: [cli.remote("notion"), cli.remote("linear", ["exposure": "gateway"])], ["gateway_enabled": false]),
            cli.repo("docs-site", servers: [cli.remote("notion")], ["track_only": true, "vendors": [String]()]),
        ]
        let store = makeStore(cli)
        await store.refresh().value
        func mode(_ server: String, _ repo: String) throws -> ServerMode? { try store.mode(of: row(store, server, repo), in: store.repo(repo)!) }

        try expect(try mode("notion", "web-app")?.canChoose == true && mode("notion", "web-app")?.current == .native, "a choice")
        try expect(try mode("slack", "web-app") == nil && mode("notion", "docs-site") == nil, "no mode without a switch")
        let off = try mode("notion", "api-server")
        try expect(off?.canChoose == false && off?.explanation.contains("gateway off for api-server") == true, "why Live is not possible")
        try expect(try mode("linear", "api-server")?.canChoose == true, "the way back from Live is always open")
        try expect(try row(store, "playwright", "web-app").asksBeforeLive && !row(store, "postgres-local", "web-app").asksBeforeLive
            && !row(store, "notion", "web-app").asksBeforeLive, "a question only for a command that is not allowed yet")
        try expect(store.addableServers(for: store.repo("web-app")!).map(\.name) == ["figma"], "no own sign-in in the Add menu")

        func live(_ server: [String: Any]) throws -> String {
            try JSONDecoder().decode(RepoServerRow.self, from: JSONSerialization.data(withJSONObject: server)).title(of: .gateway)
        }
        let titles = try [cli.remote("a"), cli.remote("a", ["enabled": false]), cli.local("a", isAllowed: false).merging(["enabled": false]) { $1 },
                          cli.remote("a", ["enabled": false, "exposure": "gateway"])].map(live)
        try expect(titles == ["Live", "Turn On Live", "Turn On Live…", "Live"], "what a click on Live does: \(titles)")

        // Live also turns the server on. The way back keeps the switch.
        let fake = FakeBackend()
        let second = makeStore(fake)
        await second.refresh().value
        let repo = second.repo("web-app")!
        fake.on["web-app"]?["notion"] = false
        await second.refresh().value
        second.setMode(.gateway, of: try row(second, "notion", "web-app"), in: repo)
        try await eventually("a live server") { fake.calls.contains("toggle web-app notion on gateway") }
        await second.refresh().value
        await second.setServer("notion", in: "web-app", on: false).value
        second.setMode(.native, of: try row(second, "notion", "web-app"), in: repo)
        try await eventually("a server that stays off") { fake.calls.contains("toggle web-app notion off native") }
        second.setMode(.gateway, of: try row(second, "playwright", "web-app"), in: repo)
        try expect(second.confirmation?.command == "npx @playwright/mcp" && !fake.calls.contains { $0.contains("playwright") }, "a question first")
    }

    // MARK: Tests

    static func checkRepositoryTestReasons() async throws {
        let cli = RepositoryBackend()
        cli.repos = [cli.repo("web-app", servers: [
            cli.remote("figma", ["enabled": false]), cli.remote("github", ["auth_tier": "vaulted_header", "oauth_status": "header_missing"]),
            cli.remote("linear", ["oauth_status": "sign_in_required"]), cli.remote("notion"), cli.local("playwright", isAllowed: false),
            cli.remote("sentry", ["killed": true, "oauth_status": "disabled"]), cli.remote("slack", ["auth_tier": "vendor_managed"]),
        ])]
        let store = makeStore(cli)
        await store.refresh().value
        let repo = store.repo("web-app")!
        let reasons = repo.servers.map { store.whyNotTested($0) ?? "" }
        for (reason, word) in zip(reasons, ["off here", "key", "signed out", "", "on their own", "paused", "on its own"]) {
            try expect(word.isEmpty ? reason.isEmpty : reason.contains(word), "\(word): \(reason)")
        }
        try expect(store.whyNothingToTest(in: repo) == nil, "one server is enough")
        try expect(repo.servers.allSatisfy { store.fact(about: $0, in: repo) == nil }, "no facts before the first test")
        await store.testConnections(in: "web-app").value
        try expect(cli.calls == ["verify web-app notion"], "no test that can only fail: \(cli.calls)")
        // figma is off. The others say why they were left out.
        let facts = repo.servers.map { store.fact(about: $0, in: repo) }
        try expect(facts.map { $0?.text } == [nil] + ["Not tested", "Not tested", "Works", "Not tested", "Not tested", "Not tested"], "what the rows say: \(facts)")
        try expect(facts[1]?.reason?.contains("key") == true && facts[3]?.glyph == .fine && facts[3]?.reason == nil, "why a row has no result")
        try expect(facts[3]?.spoken == "Works" && facts[1]?.spoken == "Not tested", "what VoiceOver says")

        cli.isRunning = false
        await store.refresh().value
        try expect(store.whyNothingToTest(in: store.repo("web-app")!) == "The service is not running.", "why there is no test")
    }

    static func checkRepositoryTestResults() async throws {
        let cli = FakeBackend()
        cli.signedOut = []
        let store = makeStore(cli)
        await store.refresh().value
        func result(_ server: String, _ repo: String = "web-app") -> TestResult? { store.testResult(of: server, in: repo) }
        func testAll() async {
            await store.testConnections(in: "web-app").value
            await store.testConnections(in: "docs-site").value
        }

        try expect(result("notion") == nil && store.testedText(of: store.repo("web-app")!) == nil, "nothing before the first test")
        cli.held = ["verify"]
        let tests = store.testConnections(in: "web-app")
        try expect(result("notion")?.isRunning == true && result("linear")?.isRunning == true && result("playwright") == nil,
                   "every row says at once that its test comes")
        try expect(store.isTesting(store.repo("web-app")!) && !store.isTesting(store.repo("docs-site")!), "tests in one repository")
        try await eventually("two tests") { cli.count("verify web-app notion") + cli.count("verify web-app linear") == 2 }
        cli.release()
        await tests.value
        try expect(result("notion")?.problems.map(\.text) == ["no answer"] && result("notion")?.isRunning == false, "a result")
        let date = result("notion")?.date
        try expect(date != nil && store.testedText(of: store.repo("web-app")!)?.hasPrefix("Tested at ") == true, "when it was")
        try expect(store.testedText(of: store.repo("web-app")!, now: Date(timeIntervalSinceNow: 3 * 24 * 3600))?.hasPrefix("Tested on ") == true,
                   "a date on another day")

        // What the rows say.
        let repo = store.repo("web-app")!
        func fact(_ server: String) throws -> ServerFact? { store.fact(about: try row(store, server, "web-app"), in: repo) }
        try expect(try fact("notion")?.text == "Test failed" && fact("notion")?.glyph == .problem, "a failed test")

        // The old result stays while the next test runs.
        cli.held = ["verify"]
        let again = store.testConnection(of: "notion", in: "web-app")
        try expect(result("notion")?.isRunning == true && result("notion")?.problems.isEmpty == false, "the last result during a test")
        cli.release()
        await again.value

        // A result says nothing after a change of what it depends on. Other rows keep theirs.
        await store.setServer("notion", in: "web-app", on: false).value
        try expect(result("notion") == nil && result("linear") != nil, "no result after a switch")
        try expect(try fact("notion") == nil, "no facts about a server that is off")
        store.undoLastSwitch()
        try await eventually("the old switch") { store.repo("web-app")?.servers.first { $0.name == "notion" }?.enabled == true }
        try expect(result("notion") == nil, "no old result, although the switch is back")
        await testAll()
        await store.setPaused(true, server: "notion").value
        try expect(result("notion") == nil && result("notion", "docs-site") == nil && result("linear") != nil, "no result after a pause")
        await store.setPaused(false, server: "notion").value
        await testAll()
        await store.rewriteConfigFiles().value
        try expect(result("notion") == nil && result("linear") == nil && result("notion", "docs-site") == nil, "no result about old files")
        await testAll()
        cli.instance = "second"
        await store.refresh().value
        try expect(result("notion") == nil, "no result about a service that has started again")
        await testAll()
        cli.signedOut = ["linear"]
        cli.revision += 1
        await store.refresh().value
        try expect(result("linear") == nil && result("notion") != nil, "no result after a sign-out")

        // A test that runs during the change ends without a result.
        cli.held = ["verify"]
        let late = store.testConnection(of: "notion", in: "web-app")
        try await eventually("the test") { !cli.held.isEmpty && cli.calls.last == "verify web-app notion" }
        await store.setServer("notion", in: "web-app", on: false).value
        await store.setServer("notion", in: "web-app", on: true).value
        cli.release()
        await late.value
        try expect(result("notion")?.success == nil && result("notion")?.problems.isEmpty != false, "no result about the old state")

        // The pause test changes the state itself and still has a result.
        await store.testConnection(of: "notion", in: "web-app", includingPause: true).value
        try expect(result("notion")?.problems.map(\.text) == ["no answer"] && result("notion")?.date != nil, "the result of a pause test")
        cli.failures["verify"] = "broken"
        await store.testConnection(of: "notion", in: "web-app").value
        try expect(result("notion")?.problems.map(\.text) == ["broken"], "why a test could not run")
    }

    static func checkRepositoryRepairs() async throws {
        let cli = RepositoryBackend(), host = FakeHost()
        cli.repos = [cli.repo("web-app", servers: [cli.remote("figma"), cli.remote("notion")])]
        let store = makeStore(cli, host: host)
        await store.refresh().value
        await store.testConnection(of: "notion", in: "web-app").value
        cli.calls = []
        store.repair(.rewriteFiles, for: "notion", in: "web-app")
        try expect(store.isRepairing(.rewriteFiles, for: "notion", in: "web-app"), "one click is enough")
        try await eventually("new files, then the same test") { cli.calls == ["render web-app", "verify web-app notion"] }
        store.repair(.enterKey, for: "notion", in: "web-app")
        try expect(store.keyRequest == "notion" && store.route == .servers("notion") && host.opened == ["window"], "the form for the key")
    }

    // MARK: Sidebar

    static func checkSidebar() async throws {
        let cli = RepositoryBackend()
        cli.repos = [
            cli.repo("web-app", servers: [cli.remote("notion"), cli.remote("sentry", ["enabled": false])]),
            cli.repo("docs-site", servers: [cli.remote("notion")], ["track_only": true, "vendors": [String]()]),
            cli.repo("mobile-app", servers: [cli.remote("notion")], ["path_exists": false]), cli.repo("api-server", servers: [cli.remote("sentry")]),
        ]
        func item(_ severity: String, _ more: [String: Any] = [:]) -> [String: Any] {
            ["code": "x", "severity": severity, "title": "x"].merging(more) { $1 }
        }
        let store = makeStore(cli)
        try expect(store.serviceLine.text == "Reading the state…", "no word about the service before the first status")
        func glyphs(_ attention: [[String: Any]]) async -> [StateGlyph?] {
            cli.attention = attention
            await store.refresh().value
            return store.reposByName.map(store.glyph)
        }
        // api-server, docs-site, mobile-app, web-app
        var found = await glyphs([item("warning", ["server": "notion"])])
        try expect(found == [nil, nil, nil, .problem], "only where agents miss the server: \(found)")
        found = await glyphs([item("warning", ["repo": "mobile-app"]), item("info", ["server": "notion"])])
        try expect(found == [nil, nil, .problem, nil], "the missing folder, and no alarm for a pause: \(found)")
        found = await glyphs([item("critical")])
        try expect(found == [nil, nil, nil, nil], "the service has its own line: \(found)")

        try expect(store.serviceLine.glyph == .fine && store.serviceLine.text == "Service running", "a quiet line")
        _ = await glyphs([item("warning", ["code": "service_outdated"])])
        try expect(store.serviceLine.glyph == .problem, "an old service")
        cli.isRunning = false
        await store.refresh().value
        try expect(store.serviceLine.glyph == .critical && store.serviceLine.text == "Service stopped", "a stopped service")
    }
}

/// Repositories and servers of every kind, as the status reports them.
@MainActor
private final class RepositoryBackend: PartialBackend {
    var repos: [[String: Any]] = []
    var catalog: [[String: Any]] = []
    var attention: [[String: Any]] = []
    var isRunning = true
    var calls: [String] = []

    func remote(_ name: String, _ more: [String: Any] = [:]) -> [String: Any] {
        ["name": name, "transport": "http", "auth_tier": "broker", "oauth_status": "authenticated", "broker_alive": true, "killed": false,
         "enabled": true, "exposure": "native"].merging(more) { $1 }
    }

    func local(_ name: String, isAllowed: Bool = true) -> [String: Any] {
        ["name": name, "transport": "stdio", "auth_tier": "none", "stdio_mode": "shim", "allow_daemon_stdio": isAllowed, "command": "npx",
         "broker_alive": false, "killed": false, "enabled": true, "exposure": "native"]
    }

    func repo(_ slug: String, servers: [[String: Any]] = [], _ more: [String: Any] = [:]) -> [String: Any] {
        ["slug": slug, "path": "/tmp/\(slug)", "abs_path": "/tmp/\(slug)", "path_exists": true, "vendors": ["claude", "codex"], "track_only": false,
         "gateway_enabled": true, "worktrees": [], "servers": servers].merging(more) { $1 }
    }

    func status() async throws -> StatusSnapshot {
        let json: [String: Any] = [
            "version": "0.4.0", "manifest_path": "", "broker_reachable": isRunning, "broker_transport": "unix", "broker_url": "", "instance_id": "a",
            "revision": 1, "catalog": catalog, "repos": repos, "attention": attention,
        ]
        return try JSONDecoder().decode(StatusSnapshot.self, from: JSONSerialization.data(withJSONObject: json))
    }

    func verify(repo: String, server: String, killTest: Bool) async throws -> VerifyReport {
        calls.append("verify \(repo) \(server)")
        let json: [String: Any] = ["ok": true, "verdict": "READY", "repo_slug": repo, "server": server, "expected_endpoint": "",
                                   "failures": [], "warnings": []]
        return try JSONDecoder().decode(VerifyReport.self, from: JSONSerialization.data(withJSONObject: json))
    }

    func render(repo: String) async throws { calls.append("render \(repo)") }
}
