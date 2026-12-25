import Foundation
import MCPScopeCore
import MCPScopeUI

// The words of the Overview, and all checks of the pages Overview, Health and Backups. Nothing here starts a process or
// touches the user's state.
@MainActor
extension MCPScopeSmoke {
    static func checkOverviewPages() async throws {
        try checkDayWords()
        try checkLastRequests()
        try checkRefusedRequests()
        try await checkOverviewFacts()
        try await checkOverviewAnswer()
        try await checkOldState()
        try await checkHealthPage()
        try await checkBackupPage()
    }

    // MARK: Words

    private static func checkDayWords() throws {
        let calendar = Calendar.current
        let now = calendar.date(from: DateComponents(year: 2026, month: 6, day: 15, hour: 12))!
        func day(_ days: Int) -> Date { calendar.date(byAdding: .day, value: -days, to: now)! }
        try expect(DayWords.day(now, now: now) == "Today" && DayWords.day(day(1), now: now) == "Yesterday", "near days in words")
        try expect(!DayWords.day(day(5), now: now).contains("2026") && DayWords.day(day(300), now: now).contains("2025"),
                   "the year only when it is another one")
        try expect(DayWords.short(day(1), now: now) == "Yesterday, \(DayWords.time(day(1)))", "the day and the time")
        try expect(DayWords.short(day(1), inSentence: true, now: now).hasPrefix("yesterday, ")
            && DayWords.short(day(5), inSentence: true, now: now) == DayWords.short(day(5), now: now), "no capital inside a sentence")
        try expect(DayWords.brief(now, now: now).hasPrefix("Today, ") && DayWords.brief(day(1), now: now) == "Yesterday", "a time only for today")
    }

