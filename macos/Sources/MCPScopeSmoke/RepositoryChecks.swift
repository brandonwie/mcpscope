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
        try await checkRepositoryAnswers()
        try await checkRepositoryNewService()
        try await checkRepositoryUnreadable()
        try await checkRepositoryModes()
        try await checkRepositoryTestReasons()
        try await checkRepositoryTestResults()
        try await checkRepositorySharedFindings()
        try await checkRepositoryRepairs()
        try await checkRepositoryRefusedFiles()
        try await checkSidebar()
    }

    private static func makeStore(_ cli: any Backend, host: FakeHost? = nil, timing: AppStore.Timing = .init()) -> AppStore {
        AppStore(backend: cli, host: host, preferences: AppPreferences(defaults: MemoryDefaults()), timing: timing)
    }

    private static func row(_ store: AppStore, _ server: String, _ repo: String) throws -> RepoServerRow {
        guard let row = store.repo(repo)?.servers.first(where: { $0.name == server }) else {
            throw Failure(description: "no \(server) in \(repo)")
        }
        return row
    }

    // MARK: Words

    static func checkRepositoryTestWords() throws {
        func report(_ failures: [String] = [], _ warnings: [String] = [], tools: Int = 14, time: Int = 212, more: [String: Any] = [:]) throws -> VerifyReport {
            let json: [String: Any] = [
                "ok": failures.isEmpty, "verdict": "", "repo_slug": "web-app", "server": "notion", "expected_endpoint": "",
                "failures": failures, "warnings": warnings,
                "live_probe": ["endpoint": "", "http_status": 200, "upstream_tool_count": tools, "latency_ms": time] as [String: Any],
            ]
            return try JSONDecoder().decode(VerifyReport.self, from: JSONSerialization.data(withJSONObject: json.merging(more) { $1 }))
        }
        try expect(try report().success == "14 tools, 212 ms" && report().problems.isEmpty, "a result in a few words")
        try expect(try report(more: ["live_probe": NSNull()]).success == "Works", "a test without numbers")
        let pause = ["attempted": true, "passed": true, "tools_before_kill": 5, "tools_while_killed": 0, "tools_after_restore": 5, "restored_enabled": true, "detail": ""] as [String: Any]
        try expect(try report(more: ["kill_test": pause]).notes == ["The pause of notion works too."], "a test with a pause")
        try expect(try report(more: ["ok": false]).problems.map(\.text) == ["The test failed."], "a failure without a reason")
        try expect(try report(tools: 1, time: 2310).success == "1 tool, \(2.3.formatted(.number.precision(.fractionLength(1)))) s", "one tool, seconds")
        try expect(try report(tools: 3, time: 0).success == "3 tools, < 1 ms", "the same words as in Activity")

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
            ("loopback MCP probe failed: the server has more than 100 pages of tools", "notion has more than 100 pages of tools.", .tryAgain),
            (#"loopback MCP probe failed: Post "http://127.0.0.1:8787/mcp/r/web-app/s/notion": context deadline exceeded (Client.Timeout exceeded while awaiting headers)"#,
             "notion did not answer in time. Try again later, or check your network.", .tryAgain),
            ("read local token: lstat /tmp/run/local: no such file or directory", "MCPScope cannot read its local key.", .restartService),
            ("loopback endpoint returned 0 upstream tools", "notion has no tools.", .tryAgain),
            (#"mcpscope_list does not include "notion""#, "The gateway does not offer notion here.", .tryAgain),
            ("loopback endpoint missing X-MCPScope-Instance header (another service may be on this port)",
             "Another program answers on MCPScope’s port.", .tryAgain),
            ("something new", "something new", .tryAgain),
        ]
        for (failure, text, repair) in words {
            let problems = try report([failure]).problems
            try expect(problems.map(\.text) == [text] && problems.map(\.repair) == [repair], "\(text), not \(problems)")
        }

        // The service has words for people already. What the app can do is a button, and not a command.
        let ofService: [(String, String, TestProblem.Repair)] = [
            ("notion has a problem of its own (HTTP 503). Try again later", "notion has a problem of its own (HTTP 503). Try again later.", .tryAgain),
            ("notion does not accept the sign-in any more. Open MCPScope and choose Sign In for notion, or run: mcpscope login notion",
             "notion does not accept the sign-in any more.", .signIn),
            ("notion does not accept the saved API key. Open MCPScope and choose Enter Key for notion, or run: mcpscope vault set-header notion X --value-stdin",
             "notion does not accept the saved API key.", .enterKey),
            ("notion is paused everywhere. Open MCPScope and choose Resume for notion, or run: mcpscope resume notion", "notion is paused everywhere.", .resume),
            ("notion is off in web-app. Open MCPScope and turn it on for web-app, or run: mcpscope on notion --repo web-app", "notion is off in web-app.", .tryAgain),
            ("The service does not have the environment variable KEY, and notion needs it. Set it for the service, and restart the service with: mcpscope service restart",
             "The service does not have the environment variable KEY, and notion needs it. Set it for the service, and restart the service.", .restartService),
            ("notion refused the connection. Check that it runs, and the address with: mcpscope status",
             "notion refused the connection. Check that it runs, and the address.", .tryAgain),
            ("notion.example was not found. Check the address with: mcpscope status, or your network", "notion.example was not found. Check the address, or your network.", .tryAgain),
        ]
        for (error, text, repair) in ofService {
            let problems = try report(["loopback MCP probe failed: MCPScope: " + error]).problems
            try expect(problems.map(\.text) == [text] && problems.map(\.repair) == [repair], "\(text), not \(problems)")
        }
        let two = "Claude Code and Codex"
        let old = try report(["claude config check failed: no", "loopback MCP probe failed: x", "codex config check failed: no"])
        try expect(old.problems.map(\.text) == ["The \(two) settings here do not point to MCPScope.", "notion did not answer: x"],
                   "one line for two agents, and every reason")
        try expect(old.success == nil, "no success")

        // The words of a conflict change with every version of the CLI. Its code does not.
        func found(_ conflicts: [(code: String, agent: String)], _ others: [String] = []) throws -> VerifyReport {
            let texts = conflicts.indices.map { "text \($0)" }
            return try report(others + texts, more: ["conflicts": zip(conflicts, texts).map { conflict, text in
                ["severity": "critical", "code": conflict.code, "vendor": conflict.agent, "server": "notion", "message": text]
            }])
        }
        let codes: [(String, String, TestProblem.Repair)] = [
            ("direct_url_bypassing_broker", "Codex reaches notion directly here, not through MCPScope.", .review),
            ("wrong_broker_endpoint", "The entry for notion in the Codex settings here belongs to another repository or server.", .rewriteFiles),
            ("global_direct_shadows_or_duplicates", "notion is also set up outside MCPScope, in the global settings of Codex.", .review),
            ("a_new_code", "text 0", .tryAgain),
        ]
        for (code, text, repair) in codes {
            let problems = try found([(code, "codex")]).problems
            try expect(problems.map(\.text) == [text] && problems.map(\.repair) == [repair], "\(code): \(problems)")
        }
        let conflict = ["severity": "critical", "code": "codex_does_not_start", "vendor": "codex", "server": "notion",
                        "message": "Codex does not start in web-app.", "remediation": "Take away what MCPScope left: mcpscope adopt ~/dev/web-app"]
        let stopped = try report([conflict["message"]!], more: ["conflicts": [conflict]])
        try expect(stopped.problems.map(\.repair) == [.review], "a review can take the old entry away: \(stopped.problems)")
        let direct = "direct_url_bypassing_broker", both = [(direct, "claude"), (direct, "codex")]
        try expect(try found(both, ["claude config check failed: x", "codex config check failed: x"]).problems.map(\.text)
            == ["\(two) reach notion directly here, not through MCPScope."], "one line for one cause")
        try expect(try found([(direct, "claude")], ["claude config check failed: x", "codex config check failed: x"]).problems.map(\.repair)
            == [.rewriteFiles, .review], "the other agent has a problem of its own")

        // The folder and its worktree each have the same two problems. The status has a row about one of them.
        let doubled = ["codex_missing_trust_row": "codex", "claude_project_entry_shadows": "claude"].flatMap { code, agent in
            (0..<2).map { ["severity": "warning", "code": code, "vendor": agent, "server": "notion", "message": "\(code) \($0)"] }
        }
        let notes = try report([], doubled.map { $0["message"]! } + ["something else"], more: ["conflicts": doubled]).notes
        try expect(notes == ["Claude Code has its own entry for notion in this folder, and it can win over this one.", "something else"],
                   "each note once, and nothing that the status says: \(notes)")

        func pauseTest(_ text: String, isBack: Bool) throws -> VerifyReport {
            try report([text], more: ["kill_test": ["attempted": true, "passed": false, "tools_before_kill": 5, "tools_while_killed": 5,
                                                    "tools_after_restore": 5, "restored_enabled": isBack, "detail": text] as [String: Any]])
        }
        try expect(try pauseTest("failed to re-enable notion: timeout", isBack: false).problems.map(\.repair) == [.resume], "a server that is still paused")
        try expect(try pauseTest("5 tools were left", isBack: true).problems.map(\.text) == ["The pause test of notion failed: 5 tools were left"],
                   "a pause that did not work")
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
        try expect(new.agentChoices.last?.name == "Robot" && new.agents(turning: "claude", on: false) == ["robot"], "an agent of a newer version")
        for file in [".mcp.json", ".codex/config.toml", ".agents/plugins/mcpscope-repo", ".opencode/opencode.json"] {
            try expect(new.agentFiles.contains(file), file)
        }
        // MCPScope writes no file for an agent that is off, and ~/.claude.json only when the user has chosen that in Connect.
        try expect(one.agentFiles == two.agentFiles && !one.agentFiles.contains("MCPScope writes .mcp.json"), "a rule, on or off")
        try expect(!two.agentChoices[0].explanation(in: "web-app").contains("~/.claude.json"), "no promise that a click does not keep")

        // Codex asks for the tools of a server only at the start of a chat.
        try expect(two.whenAgentsNotice.contains("Codex also needs one") && one.whenAgentsNotice.contains("new Codex chat")
            && !new.whenAgentsNotice.contains("Codex") && new.whenAgentsNotice.contains("new server"),
            "when the agents notice a switch: \(two.whenAgentsNotice)")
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

    // MARK: Answers

    /// The first line must not say that everything works while a row below it says something else.
    static func checkRepositoryAnswers() async throws {
        let cli = RepositoryBackend(), store = makeStore(cli)
        func lines(_ servers: [[String: Any]], _ more: [String: Any] = [:]) async -> [Answer.Line] {
            cli.repos = [cli.repo("web-app", servers: servers, more)]
            await store.refresh().value
            return store.answer(for: .repo("web-app")).lines
        }
        func text(_ line: Answer.Line?) -> String { "\(line?.title ?? "")|\(line?.detail ?? "")" }

        var answer = await lines([cli.remote("notion"), cli.remote("sentry", ["enabled": false])])
        try expect(answer.count == 1 && text(answer.first) == "Everything works|1 server ready for your agents", "one server: \(answer)")
        answer = await lines([cli.remote("sentry", ["enabled": false])])
        try expect(text(answer.first) == "Everything works|No server is on here.", "no server is on: \(answer)")

        let slack = cli.remote("slack", ["auth_tier": "vendor_managed"]), sentry = cli.remote("sentry", ["killed": true])
        answer = await lines([slack, cli.remote("sentry", ["enabled": false])])
        try expect(text(answer.first) == "Everything works|Each agent signs in to slack on its own.", "own sign-in: \(answer)")
        answer = await lines([sentry])
        try expect(text(answer.first) == "Everything works|sentry is paused.", "a pause before the status has its line: \(answer)")
        cli.attention = [["code": "server_paused", "severity": "info", "title": "sentry is paused everywhere", "server": "sentry", "action": "resume"]]
        answer = await lines([sentry, slack])
        try expect(answer.map(\.title) == ["sentry is paused everywhere"] && answer[0].button == "Resume", "only the pause: \(answer)")
        answer = await lines([sentry, cli.remote("notion")])
        try expect(answer.map(\.title) == ["Everything works", "sentry is paused everywhere"], "the rest works: \(answer)")

        // Nothing but the gateway brings a live server to the agents.
        let linear = cli.remote("linear", ["exposure": "gateway"]), withoutGateway = ["gateway_enabled": false]
        let lost = "No agent gets linear in web-app"
        cli.catalog = [cli.remote("linear", ["tool_count": 8])]
        cli.attention = [["code": "gateway_off", "severity": "warning", "title": lost, "detail": "The gateway is off. Agents need it for live servers.", "repo": "web-app",
                          "command": "mcpscope toggle web-app linear on --exposure native", "effect": "After the command, new sessions get linear."]]
        answer = await lines([linear, cli.remote("notion")], withoutGateway)
        let repo = store.repo("web-app")!, row = try row(store, "linear", "web-app")
        try expect(store.state(of: row, in: repo)?.word == "Not working" && store.mode(of: row, in: repo)?.explanation.contains("No agent gets linear") == true,
                   "a live server without the gateway")
        try expect(answer.map(text) == ["\(lost)|The gateway is off. Agents need it for live servers. Choose In New Sessions below."] && answer[0].button == nil,
                   "the repair on the repository page: \(answer)")
        try expect(store.panelLines.map(\.title) == [lost] && store.panelLines[0].detail == "The gateway is off."
            && store.overall == .needsAttention(1) && store.glyph(of: repo) == .problem, "the panel, icon and sidebar agree")
        try expect(store.overviewAnswer.lines.map(text) == ["\(lost)|The gateway is off. Agents need it for live servers."] && store.overviewProblemCount == 1
            && store.healthSummary.findings.map(\.title) == [lost] && store.overviewAnswer.headline.button == "Show Details", "one warning on each page")
        let use = store.use(of: "linear"), standing = store.answer(for: .server("linear")).headline
        try expect(use.active.isEmpty && use.all == ["web-app"] && standing.title == lost && standing.glyph == .problem
            && store.state(of: store.server("linear")!) == ServerState("Not working", .problem),
                   "Servers agrees with Overview, Panel, and Repository: \(standing)")
        cli.repos.append(cli.repo("docs-site", servers: [linear]))
        await store.refresh().value
        let withOther = store.answer(for: .server("linear")).headline
        try expect(store.use(of: "linear").active == ["docs-site"] && withOther.title == lost && withOther.glyph == .problem
            && withOther.detail == "The gateway is off. Agents need it for live servers. Choose In New Sessions below." && withOther.button == nil,
                   "another working repository must not hide the cut-off one: \(withOther)")
        cli.attention.append(["code": "sign_in_required", "severity": "warning", "title": "linear needs a sign-in", "server": "linear", "action": "sign_in"])
        await store.refresh().value
        try expect(store.answer(for: .repo("web-app")).lines.map(\.title) == [lost], "only docs-site misses the sign-in")
        cli.attention = []
        cli.catalog = []

        // The status does not know what a connection test has found.
        cli.reports = ["figma": ["ok": false, "failures": ["no"]], "notion": ["ok": false, "failures": ["no"]]]
        _ = await lines([cli.remote("figma"), cli.remote("linear"), cli.remote("notion"), cli.remote("sentry", ["enabled": false])])
        await store.testConnection(of: "figma", in: "web-app").value
        try expect(store.answer(for: .repo("web-app")).lines.map(\.title) == ["The connection test of figma failed"], "one failed test")
        await store.testConnections(in: "web-app").value
        try expect(store.answer(for: .repo("web-app")).lines.map(\.title) == ["2 connection tests failed"], "two failed tests")
        try expect(store.glyph(of: store.repo("web-app")!) == .problem, "the sidebar agrees")
        cli.attention = [["code": "server_error", "severity": "warning", "title": "The last request to figma failed", "server": "figma"]]
        await store.refresh().value
        try expect(store.answer(for: .repo("web-app")).lines.map(\.title) == ["The last request to figma failed", "The connection test of notion failed"],
                   "one line for one server")
    }

    /// Shortly after its start the service may not know all servers yet. It is a problem only when it stays so.
    static func checkRepositoryNewService() async throws {
        let cli = RepositoryBackend()
        var timing = AppStore.Timing()
        timing.serviceStart = .milliseconds(60)
        let store = makeStore(cli, timing: timing)
        cli.repos = [cli.repo("web-app", servers: [cli.remote("linear"), cli.remote("notion", ["oauth_status": "unregistered"])])]
        cli.attention = [["code": "server_error", "severity": "warning", "title": "The service has not loaded notion", "server": "notion",
                          "action": "restart_service"]]
        func notion() throws -> ServerState? { store.state(of: try row(store, "notion", "web-app"), in: store.repo("web-app")!) }
        await store.refresh().value
        try expect(try notion()?.word == "Not loaded" && notion()?.glyph == .problem && store.answer().headline.button == "Restart",
                   "a service that has been there before the app: \(String(describing: try notion()))")

        cli.isRunning = false
        await store.refresh().value
        cli.isRunning = true
        await store.refresh().value
        try expect(try notion()?.word == "Starting…" && notion()?.glyph == nil && store.attention.isEmpty && store.glyph(of: store.repo("web-app")!) == nil,
                   "a service that has just started: \(String(describing: try notion()))")
        try expect(store.answer().headline.detail == "1 server ready in 1 repository", "only what the service knows is ready: \(store.answer())")
        try await eventually("the problem after some time") { store.attention.count == 1 }
        try expect(try notion()?.word == "Not loaded", "a server that the service still does not know")
    }

    static func checkRepositoryUnreadable() async throws {
        let cli = RepositoryBackend()
        cli.repos = [cli.repo("web-app", servers: [cli.remote("notion")])]
        cli.statusError = "parse manifest: unexpected end of JSON input"
        let store = makeStore(cli)
        await store.refresh().value
        try expect(store.serviceLine.text == "State unknown" && store.serviceLine.glyph == .problem && store.serviceLine.help == cli.statusError,
                   "nobody knows if the service runs: \(store.serviceLine)")
        try expect(store.answer().lines.map(\.detail) == [cli.statusError] && store.overall == .unreadable, "why, and no older state")
        try expect(store.serviceObstacle == "MCPScope cannot read its state.", "no word about a stopped service")
        try expect(store.repositoryPage(for: nil) == .noState && store.repositoryPage(for: "web-app") == .noState, "no word about the repositories")
        cli.statusError = nil
        await store.refresh().value
        try expect(store.serviceLine.text == "Service running" && store.answer(for: .repo("web-app")).headline.glyph == .fine, "a state that can be read")

        // The older state stays on the page, and the first line says that it is old.
        cli.statusError = "parse manifest: unexpected end of JSON input"
        await store.refresh().value
        let line = store.answer(for: .repo("web-app")).headline
        try expect(line.title == "MCPScope cannot read its state" && line.glyph == store.serviceLine.glyph && line.detail?.hasPrefix("You see the state from ") == true
            && line.detail?.hasSuffix("\n" + cli.statusError!) == true && line.button == "Try Again", "the first line: \(line)")
        try expect(store.serviceLine.text == "State unknown" && store.overall == .unreadable && store.problemCount == 1 && store.overviewProblemCount == 1
            && store.menuBarState.shape == .needsUser && store.repos.count == 1, "the foot of the sidebar, the badge and the menu bar")
        try expect(store.repositoryPage(for: "docs-site") == .noState, "nobody knows if it is connected now")
        (cli.statusError, cli.repos) = (nil, [])
        await store.refresh().value
        try expect(store.repositoryPage(for: nil) == .noRepository, "no repository")
        cli.statusError = "parse manifest: unexpected end of JSON input"
        await store.refresh().value
        try expect(store.repositoryPage(for: nil) == .noState, "no invitation while the state cannot be read")

        // The event stream is quiet when somebody repairs the settings file.
        let fake = FakeBackend()
        fake.signedOut = []
        var timing = AppStore.Timing()
        (timing.debounce, timing.poll, timing.hiddenPoll) = (.milliseconds(5), .milliseconds(20), .milliseconds(20))
        let live = makeStore(fake, timing: timing)
        await live.start().value
        fake.send(.hello(DaemonInfo(instanceID: "first", revision: 1)))
        try await eventually("a live connection") { live.connection == .live }
        fake.failures["status"] = "broken"
        await live.refresh().value
        try expect(live.loadError == "broken" && live.connection == .live, "a state that nobody can read")
        fake.failures = [:]
        try await eventually("the state again, without an event") { live.loadError == nil }
        await live.refresh().value
        let before = fake.count("status")
        try await Task.sleep(for: .milliseconds(150))
        try expect(fake.count("status") - before <= 1, "no timer after that, not \(fake.count("status") - before) more")
        live.stop()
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

        // A test of one server says nothing about the others, and a number of tools beside it would look like a result.
        cli.catalog = [cli.remote("figma", ["tool_count": 8]), cli.remote("notion", ["tool_count": 14])]
        for servers in [[], [cli.remote("figma"), cli.remote("notion")]] {
            cli.repos = [cli.repo("web-app", servers: servers)]
            await store.refresh().value
        }
        func words() -> [String?] { store.repo("web-app")!.servers.map { store.fact(about: $0, in: store.repo("web-app")!)?.text } }
        try expect(words() == ["8 tools", "14 tools"], "no test: \(words())")
        await store.testConnection(of: "figma", in: "web-app").value
        try expect(words() == ["Works", "Not tested"], "one test: \(words())")
        try expect(try store.fact(about: row(store, "notion", "web-app"), in: store.repo("web-app")!)?.reason == nil, "no reason against a test")

        try expect(store.serviceObstacle == nil, "a service that answers")
        cli.isRunning = false
        await store.refresh().value
        try expect(store.whyNothingToTest(in: store.repo("web-app")!) == "The service is not running." && store.serviceObstacle == "The service is not running.",
                   "why there is no test and no pause")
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
        try expect(store.state(of: try row(store, "notion", "web-app"), in: repo) == ServerState("Off from the next session", short: "Off next session"),
                   "sessions that run keep it")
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

        // Connecting a repository again writes its files, and the status shows no difference. Connect names it by its folder.
        cli.on["api-server"] = ["linear": true]
        await store.refresh().value
        await store.testConnections(in: "api-server").value
        try expect(result("linear", "api-server") != nil, "a result in a second repository")
        store.forgetTests(after: .repo("/tmp/api-server"))
        try expect(result("linear", "api-server") == nil && result("notion") != nil, "no result after connecting again")
        cli.on["api-server"] = nil
        await store.refresh().value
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

    /// One cause stands once above the list, with one button.
    static func checkRepositorySharedFindings() async throws {
        let cli = RepositoryBackend()
        cli.repos = [cli.repo("web-app", servers: ["figma", "github", "linear", "notion"].map { cli.remote($0) })]
        let files = "claude config check failed: no"
        cli.reports = [
            "figma": ["ok": false, "failures": [files, "loopback MCP probe failed: timeout"], "warnings": ["trust"]],
            "github": ["ok": false, "failures": [files]], "linear": ["warnings": ["trust", "only here"]],
        ]
        let store = makeStore(cli)
        await store.refresh().value
        let repo = store.repo("web-app")!
        await store.testConnection(of: "figma", in: "web-app").value
        try expect(store.sharedFindings(in: repo).isEmpty && store.firstTestProblem(in: repo)?.repair == .rewriteFiles, "one result shares nothing")
        await store.testConnections(in: "web-app").value
        let shared = store.sharedFindings(in: repo)
        try expect(shared.problems.map(\.text) == ["The Claude Code settings here do not point to MCPScope."] && shared.notes == ["trust"], "\(shared)")
        let rows = repo.servers.compactMap { store.testResult(of: $0.name, in: "web-app")?.without(shared) }
        try expect(rows.map { $0.problems.map(\.text) } == [["figma did not answer: timeout"], [], [], []] && rows.map(\.notes) == [[], [], ["only here"], []],
                   "what is left for the rows: \(rows)")
        try expect(store.firstTestProblem(in: repo) == shared.problems[0], "the button to press")

        // Try Again is for every server with this problem.
        cli.reports = ["figma": ["ok": false, "failures": ["busy"]], "notion": ["ok": false, "failures": ["busy"]]]
        await store.testConnections(in: "web-app").value
        cli.calls = []
        store.repair(store.sharedFindings(in: repo).problems[0], in: "web-app")
        try expect(store.isRepairing(store.sharedFindings(in: repo).problems[0], in: "web-app"), "the tests run")
        try await eventually("two tests") { cli.calls.sorted() == ["verify web-app figma", "verify web-app notion"] }

        // Another problem comes first. It has the prominent button.
        cli.attention = [["code": "server_error", "severity": "warning", "title": "linear fails", "server": "linear"]]
        await store.refresh().value
        try expect(store.firstTestProblem(in: repo) == nil, "one prominent button")
    }

    static func checkRepositoryRepairs() async throws {
        let cli = RepositoryBackend(), host = FakeHost()
        cli.repos = [cli.repo("web-app", servers: [cli.remote("figma"), cli.remote("notion")])]
        cli.reports = ["notion": ["ok": false, "failures": ["codex config check failed: no", #"server "notion" is missing a vaulted header secret"#]]]
        let store = makeStore(cli, host: host)
        await store.refresh().value
        await store.testConnection(of: "notion", in: "web-app").value
        let problems = store.testResult(of: "notion", in: "web-app")?.problems ?? []
        try expect(problems.map(\.repair) == [.rewriteFiles, .enterKey], "two problems: \(problems)")
        cli.calls = []
        store.repair(problems[0], in: "web-app")
        try expect(store.isRepairing(problems[0], in: "web-app"), "one click is enough")
        try await eventually("new files, then the same test") { cli.calls == ["render web-app", "verify web-app notion"] && !store.isTesting(store.repo("web-app")!) }
        host.hasOpenSheet = true
        store.repair(problems[1], in: "web-app")
        try expect(store.keyRequest == nil && store.route == .overview && host.opened == ["window"], "no second form over an open one")
        (host.hasOpenSheet, host.opened) = (false, [])
        store.repair(problems[1], in: "web-app")
        try expect(store.keyRequest == "notion" && store.route == .servers("notion") && host.opened == ["window"], "the form for the key")

        // The click on Resume makes the result old at once. The test still runs again.
        cli.catalog = [cli.remote("figma"), cli.remote("notion")]
        cli.reports["notion"] = ["ok": false, "failures": ["stuck"], "kill_test": [
            "attempted": true, "passed": false, "tools_before_kill": 5, "tools_while_killed": 0, "tools_after_restore": 0, "restored_enabled": false, "detail": "stuck",
        ] as [String: Any]]
        await store.testConnection(of: "notion", in: "web-app", includingPause: true).value
        guard let stuck = store.testResult(of: "notion", in: "web-app")?.problems.first, stuck.repair == .resume else {
            throw Failure(description: "expected a server that is still paused")
        }
        cli.calls = []
        store.repair(stuck, in: "web-app")
        try await eventually("no pause, then the same test") { cli.calls == ["kill notion off", "verify web-app notion"] }

        // The first lines of the page have some of these buttons already.
        let repo = store.repo("web-app")!
        try expect(store.repairsInAnswer(for: repo).isEmpty && store.repairsInAnswer(for: repo, server: "notion").isEmpty, "no button above the list")
        cli.attention = [["code": "server_error", "severity": "warning", "title": "x", "server": "notion", "action": "set_header"]]
        await store.refresh().value
        try expect(store.repairsInAnswer(for: repo, server: "notion") == [.enterKey] && store.repairsInAnswer(for: repo, server: "figma").isEmpty,
                   "Enter Key for this server only")
        cli.attention = [["code": "service_offline", "severity": "critical", "title": "x", "action": "start_service"]]
        cli.isRunning = false
        await store.refresh().value
        try expect(store.repairsInAnswer(for: repo) == [.startService], "one button that starts the service")
    }

    /// MCPScope does not write over the work of somebody else. The same button again would lead nowhere.
    static func checkRepositoryRefusedFiles() async throws {
        let cli = RepositoryBackend(), host = FakeHost()
        cli.repos = [cli.repo("web-app", servers: [cli.remote("figma"), cli.remote("notion")]), cli.repo("docs-site", servers: [cli.remote("notion")])]
        let failure = ["ok": false, "failures": ["claude config check failed: points to https://mcp.figma.example/mcp"]] as [String: Any]
        cli.reports = ["figma": failure, "notion": failure]
        cli.renderError = "mcpscope: could not write 1 file"
        func file(_ repo: String, _ agent: String, _ status: String, _ detail: String = "") -> [String: Any] {
            ["repo": repo, "vendor": agent, "path": "/tmp/\(repo)/\(agent)", "status": status, "detail": detail]
        }
        cli.files = [file("web-app", "claude", "refused_drift"), file("web-app", "codex", "unchanged"), file("docs-site", "agy", "refused_foreign")]
        let store = makeStore(cli, host: host)
        await store.refresh().value
        let repo = store.repo("web-app")!
        await store.testConnections(in: "web-app").value
        cli.calls = []
        store.repair(store.sharedFindings(in: repo).problems[0], in: "web-app")
        try await eventually("the same tests after the refusal") { cli.calls.count == 4 && !store.isTesting(repo) }
        let words = "Somebody changed the Claude Code settings of web-app after MCPScope wrote them."
        let problems = store.sharedFindings(in: repo).problems
        try expect(problems.map(\.text) == [words] && problems.map(\.repair) == [.review], "why, and the step that works: \(problems)")
        try expect(store.notices.map(\.detail) == [words] && store.notices.map(\.review) == ["web-app"], "the same in the notice")
        store.repair(problems[0], in: "web-app")
        try expect(store.route == .connect && host.opened == ["window"], "Review opens Connect")

        let tracked = "Git tracks this file, so MCPScope does not change it"
        let rule = "Git sees this file, because .gitignore has the rule !.opencode/** in line 2, so MCPScope does not write its access token into it"
        cli.files = [file("web-app", "claude", "refused_foreign", "unmanaged file"), file("web-app", "codex", "refused_tracked", tracked),
                     file("web-app", "agy", "refused_tracked", tracked), file("web-app", "opencode", "refused_tracked", rule)]
        await store.rewriteConfigFiles(of: "web-app").value
        let two = "Codex and Antigravity"
        try expect(store.notices.last?.detail == "MCPScope does not write over the Claude Code settings of web-app: unmanaged file. "
            + "MCPScope does not write the \(two) settings of web-app. Git tracks these files, so MCPScope does not change them. "
            + "MCPScope does not write the OpenCode settings of web-app. \(rule).",
                   "a sentence for each reason: \(store.notices.last?.detail ?? "")")

        // MCPScope may write the file of Codex, so a Review of the other one is not all that helps.
        cli.files = [file("web-app", "claude", "refused_drift"), file("web-app", "codex", "drift")]
        await store.rewriteConfigFiles(of: "web-app").value
        try expect(store.notices.last?.detail == "Could not write 1 file", "why a file is still out of date: \(store.notices.last?.detail ?? "")")

        // Another error is no refusal, and new files end one.
        cli.files = []
        await store.rewriteConfigFiles(of: "web-app").value
        try expect(store.notices.last?.detail == "Could not write 1 file" && store.notices.last?.review == nil, "another error")
        cli.renderError = nil
        await store.rewriteConfigFiles(of: "web-app").value
        try expect(store.notices.last?.text == "The config files of web-app are up to date.", "new files")
        await store.testConnections(in: "web-app").value
        try expect(store.sharedFindings(in: repo).problems.map(\.repair) == [.rewriteFiles], "no old refusal")

        // The user has repaired the file by hand. When the same problem comes back, it has another cause.
        func repairs() -> [TestProblem.Repair] { ["figma", "notion"].flatMap { store.testResult(of: $0, in: "web-app")?.problems.map(\.repair) ?? [] } }
        (cli.renderError, cli.files) = ("mcpscope: could not write 1 file", [file("web-app", "claude", "refused_drift")])
        await store.rewriteConfigFiles(of: "web-app").value
        cli.reports["notion"] = nil
        await store.testConnections(in: "web-app", of: ["notion"]).value
        try expect(repairs() == [.review], "figma still has the problem: \(repairs())")
        cli.reports["figma"] = nil
        await store.testConnections(in: "web-app").value
        cli.reports["figma"] = failure
        await store.testConnections(in: "web-app").value
        try expect(repairs() == [.rewriteFiles], "a new problem: \(repairs())")

        // The rewrite of all repositories names the files that stay, and each page knows those of its repository.
        cli.files = [file("web-app", "claude", "refused_drift"), file("docs-site", "codex", "updated")]
        await store.rewriteConfigFiles().value
        await store.testConnections(in: "web-app").value
        try expect(repairs() == [.review], "a file that stays: \(repairs())")
        cli.files = [file("web-app", "claude", "updated")]
        await store.rewriteConfigFiles().value
        await store.testConnections(in: "web-app").value
        try expect(repairs() == [.rewriteFiles], "no file that stays: \(repairs())")

        // The page looks at the files too. So it knows before the first click when a rewrite would change nothing.
        cli.files = [file("web-app", "claude", "refused_drift"), file("docs-site", "codex", "drift")]
        await store.loadConfigFiles().value
        try expect(repairs() == [.review], "a click that would change nothing: \(repairs())")
        cli.files.append(file("web-app", "codex", "drift"))
        await store.loadConfigFiles().value
        try expect(repairs() == [.rewriteFiles], "a click that writes another file: \(repairs())")
        cli.files = [file("web-app", "claude", "refused_drift")]
        await store.testConnections(in: "web-app").value
        try await eventually("a test looks at the files again") { repairs() == [.review] }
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
        try expect(store.serviceLine.help == "Show Health", "what a click does")
        cli.isRunning = false
        await store.refresh().value
        try expect(store.serviceLine.glyph == .critical && store.serviceLine.text == "Service not running", "a stopped service")
    }
}

/// Repositories and servers of every kind, as the status reports them.
@MainActor
private final class RepositoryBackend: PartialBackend {
    var repos: [[String: Any]] = []
    var catalog: [[String: Any]] = []
    var attention: [[String: Any]] = []
    var isRunning = true
    var statusError: String?
    /// What the test of a server reports. Without an entry the server works.
    var reports: [String: [String: Any]] = [:]
    /// A pause test can leave a server behind like this.
    private var paused: Set<String> = []
    /// What `render --check` says about the config files.
    var files: [[String: Any]] = []
    var renderError: String?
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
        if let statusError { throw CLIRunnerError.executionFailed(code: 1, stderr: statusError) }
        let rows = repos.map { repo in
            repo.merging(["servers": (repo["servers"] as? [[String: Any]] ?? []).map { server in
                paused.contains(server["name"] as? String ?? "") ? server.merging(["killed": true]) { $1 } : server
            }]) { $1 }
        }
        let json: [String: Any] = [
            "version": "0.4.0", "manifest_path": "", "broker_reachable": isRunning, "broker_transport": "unix", "broker_url": "", "instance_id": "a",
            "revision": 1, "catalog": catalog, "repos": rows, "attention": attention,
        ]
        return try JSONDecoder().decode(StatusSnapshot.self, from: JSONSerialization.data(withJSONObject: json))
    }

    func setKill(server: String, killed: Bool) async throws -> KillResult {
        calls.append("kill \(server) \(killed ? "on" : "off")")
        if killed { paused.insert(server) } else { paused.remove(server) }
        return try JSONDecoder().decode(KillResult.self, from: JSONSerialization.data(withJSONObject: ["server": server, "killed": killed, "transport": "unix"]))
    }

    func verify(repo: String, server: String, killTest: Bool) async throws -> VerifyReport {
        calls.append("verify \(repo) \(server)")
        if killTest { paused.insert(server) }
        let json: [String: Any] = ["ok": true, "verdict": "READY", "repo_slug": repo, "server": server, "expected_endpoint": "",
                                   "failures": [], "warnings": []]
        return try JSONDecoder().decode(VerifyReport.self, from: JSONSerialization.data(withJSONObject: json.merging(reports[server] ?? [:]) { $1 }))
    }

    func ensureInitialized() async throws {}

    func render(repo: String) async throws -> ConfigFilesReport {
        calls.append("render \(repo)")
        if let renderError { throw CLIRunnerError.executionFailed(code: 1, stderr: renderError) }
        return try report()
    }

    func checkConfigFiles() async throws -> ConfigFilesReport {
        calls.append("render --check")
        return try report()
    }

    func renderAll() async throws -> ConfigFilesReport {
        calls.append("render")
        return try report()
    }

    private func report() throws -> ConfigFilesReport {
        try JSONDecoder().decode(ConfigFilesReport.self, from: JSONSerialization.data(withJSONObject: ["actions": files]))
    }
}
