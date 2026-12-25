import Foundation
import MCPScopeCore
import MCPScopeUI

// The words of the Overview, Health and Backups. Nothing here starts a process or touches the user's state.
@MainActor
extension MCPScopeSmoke {
    static func checkOverviewPages() async throws {
        try checkDayWords()
        try checkLastRequests()
        try checkBackupWords()
        try checkRestoreQuestions()
        try await checkOverviewFacts()
        try await checkHealthSummary()
        try await checkFileFindings()
        try await checkUnreadableState()
        try await checkSupportReport()
        try await checkRestore()
    }

    private static func makeStore(_ cli: PageBackend) async -> AppStore {
        let store = AppStore(backend: cli, preferences: AppPreferences(defaults: MemoryDefaults()))
        await store.refresh().value
        return store
    }

    // MARK: Words

    static func checkDayWords() throws {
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

    static func checkLastRequests() throws {
        func request(_ more: String) throws -> LastRequest {
            let event: ActivityEvent = try decode(#"{"timestamp": "2026-01-02T03:04:05Z", \#(more)}"#)
            return LastRequest(event, names: ["notion-id": "notion"])
        }
        let search = #""server": "notion-id", "method": "tools/call", "tool": "notion-search", "repo": "web-app""#
        let cached = try request(search + #", "cache_status": "HIT", "latency_ms": 0"#)
        try expect(cached.server == "notion" && cached.request == "notion-search" && cached.repo == "web-app"
            && cached.result == "From cache" && cached.glyph == nil && cached.duration == "< 1 ms", "an answer from the cache: \(cached)")
        try expect(cached.sentence.contains("notion, notion-search in web-app, From cache"), "one sentence for a row: \(cached.sentence)")

        let answered = try request(search + #", "cache_status": "MISS", "latency_ms": 412"#)
        try expect(answered.result == nil && answered.duration == "412 ms", "no word for a request that worked")
        try expect(try request(search + #", "latency_ms": 2300"#).duration?.hasSuffix("3 s") == true, "seconds for a slow answer")

        let paused = try request(search + #", "blocked": "paused", "error": "MCPScope: server is paused", "latency_ms": 1"#)
        try expect(paused.result == "Blocked: paused" && paused.glyph == .paused && paused.duration == nil, "a pause is no failure: \(paused)")
        try expect(try request(search + #", "blocked": "signed_out", "error": "x""#).glyph == .problem
            && request(search + #", "blocked": "off", "error": "x""#).glyph == nil, "a sign-in that somebody has to do, and a server that is off")

        func result(of error: String) throws -> String? { try request(search + #", "status_code": 502, "error": "\#(error)""#).result }
        try expect(try result(of: "context deadline exceeded") == "No answer in time" && result(of: "upstream HTTP 401") == "Not allowed (HTTP 401)"
            && result(of: "upstream HTTP 429: slow down") == "Too many requests (HTTP 429)" && result(of: "") == "Failed (HTTP 502)", "failures in words")
        let long = String(repeating: "word ", count: 60)
        try expect(try result(of: long)?.hasPrefix("word word") == true, "an unknown error as it is")

        let gateway = try request(#""server": "gateway:docs-site", "method": "gateway/mcpscope_list""#)
        try expect(gateway.server == "Gateway" && gateway.repo == "docs-site" && gateway.request == "List of live servers", "the gateway: \(gateway)")
        let sync = try request(#""server": "web-app", "method": "worktree/sync""#)
        try expect(sync.server == "MCPScope" && sync.repo == "web-app" && sync.request == "Update of worktree files", "own work: \(sync)")
    }

    // MARK: Backups

    /// Without a kind it is a backup of version 0.2 or 0.3.
    private static func backup(_ slug: String, path: String = "", _ items: [[String: String]] = [], kind: String? = nil, isFinished: Bool = true,
                               isRestored: Bool = false, at time: String = "2026-01-02T03:04:05Z") throws -> BackupRecord {
        var record: [String: Any] = ["id": "backup \(time)", "created_at": time, "repo_slug": slug, "repo_path": path, "items": items]
        record["kind"] = kind
        if isFinished { record["completed_at"] = time }
        if isRestored { record["restored_at"] = time }
        return try JSONDecoder().decode(BackupRecord.self, from: JSONSerialization.data(withJSONObject: record))
    }

    private static func item(_ kind: String, _ path: String, vendor: String = "", isNew: Bool = false) -> [String: String] {
        ["kind": kind, "original_path": path, "vendor": vendor, "entry_type": isNew ? "absent" : "file"]
    }

    static func checkBackupWords() throws {
        let receipt = item("receipt", "/tmp/state/receipts/web-app.json", isNew: true)
        let done = try backup("web-app", path: "/tmp/web-app", [receipt])
        try expect(done.changeTitle == "Connected web-app" && done.note == nil && done.canRestore(among: [done]), "a finished change")
        let old = try backup("web-app", path: "/tmp/web-app", isFinished: false)
        try expect(old.outcome == .finished, "a backup of version 0.2, which never says that a change was finished")
        let failed = try backup("", [receipt], isFinished: false, isRestored: true)
        try expect(failed.changeTitle == "Importing servers failed" && failed.note != nil && !failed.canRestore(among: [failed]), "a change that went back at once")
        let unfinished = try backup("home", [receipt], isFinished: false)
        try expect(unfinished.changeTitle == "Moving the old data folders failed" && unfinished.canRestore(among: [unfinished]), "a change that was interrupted")
        let stopped = try backup("web-app", path: "/tmp/web-app", kind: "disconnect", isFinished: false)
        try expect(stopped.changeTitle == "Disconnecting web-app did not finish", "a new kind of change always says if it was finished")
        let restored = try backup("web-app", path: "/tmp/web-app", [receipt], isRestored: true)
        try expect(restored.note?.hasPrefix("Restored ") == true && restored.canRestore(among: [restored]), "a restored change")
        let undone = try backup("web-app", path: "/tmp/web-app", kind: "restore", isRestored: true)
        try expect(undone.changeTitle == "Restored web-app" && undone.note?.hasPrefix("Undone ") == true, "a restore that somebody took back: \(undone)")

        let path = "/tmp/web-app"
        let titles = try [
            backup("web-app", path: path, kind: "connect"), backup("web-app", path: path, kind: "read_only"), backup("web-app", path: path, kind: "disconnect"),
            backup("web-app", path: path, kind: "restore"), backup("", kind: "import"), backup("", kind: "restore"), backup("home", kind: "move"),
            backup("home", kind: "restore"), backup("home", path: "/tmp/home"),
        ].map(\.changeTitle)
        try expect(titles == ["Connected web-app", "Made web-app read only", "Disconnected web-app", "Restored web-app", "Imported servers", "Took back an import",
                              "Moved the old data folders", "Took back the move of the old data", "Connected home"], "every kind of change: \(titles)")

        let home = NSHomeDirectory()
        let files = try backup("web-app", path: "\(home)/dev/web-app", [
            receipt, item("repo_stub", "\(home)/dev/web-app/.mcp.json", vendor: "claude"),
            item("repo_stub", "/tmp/web-app-hotfix/.codex/config.toml", vendor: "codex", isNew: true),
            item("global_config", "\(home)/.claude.json"),
        ]).files
        try expect(files.map(\.group) == ["~/dev/web-app", "/tmp/web-app-hotfix", "Global Settings"]
            && files.map(\.name) == [".mcp.json", ".codex/config.toml", "~/.claude.json"]
            && files.map(\.agent) == ["Claude Code", "Codex", "Claude Code"] && files.map(\.wasNew) == [false, true, false], "the files: \(files)")

        // The backups of a disconnect and of a restore name the files of all agents, also of those that the repo never had.
        let two = [item("repo_stub", "\(path)/.mcp.json", vendor: "claude"), item("repo_stub", "\(path)/.codex/config.toml", vendor: "codex", isNew: true)]
        let counts = try ["connect", "disconnect", "restore"].map { try backup("web-app", path: path, two, kind: $0).files.count }
        try expect(counts == [2, 1, 1], "no files that never were: \(counts)")

        var calendar = Calendar(identifier: .gregorian)
        calendar.timeZone = .gmt
        let now = Date(goTimestamp: "2026-06-15T12:00:00Z")!
        let times = ["2026-06-15T11:00:00Z", "2026-06-10T11:00:00Z", "2026-06-15T11:30:00Z", "no time"]
        let days = BackupDay.days(of: try times.map { try backup("web-app", at: $0) }, now: now, calendar: calendar)
        try expect(days.count == 3 && days[0].title == "Today" && days[0].backups.map(\.createdAt) == [times[2], times[0]]
            && days[2].title == "Unknown date", "the newest day and the newest backup first: \(days.map(\.title))")
    }

    static func checkRestoreQuestions() throws {
        let claude = item("repo_stub", "/tmp/web-app/.mcp.json", vendor: "claude")
        let codex = item("repo_stub", "/tmp/web-app/.codex/config.toml", vendor: "codex", isNew: true)
        let global = item("global_config", "/tmp/.claude.json", vendor: "claude")
        let repo = RestoreQuestion(try backup("web-app", path: "/tmp/web-app", [claude, codex, global]))
        try expect(repo.title.hasPrefix("Take back “Connected web-app” (") && repo.title.hasSuffix(")?"), "the change in the title: \(repo.title)")
        for part in ["1 config file goes back to how it was, and later edits go away. New config files go away, unless they have other entries now.",
                     "In the global settings of Claude Code,", "web-app gets back the agents and switches that it had before",
                     "Other repositories, sign-ins and keys stay as they are now.", "You can undo this."] {
            try expect(repo.message.contains(part), "“\(part)” in: \(repo.message)")
        }
        let onlyNew = RestoreQuestion(try backup("web-app", path: "/tmp/web-app", [codex, codex])).message
        try expect(onlyNew.contains("\n\nNew config files go away") && !onlyNew.contains("goes back") && !onlyNew.contains("global settings"),
                   "only what is true: \(onlyNew)")
        let imported = RestoreQuestion(try backup("", [global])).message
        try expect(imported.contains("except servers that a repository uses now") && imported.contains("sign-ins and other keys stay"),
                   "what an import has added: \(imported)")
        let disconnected = RestoreQuestion(try backup("web-app", path: "/tmp/web-app", kind: "disconnect"))
        try expect(disconnected.message.hasPrefix("web-app is connected again, with the agents and switches that it had.\n\nOther repositories,"),
                   "no word about files when there are none: \(disconnected)")
        let moved = RestoreQuestion(try backup("home", kind: "move")).message
        try expect(moved.contains("MCPScope stays in its new folder"), "the settings do not move back: \(moved)")
        let undone = RestoreQuestion(try backup("web-app", path: "/tmp/web-app", kind: "restore"))
        try expect(undone.title.hasPrefix("Undo this restore (") && undone.button == "Undo" && undone.done == "The restore is undone.", "a restore: \(undone)")
        let made = RestoreQuestion(try backup("web-app", path: "/tmp/web-app", [claude, codex], kind: "restore")).message
        try expect(made.contains("later edits go away. Config files that the restore made go away,") && !undone.message.contains("the restore made"),
                   "files that nobody can count: \(made)")
        let unfinished = RestoreQuestion(try backup("web-app", path: "/tmp/web-app", kind: "restore", isFinished: false)).message
        try expect(unfinished.contains("web-app gets back"), "the same words when it did not finish: \(unfinished)")
        let failed = RestoreQuestion(try backup("web-app", path: "/tmp/web-app", kind: "disconnect", isFinished: false)).title
        try expect(failed.hasPrefix("Take back “Disconnecting web-app” ("), "no sentence inside the title: \(failed)")
    }

    // MARK: Overview

    static func checkOverviewFacts() async throws {
        let cli = PageBackend(), store = await makeStore(cli)
        func fact(_ kind: OverviewFact.Kind) -> OverviewFact { store.overviewFacts.first { $0.kind == kind }! }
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

        cli.files = [("web-app", "claude", ".mcp.json", "unchanged", ""), ("web-app", "codex", ".codex/config.toml", "unchanged", "")]
        cli.records = [
            ["id": "failed", "created_at": "2026-01-03T03:04:05Z", "repo_slug": "", "repo_path": "", "restored_at": "2026-01-03T03:04:06Z",
             "items": [["kind": "vault", "original_path": "/tmp/vault", "entry_type": "file"]]],
            ["id": "good", "created_at": "2025-01-02T03:04:05Z", "completed_at": "2025-01-02T03:04:05Z", "repo_slug": "web-app", "repo_path": "/tmp/web-app"],
        ]
        await store.loadConfigFiles().value
        await store.loadBackups().value
        try expect(fact(.configFiles).value == "Up to date" && fact(.configFiles).glyph == nil, "files that are fine")
        try expect(fact(.lastBackup).value.contains("2025") && fact(.lastBackup).place == .backups("good"), "the last backup that is good for something")
        cli.files[0].status = "refused_drift"
        await store.loadConfigFiles().value
        try expect(fact(.configFiles).value == "1 to review" && fact(.configFiles).glyph == .problem, "a file that somebody has changed")
        cli.files[1].status = "drift"
        await store.loadConfigFiles().value
        try expect(fact(.configFiles).value == "1 out of date" && fact(.configFiles).place == .health, "a file that MCPScope can repair")

        cli.state.isRunning = false
        await store.refresh().value
        try expect(fact(.service).value == "Stopped" && fact(.service).glyph == .critical && fact(.signIns).value == "Not known",
                   "nobody knows the sign-ins without the service")
        cli.problem = ["code": "service_offline", "action": "restart_service"]
        await store.refresh().value
        try expect(fact(.service).value == "No answer" && fact(.service).glyph == .critical, "a service that hangs is not stopped")
        cli.problem = nil

        cli.state.on = [:]
        let new = await makeStore(cli)
        try expect(new.isFirstStart, "the first steps when there is no repository")
        cli.problem = ["code": "settings_damaged"]
        await new.refresh().value
        try expect(!new.isFirstStart && new.repos.isEmpty, "damaged settings are no first start")
    }

    // MARK: Health

    static func checkHealthSummary() async throws {
        let cli = PageBackend(), store = await makeStore(cli)
        cli.state.signedOut = ["linear", "sentry"]
        cli.state.revision += 1
        await store.refresh().value
        cli.checks = [
            ("manifest.validate", "ok", "4 servers, 2 repos", "The settings file is fine. Servers: 4, repositories: 2.", ""),
            ("broker.health", "ok", "connected via unix", "The service is running.", ""),
            ("broker.server.linear", "warn", "needs login (oauth=sign_in_required); run `x`", "linear needs a sign-in.", "Sign in with: x"),
            ("broker.server.notion", "ok", "enabled=true", "notion is fine.", ""),
            ("broker.server.sentry", "warn", "needs login (oauth=sign_in_required); run `x`", "sentry needs a sign-in.", "Sign in with: mcpscope login sentry"),
            ("broker.server.gone", "warn", "needs login", "gone needs a sign-in.", ""),
            ("render.drift", "ok", "", "All config files are up to date.", ""),
            ("codex.trust", "warn", "missing … for: /tmp/web-app", "Codex does not trust these folders yet: /tmp/web-app.", "Open Codex once."),
        ]
        await store.loadHealth().value
        try expect(store.healthSummary == nil, "nothing before all results are there, so that no line moves")
        await store.loadAudit().value
        var health = try value(of: store.healthSummary)
        try expect(health.findings.map(\.title) == ["Sign in to linear", "Codex does not trust these folders yet", "sentry needs a sign-in"],
                   "each problem once, in the words of the status, and an unused server last: \(health.findings.map(\.title))")
        try expect(health.findings.map(\.button) == ["Sign In", nil, "Sign In"] && health.findings.map(\.glyph) == [.problem, .problem, nil],
                   "a symbol only for what needs somebody")
        try expect(health.findings[1].detail == "/tmp/web-app\nOpen Codex once." && health.findings[2].detail == "No agent uses it through MCPScope now.",
                   "what to do about it: \(health.findings.map(\.detail))")
        try expect(health.findings.map(\.command) == ["mcpscope login linear", nil, "mcpscope login sentry"], "the command that does the same")
        try expect(health.fineTitle == "5 checks are fine" && health.fine.last == "No other settings of your agents get in the way.", "\(health.fine)")

        cli.readOnly = ["web-app"]
        cli.state.revision += 1
        await store.refresh().value
        health = try value(of: store.healthSummary)
        try expect(health.findings.map(\.title) == ["Codex does not trust these folders yet", "linear needs a sign-in", "sentry needs a sign-in"]
            && health.findings.map(\.glyph) == [.problem, nil, nil], "a server of a read-only repo needs nobody: \(health.findings)")

        // The user signs in. The checks have not run again yet.
        cli.readOnly = []
        cli.state.signedOut = []
        cli.state.revision += 1
        await store.refresh().value
        health = try value(of: store.healthSummary)
        try expect(health.findings.map(\.title) == ["Codex does not trust these folders yet"], "the newer state: \(health.findings.map(\.title))")

        cli.state.paused = ["notion"]
        cli.state.revision += 1
        await store.refresh().value
        health = try value(of: store.healthSummary)
        try expect(health.findings.map(\.button) == [nil, "Resume"] && health.findings[1].glyph == .paused, "a choice comes after the problems")

        cli.state.paused = []
        cli.checks = [("manifest.validate", "ok", "", "a", ""), ("broker.server.notion", "warn", "not registered in mcpscope daemon",
                                                                  "The service does not know notion yet.", "Tell it with: x")]
        cli.state.revision += 1
        await store.refresh().value
        await store.loadHealth().value
        let missing = try value(of: store.healthSummary).findings
        try expect(missing.map(\.title) == ["The service does not know notion yet"] && missing[0].button == "Tell the Service"
            && missing[0].detail == nil, "the button instead of a command: \(missing)")
        await store.tellServiceAboutServers().value
        try expect(cli.calls.last == "sync", "a service that reads its servers again")
        cli.checks.removeLast()
        await store.loadHealth().value
        try expect(store.healthSummary?.fineTitle == "All 2 checks are fine", "the answer when nothing is wrong")

        // A result stays when a later check cannot run, and the page says so.
        cli.auditError = "no answer"
        await store.loadAudit().value
        health = try value(of: store.healthSummary)
        try expect(health.findings.map(\.title) == ["MCPScope could not look into the settings of your agents"] && health.fineTitle == "1 check is fine",
                   "an old result is no good news: \(health)")
    }

    static func checkFileFindings() async throws {
        let cli = PageBackend(), store = await makeStore(cli)
        cli.state.signedOut = []
        cli.state.revision += 1
        await store.refresh().value
        cli.checks = [("render.drift", "fail", "rendered per-repo configs drifted from manifest", "Some config files are out of date: a.", "x")]
        cli.files = [
            ("docs-site", "claude", ".mcp.json", "drift", ""), ("web-app", "claude", ".mcp.json", "refused_drift", "somebody changed the entry notion"),
            ("web-app", "codex", ".codex/config.toml", "drift", ""), ("web-app", "opencode", ".opencode/opencode.json", "refused_tracked", "Git tracks it"),
            ("web-app", "agy", ".agents/plugins/mcpscope-repo", "refused_foreign", "a link"), ("gone", "all", "", "skipped_missing", "the folder is gone"),
        ]
        cli.conflicts = [
            ("docs-site", "global_direct_shadows_or_duplicates", "claude", "notion", "x"), ("web-app", "global_direct_shadows_or_duplicates", "claude", "notion", "x"),
            ("web-app", "global_direct_shadows_or_duplicates", "claude", "linear", "x"), ("web-app", "wrong_broker_endpoint", "codex", "linear", "x"),
            ("web-app", "codex_missing_trust_row", "codex", "", "x"), ("web-app", "a_new_code", "cursor", "notion", "The words of a newer CLI."),
            ("web-app", "blocked_file", "claude", "", "x"),
        ]
        await store.loadHealth().value
        await store.loadAudit().value
        let findings = try value(of: store.healthSummary).findings
        let titles = [
            "Some config files are out of date", "A config file of web-app was changed by hand", "MCPScope does not write some config files of web-app",
            "The words of a newer CLI.", "linear and notion are also in the global settings of Claude Code", "The entry for linear in web-app belongs to another repository or server",
        ]
        try expect(findings.map(\.title) == titles, "the files, then the ways around MCPScope: \(findings.map(\.title))")
        try expect(findings[0].places.map(\.path) == ["/tmp/docs-site/.mcp.json", "/tmp/web-app/.codex/config.toml"]
            && findings[0].places.map(\.agent) == ["Claude Code", "Codex"] && findings[0].detail == "Agents in docs-site and web-app still get the old settings.",
            "which files are old: \(findings[0])")
        try expect(findings[1].places.map(\.reason) == ["Somebody changed the entry notion"] && findings[2].places.count == 2, "why MCPScope leaves files alone")
        try expect(findings.map(\.button) == ["Rewrite", "Review…", "Review…", "Review…", "Review…", "Review…"], "a repair that helps: \(findings.map(\.button))")

        cli.conflicts = [("web-app", "direct_url_bypassing_broker", "claude", "linear", "x")]
        cli.files = []
        await store.loadConfigFiles().value
        await store.loadAudit().value
        try expect(store.healthSummary?.findings.map(\.title) == ["linear goes to its server directly in web-app"], "an entry that goes around MCPScope")
        cli.readOnly = ["web-app"]
        cli.state.revision += 1
        await store.refresh().value
        try expect(store.healthSummary?.findings.isEmpty == true, "agents in a read-only repo keep their own entries")
        cli.readOnly = []
        cli.state.revision += 1
        await store.refresh().value

        cli.conflicts = [("web-app", "legacy_broker_endpoint", "codex", "linear", "x")]
        await store.loadHealth().value
        await store.loadAudit().value
        try expect(store.healthSummary?.findings.map(\.button) == ["Rewrite"], "MCPScope writes over its own old entry: \(String(describing: store.healthSummary))")

        // Without a new report about the files the check speaks for itself.
        cli.broken = ["render"]
        await store.loadHealth().value
        try expect(store.healthSummary?.findings.first?.title == "Some config files are out of date", "no answer from an old report")
        let other = await makeStore(cli)
        await other.loadHealth().value
        await other.loadAudit().value
        let first = try value(of: other.healthSummary).findings[0]
        try expect(first.title == "Some config files are out of date" && first.detail == "a" && first.button == "Rewrite", "the words of the check: \(first)")
    }

    static func checkUnreadableState() async throws {
        let cli = PageBackend(), store = await makeStore(cli)
        cli.checks = [("manifest.validate", "fail", "x", "MCPScope's settings file ~/.mcpscope/manifest.json is damaged in line 3: unexpected end.",
                       "Correct the file, or put back the copy from today (later changes are lost): cp ~/a ~/b")]
        cli.auditError = "validate manifest"
        cli.state.signedOut = []
        cli.state.revision += 1
        await store.refresh().value
        await store.loadHealth().value
        await store.loadAudit().value
        let damaged = try value(of: store.healthSummary).findings
        try expect(damaged.map(\.title) == ["MCPScope's settings file ~/.mcpscope/manifest.json is damaged in line 3"] && damaged[0].glyph == .critical
            && damaged[0].detail == "unexpected end\nCorrect the file, or put back the copy from today (later changes are lost): cp ~/a ~/b"
            && damaged[0].button == "Show in Finder" && damaged[0].command == "cp ~/a ~/b", "one reason, and the way back: \(damaged)")

        cli.checks[0] = ("manifest.validate", "fail", "x", "The settings are still in the folders of an older version.", "Move them with: mcpscope migrate-home")
        cli.state.hasLegacyHome = true
        cli.state.revision += 1
        await store.refresh().value
        await store.loadHealth().value
        let old = try value(of: store.healthSummary).findings
        try expect(old.map(\.button) == ["Move Data…"] && old[0].detail == nil && old[0].command == "mcpscope migrate-home", "data that must move first: \(old)")
        cli.state.hasLegacyHome = false

        // The status cannot read the file either.
        cli.state.hasManifest = false
        let blind = await makeStore(cli)
        await blind.loadHealth().value
        await blind.loadAudit().value
        try expect(blind.answer().headline.title == "MCPScope cannot read its state"
            && blind.healthSummary?.findings.map(\.title) == ["The settings are still in the folders of an older version"],
            "the reason only once: \(String(describing: blind.healthSummary))")

        cli.state.hasManifest = true
        cli.broken = ["doctor"]
        let other = await makeStore(cli)
        await other.loadHealth().value
        await other.loadAudit().value
        let failed = try value(of: other.healthSummary)
        try expect(failed.findings.map(\.title) == ["MCPScope could not run the checks"] && failed.fineTitle == nil, "checks that did not run: \(failed)")
    }

    static func checkSupportReport() async throws {
        let cli = PageBackend(), store = await makeStore(cli)
        cli.checks = [("broker.server.linear", "warn", "needs login at /tmp/secret-place", "linear needs a sign-in.", "Sign in.")]
        cli.files = [("web-app", "claude", ".mcp.json", "drift", "a reason"), ("web-app", "codex", ".codex/config.toml", "drift", "")]
        await store.loadHealth().value
        await store.loadVersions().value
        try expect(PartVersion.all(in: nil, app: nil, isLoading: true).allSatisfy { $0.version == "…" }
            && PartVersion.all(in: nil, app: nil).allSatisfy { $0.version == "Not known" }, "no version yet, and no version at all")
        let report = store.supportReport(app: "0.4.0")
        for line in ["App: 0.4.0", "Command Line Tool: 0.4.0 (abc)", "Service: Not running", "warn  broker.server.linear (sign_in_required)", "2  drift"] {
            try expect(report.contains("\n\(line)\n"), "“\(line)” in: \(report)")
        }
        for secret in ["/tmp", NSHomeDirectory(), "web-app", "a reason", "needs"] { try expect(!report.contains(secret), "no “\(secret)” in: \(report)") }
        try expect(store.serviceLogFile?.path == "/tmp/state/logs/daemon.log", "the log beside the socket")
    }

    static func checkRestore() async throws {
        let cli = PageBackend(), store = await makeStore(cli)
        cli.records = [["id": "backup-7", "created_at": "2026-01-02T03:04:05Z", "completed_at": "2026-01-02T03:04:05Z", "repo_slug": "web-app",
                        "repo_path": "/tmp/web-app"]]
        await store.loadBackups().value
        store.askToRestore(try value(of: store.backups.value?.first))
        let question = try value(of: store.confirmation)
        try expect(question.button == "Restore" && !question.isDestructive && question.message.hasSuffix("You can undo this."), "a question: \(question)")
        let left = (1...8).map { "server-\($0) stays, because docs-site uses it." }
        (cli.undoID, cli.left) = ("backup-8", left)
        store.accept(question)
        try await eventually("a restore") { store.notices.last?.backupID == "backup-8" }
        try expect(cli.calls.contains("restore backup-7") && store.notices.last?.text == "Took back “Connected web-app”."
            && store.notices.last?.detail == (left.prefix(5) + ["And 3 more."]).joined(separator: "\n"), "what happened, and what did not: \(store.notices)")
        store.askToUndo(try value(of: store.notices.last))
        try expect(store.confirmation?.button == "Undo" && store.confirmation?.message.contains("You can undo this too.") == true, "Undo of a restore")
        store.accept(try value(of: store.confirmation))
        try await eventually("the undo") { cli.calls.contains("restore backup-8") }
    }

    /// The answers of the real CLI in the temporary folder of `run()`, where `demo-repo` is connected.
    static func checkOverviewPages(with cli: CLIRunner) async throws {
        let store = AppStore(backend: cli, preferences: AppPreferences(defaults: MemoryDefaults()))
        await store.refresh().value
        await store.loadHealth().value
        await store.loadAudit().value
        await store.loadBackups().value
        let files = try value(of: store.configFiles.value?.files)
        try expect(files.contains { $0.vendor == "claude" } && files.allSatisfy { $0.state == .upToDate }, "config files that are up to date: \(files)")
        let health = try value(of: store.healthSummary)
        try expect(health.findings.first?.title.lowercased().contains("service") == true && !health.fine.isEmpty, "a service that does not run: \(health)")
        let connect = try value(of: store.backups.value?.first), config = try value(of: connect.files.first { $0.name == ".mcp.json" })
        try expect(connect.changeTitle == "Connected demo-repo" && connect.note == nil && config.agent == "Claude Code" && !config.wasNew,
                   "a backup from before the repo was connected: \(connect)")
        guard connect.kind != nil else { return print("MCPScopeSmoke: this CLI has no Undo for a restore, checked with made-up answers only") }

        store.askToRestore(connect)
        store.accept(try value(of: store.confirmation))
        try await eventually("a repo that left") { store.repo("demo-repo") == nil && store.backups.value?.first?.kind == "restore" }
        let restore = try value(of: store.backups.value?.first), notice = try value(of: store.notices.last)
        try expect(restore.changeTitle == "Restored demo-repo" && notice.backupID == restore.id && notice.text == "Took back “Connected demo-repo”."
            && store.backups.value?.first { $0.id == connect.id }?.note?.hasPrefix("Restored today, ") == true, "a change that went back: \(notice)")
        store.askToUndo(notice)
        store.accept(try value(of: store.confirmation))
        try await eventually("a repo that is back") {
            store.repo("demo-repo") != nil && store.backups.value?.first { $0.id == connect.id }?.restoredDate == nil
        }
        try expect(store.backups.value?.first { $0.id == restore.id }?.note?.hasPrefix("Undone today, ") == true, "a restore that went back")
    }

    private static func value<T>(of optional: T?, file: StaticString = #fileID, line: UInt = #line) throws -> T {
        guard let optional else { throw Failure(description: "\(file):\(line): expected a value") }
        return optional
    }
}

/// `FakeBackend` for the state, with own answers for the results that the three pages load.
@MainActor
private final class PageBackend: PartialBackend {
    let state = FakeBackend()
    var checks: [(name: String, status: String, detail: String, message: String, remediation: String)] = []
    var files: [(repo: String, agent: String, path: String, status: String, detail: String)] = []
    /// The commands `doctor` and `render --check` that do not work.
    var broken: Set<String> = []
    /// The one problem that the status names instead of its own.
    var problem: [String: String]?
    var readOnly: Set<String> = []
    var conflicts: [(repo: String, code: String, agent: String, server: String, message: String)] = []
    var auditError: String?
    var records: [[String: Any]] = []
    var undoID: String?
    var left: [String] = []
    var calls: [String] = []

    private func answer<T: Decodable>(_ json: Any) throws -> T {
        try JSONDecoder().decode(T.self, from: JSONSerialization.data(withJSONObject: json))
    }

    nonisolated func events() -> AsyncStream<StreamEvent> { AsyncStream { _ in } }
    func activity() async throws -> [ActivityEvent] { [] }
    func serviceStatus() async throws -> ServiceStatus { try await state.serviceStatus() }
    func cliLinkStatus() async -> CLILinkStatus { await state.cliLinkStatus() }

    /// Like the real status, this one only has the problems of servers that agents get from MCPScope.
    func status() async throws -> StatusSnapshot {
        var status = try await state.status()
        for index in status.repos.indices where readOnly.contains(status.repos[index].slug) { status.repos[index].vendors = [] }
        let used = Set(status.repos.filter { !$0.isReadOnly }.flatMap(\.servers).filter(\.enabled).map(\.name))
        status.attention.removeAll { $0.server.map { !used.contains($0) } ?? false }
        if let problem {
            status.attention = [try answer(["severity": "critical", "title": "x", "detail": "", "command": ""].merging(problem) { $1 })]
        }
        return status
    }

    func doctor() async throws -> DoctorReport {
        guard !broken.contains("doctor") else { throw CommandUnavailable() }
        return try answer(["ok": true, "checks": checks.map {
            ["name": $0.name, "status": $0.status, "detail": $0.detail, "message": $0.message, "remediation": $0.remediation]
        }] as [String: Any])
    }

    func checkConfigFiles() async throws -> ConfigFilesReport {
        guard !broken.contains("render") else { throw CommandUnavailable() }
        return try answer(["actions": files.map {
            ["repo": $0.repo, "vendor": $0.agent, "path": "/tmp/\($0.repo)/\($0.path)", "status": $0.status, "detail": $0.detail]
        }])
    }

    func audit(repoPath: String?) async throws -> AuditReport {
        if let auditError { throw CLIRunnerError.executionFailed(code: 1, stderr: auditError) }
        return try answer([
            "timestamp": "", "conflicts": [], "summary": ["global_sources": 0, "repos_audited": 2, "critical_count": 0, "warning_count": 0, "direct_remote_hits": 0],
            "repos": state.on.keys.sorted().map { slug in
                ["repo_path": "/tmp/\(slug)", "slug": slug, "in_manifest": true, "migration_state": "proxied", "can_adopt_safe": true,
                 "requires_takeover": false, "recommended_action": "verify", "explanation": "", "plan_sha256": "",
                 "conflicts": conflicts.filter { $0.repo == slug }.map {
                     ["severity": "warning", "code": $0.code, "vendor": $0.agent, "server": $0.server, "message": $0.message]
                 }] as [String: Any]
            },
        ] as [String: Any])
    }

    func syncBroker() async throws -> SyncResult {
        calls.append("sync")
        return try answer(["created": [], "skipped": ["notion"]] as [String: Any])
    }

    func version() async throws -> VersionInfo {
        try answer(["cli_version": "0.4.0", "cli_commit": "abc", "cli_path": "/tmp/mcpscope", "daemon_outdated": false, "app_outdated": false] as [String: Any])
    }

    func backups() async throws -> [BackupRecord] { try answer(records) }

    func restore(backupID: String) async throws -> RestoreResult {
        calls.append("restore \(backupID)")
        return try answer(["backup_id": backupID, "restored_items": ["/tmp/a"], "removed_paths": [], "skipped": left, "undo_backup_id": undoID ?? ""] as [String: Any])
    }
}