    private static func request(_ more: String, at time: String = "2026-01-02T03:04:05Z") throws -> LastRequest {
        let event: ActivityEvent = try decode(#"{"timestamp": "\#(time)", \#(more)}"#)
        return LastRequest(event, names: ["notion-id": "notion"])
    }

    private static let search = #""server": "notion-id", "method": "tools/call", "tool": "notion-search", "repo": "web-app""#

    private static func checkLastRequests() throws {
        let cached = try request(search + #", "cache_status": "HIT", "latency_ms": 0"#)
        try expect(cached.server == "notion" && cached.request == "notion-search" && cached.repo == "web-app"
            && cached.result == "From cache" && cached.glyph == nil && cached.duration == "< 1 ms", "an answer from the cache: \(cached)")
        try expect(cached.sentence == "\(DayWords.short(cached.time)): notion, notion-search in web-app, From cache, < 1 ms",
                   "one sentence for a row, with the day of an old request: \(cached.sentence)")
        let new = try request(search, at: Date().formatted(.iso8601))
        try expect(new.sentence.hasPrefix(new.time.formatted(date: .omitted, time: .standard)), "the time alone for today: \(new.sentence)")

        let answered = try request(search + #", "cache_status": "MISS", "latency_ms": 412"#)
        try expect(answered.result == nil && answered.duration == "412 ms", "no word for a request that worked")
        try expect(try request(search + #", "latency_ms": 2300"#).duration?.hasSuffix("3 s") == true, "seconds for a slow answer")

        func result(of error: String) throws -> String? { try request(search + #", "status_code": 502, "error": "\#(error)""#).result }
        try expect(try result(of: "context deadline exceeded") == "No answer in time" && result(of: "upstream HTTP 401") == "Not allowed (HTTP 401)"
            && result(of: "upstream HTTP 429: slow down") == "Too many requests (HTTP 429)" && result(of: "") == "Failed (HTTP 502)", "failures in words")
        try expect(try result(of: "upstream notion HTTP 502: lost on its way through the gateway") == "Failed (HTTP 502)", "a failure of the server")
        let long = String(repeating: "word ", count: 60)
        try expect(try result(of: long)?.hasPrefix("word word") == true, "an unknown error as it is")
        try checkReasons()

        let gateway = try request(#""server": "gateway:docs-site", "method": "gateway/mcpscope_list""#)
        try expect(gateway.server == "Gateway" && gateway.repo == "docs-site" && gateway.request == "List of live servers", "the gateway: \(gateway)")
        let sync = try request(#""server": "web-app", "method": "worktree/sync""#)
        try expect(sync.server == "MCPScope" && sync.repo == "web-app" && sync.request == "Update of worktree files", "own work: \(sync)")
    }

    /// A newer service also has words for a person. They are better than a text that this app does not know.
    private static func checkReasons() throws {
        func failure(_ error: String, _ reason: String) throws -> LastRequest {
            try request(search + #", "status_code": 200, "error": "\#(error)", "reason": "\#(reason)""#)
        }
        let late = try failure("context deadline exceeded", "notion did not answer in time")
        try expect(late.result == "No answer in time" && late.error == "notion did not answer in time\ncontext deadline exceeded",
                   "short words in the row, and everything in the tooltip: \(late)")
        let answered = try failure("upstream RPC error -32602: the timeout must be a number", "notion answered 'the timeout must be a number'")
        try expect(answered.result == "Answered 'the timeout must be a number'", "the server has answered in time: \(answered)")
        let ended = try failure("the command ended at once (exit status 1)", "The command of notion ended at once (exit status 1)")
        try expect(ended.result == "The command ended at once (exit status 1)" && ended.error?.hasPrefix("The command of notion") == true,
                   "the name of the server only once in the row: \(ended)")
        let unknown = try failure("the disk is full", "The request to notion failed with 'the disk is full'")
        try expect(unknown.result == "the disk is full", "the text itself says more in a narrow column: \(unknown)")
        // MCPScope has refused this one too, but for none of the reasons that have a code.
        let stopped = try failure("MCPScope: The service stopped or restarted during the request. Try again",
                                  "The service stopped or restarted during the request")
        try expect(stopped.result == "The service stopped or restarted during the request" && stopped.glyph == .problem
            && stopped.error == "MCPScope: The service stopped or restarted during the request. Try again", "nothing twice: \(stopped)")
    }

    /// MCPScope has refused these requests, so none of them is a failure of the server.
    private static func checkRefusedRequests() throws {
        let paused = try request(search + #", "blocked": "paused", "error": "MCPScope: notion is paused", "latency_ms": 1"#)
        try expect(paused.result == "Blocked: paused" && paused.glyph == .paused && paused.duration == nil, "a pause is no failure: \(paused)")
        try expect(try request(search + #", "blocked": "signed_out", "error": "x""#).glyph == .problem
            && request(search + #", "blocked": "off", "error": "x""#).glyph == nil, "a sign-in that somebody has to do, and a server that is off")
        let live = try request(search + #", "blocked": "off", "status_code": 403, "error": "MCPScope: notion is live in web-app, through the gateway. Use the tool mcpscope_call_tool""#)
        try expect(live.result == "Live through the gateway" && live.glyph == nil, "a server that is on: \(live)")

        // The words of a service from before version 0.4, which has no field for the reason.
        let old: [(String, String, StateGlyph?)] = [
            (#"MCPScope: server \"notion\" requires sign-in. Open MCPScope in your menu bar -> Accounts -> Sign In."#, "Blocked: signed out", .problem),
            (#"MCPScope: server \"notion\" is routed through the Plane B gateway (mcpscope)"#, "Live through the gateway", nil),
            (#"MCPScope: server \"notion\" is currently disabled. Re-enable it in MCPScope."#, "Blocked: off or paused", nil),
            (#"MCPScope: server \"notion\" is missing a vaulted header secret. Run: mcpscope vault set-header notion"#, "Blocked: key missing", .problem),
            (#"MCPScope: server \"notion\" was disabled or revoked while calling \"notion-search\""#, "Turned off meanwhile", nil),
        ]
        for (error, words, glyph) in old {
            let refused = try request(search + #", "status_code": 403, "error": "\#(error)""#)
            try expect(refused.result == words && refused.glyph == glyph && refused.duration == nil, "“\(words)” for: \(refused)")
        }
    }

    // MARK: Facts

    private static func fact(_ kind: OverviewFact.Kind, _ store: AppStore) -> OverviewFact { store.overviewFacts.first { $0.kind == kind }! }

    private static func checkOverviewFacts() async throws {
        let cli = PageBackend(), store = await makePageStore(cli)
        func fact(_ kind: OverviewFact.Kind) -> OverviewFact { Self.fact(kind, store) }
        try expect(!store.isFirstStart && store.overviewFacts.map(\.kind.title)
            == ["Service", "Sign-ins", "Config Files", "Command Line Tool", "Last Backup"], "five facts")
        try expect(fact(.service).value == "Running" && fact(.service).glyph == nil && fact(.service).place == .health, "a service that runs")
        try expect(fact(.configFiles).value == "Checking…" && fact(.lastBackup).value == "Checking…", "no answer before there is one")
        // The third server is on in no repo, and playwright needs no account.
        try expect(fact(.signIns).value == "1 of 2 valid" && fact(.signIns).glyph == .problem && fact(.signIns).place == .servers("linear"),
                   "one sign-in is missing: \(fact(.signIns))")
        try expect(fact(.commandLineTool).value == "Not installed" && fact(.commandLineTool).glyph == nil && fact(.commandLineTool).place == .settings,
                   "a command that the user may not want")

        cli.readOnly = ["web-app"]
        cli.state.revision += 1
        await store.refresh().value
        try expect(fact(.signIns).value == "1 of 1 valid" && fact(.signIns).glyph == nil && store.answer().headline.glyph == .fine,
                   "agents in a read-only repo have their own sign-ins: \(fact(.signIns))")

        cli.readOnly = []
        cli.state.signedOut = []
        cli.state.paused = ["linear"]
        cli.state.revision += 1
        await store.refresh().value
        try expect(fact(.signIns).value == "1 of 1 valid" && fact(.signIns).glyph == nil, "a pause is a choice: \(fact(.signIns))")

        // The key is there, but the server does not accept it.
        cli.state.paused = []
        cli.problem = ["code": "server_error", "server": "notion", "action": "set_header"]
        cli.state.revision += 1
        await store.refresh().value
        try expect(fact(.signIns).value == "1 of 2 valid" && fact(.signIns).glyph == .problem && fact(.signIns).place == .servers("notion"),
                   "the same as in the answer: \(fact(.signIns))")

        cli.state.isRunning = false
        cli.problem = nil
        await store.refresh().value
        try expect(fact(.service).value == "Stopped" && fact(.service).glyph == .critical && fact(.signIns).value == "Not known",
                   "nobody knows the sign-ins without the service")
        cli.problem = ["code": "service_offline", "action": "restart_service"]
        await store.refresh().value
        try expect(fact(.service).value == "No answer" && fact(.service).glyph == .critical, "a service that hangs is not stopped")
        cli.problem = nil
        try await checkLastBackup(cli, store)

        cli.state.on = [:]
        let new = await makePageStore(cli)
        try expect(new.isFirstStart, "the first steps when there is no repository")
        cli.problem = ["code": "settings_damaged"]
        await new.refresh().value
        try expect(!new.isFirstStart && new.repos.isEmpty, "damaged settings are no first start")
    }

    private static func checkLastBackup(_ cli: PageBackend, _ store: AppStore) async throws {
        let vault = ["kind": "vault", "original_path": "/tmp/vault", "entry_type": "file"]
        cli.records = [
            ["id": "left", "created_at": "2026-01-04T03:04:05Z", "repo_slug": "", "repo_path": "", "items": [vault]],
            ["id": "failed", "created_at": "2026-01-03T03:04:05Z", "repo_slug": "", "repo_path": "", "restored_at": "2026-01-03T03:04:06Z", "items": [vault]],
            ["id": "good", "created_at": "2025-01-02T03:04:05Z", "completed_at": "2025-01-02T03:04:05Z", "repo_slug": "web-app", "repo_path": "/tmp/web-app"],
        ]
        await store.loadBackups().value
        try expect(fact(.lastBackup, store).value.contains("2025") && fact(.lastBackup, store).place == .backups("good"), "the last backup that is good for something")
        cli.records = []
        await store.loadBackups().value
        try expect(fact(.lastBackup, store).value == "None yet" && fact(.lastBackup, store).place == .backups(), "no backup")
    }

    // MARK: Answer

    /// The config files are not in the status. The page still must not say that everything works above "3 to review".
    private static func checkOverviewAnswer() async throws {
        let cli = PageBackend()
        cli.state.signedOut = []
        let store = await makePageStore(cli)
        cli.files = [("web-app", "claude", ".mcp.json", "unchanged", ""), ("web-app", "codex", ".codex/config.toml", "unchanged", "")]
        await store.loadConfigFiles().value
        try expect(fact(.configFiles, store).value == "Up to date" && fact(.configFiles, store).glyph == nil && store.overviewAnswer == store.answer(), "files that are fine")

        cli.files[0].status = "refused_drift"
        await store.loadConfigFiles().value
        let review = store.overviewAnswer
        try expect(fact(.configFiles, store).value == "1 to review" && fact(.configFiles, store).glyph == .problem, "a file that somebody has changed")
        try expect(review.lines.map(\.title) == ["1 config file needs a look"] && review.headline.glyph == .problem && review.headline.button == "Show Details",
                   "no good news above a problem: \(review)")
        try value(of: review.headline.problem.map(store.fix))
        try expect(store.route == .health, "the page that knows more")

        cli.files[1].status = "drift"
        cli.state.signedOut = ["linear"]
        cli.state.paused = ["notion"]
        cli.state.revision += 1
        await store.refresh().value
        await store.loadConfigFiles().value
        try expect(fact(.configFiles, store).value == "1 out of date" && fact(.configFiles, store).place == .health, "a file that MCPScope can repair")
        try expect(store.overviewAnswer.lines.map(\.title) == ["Sign in to linear", "1 config file is out of date", "1 config file needs a look", "notion is paused"]
            && store.overviewAnswer.lines[1].detail == "Agents in web-app still get the old settings.", "a line for each problem, then the choices: \(store.overviewAnswer)")

        // A newer status can know it too.
        cli.problem = ["code": "files_old", "title": "Some config files are out of date"]
        await store.refresh().value
        try expect(store.overviewAnswer == store.answer() && store.answer().lines.count == 1, "each problem once: \(store.overviewAnswer)")
    }

    /// MCPScope can no longer read its state. The page keeps the old one and says so.
    private static func checkOldState() async throws {
        let cli = PageBackend()
        cli.state.signedOut = []
        let store = await makePageStore(cli)
        await store.loadConfigFiles().value
        await store.loadBackups().value
        try expect(store.overviewAnswer.headline.title == "Everything works" && store.overviewAnswer.headline.button == nil, "a state that is new")
        cli.broken = ["status", "check", "backups"]
        await store.refresh().value
        await store.loadConfigFiles().value
        await store.loadBackups().value
        let headline = store.overviewAnswer.headline
        try expect(headline.title == "MCPScope cannot read its state" && headline.glyph == .critical && headline.button == "Try Again"
            && headline.detail?.hasPrefix("You see the state from ") == true && headline.detail?.hasSuffix(".\npermission denied") == true,
                   "an old state that does not look new: \(headline)")
        try expect(store.overviewFacts.map(\.value) == ["Not known", "Not known", "Not checked", "Not installed", "Not known"]
            && store.overviewFacts.allSatisfy { $0.glyph == nil }, "facts that nobody knows any more: \(store.overviewFacts.map(\.value))")
        cli.broken = []
        await store.refresh().value
        try expect(store.overviewAnswer.headline.title == "Everything works", "a state that is new again")
    }
}
