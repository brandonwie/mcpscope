import Foundation
import MCPScopeCore
import MCPScopeUI

// The words of the Overview, and all checks of the pages Overview, Health and Backups. Nothing here starts a process or
// touches the user's state.
@MainActor
extension MCPScopeSmoke {
    static func checkOverviewPages() async throws {
        try checkDayWords()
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
        try expect(DayWords.short(day(5), now: now).hasPrefix(DayWords.brief(day(5), now: now)) && DayWords.short(day(300), now: now).contains("2025"),
                   "the date, then the time: \(DayWords.short(day(5), now: now))")
        try expect(DayWords.brief(now, now: now).hasPrefix("Today, ") && DayWords.brief(day(1), now: now) == "Yesterday", "a time only for today")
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
        cli.state.otherCopy = "/tmp/another/mcpscope"
        await store.refresh().value
        try expect(fact(.commandLineTool).value == "Installed", "a command that starts another copy of MCPScope is there too")
        cli.state.otherCopy = nil

        cli.readOnly = ["web-app"]
        cli.state.revision += 1
        await store.refresh().value
        try expect(fact(.signIns).value == "1 of 1 valid" && fact(.signIns).glyph == nil && store.answer().headline.glyph == .fine,
                   "agents in a read-only repo have their own sign-ins: \(fact(.signIns))")

        // Nobody signs in to a server that lets everybody in.
        (cli.readOnly, cli.state.open) = ([], ["linear"])
        cli.state.revision += 1
        await store.refresh().value
        try expect(fact(.signIns).value == "1 of 1 valid" && fact(.signIns).glyph == nil, "no sign-in to count: \(fact(.signIns))")
        (cli.state.on, cli.state.open) = (["web-app": ["linear": true]], ["linear"])
        cli.state.revision += 1
        await store.refresh().value
        try expect(fact(.signIns).value == "None needed", "only servers without an account: \(fact(.signIns))")

        (cli.state.on, cli.state.open) = (PageBackend().state.on, [])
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
        try expect(fact(.service).value == "Not running" && fact(.service).glyph == .critical && fact(.signIns).value == "Not known",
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
        (cli.problem, cli.state.hasLegacyHome) = (nil, true)
        await new.refresh().value
        try expect(!new.isFirstStart && new.repos.isEmpty && !new.canUseSettings, "the data of an old version must move before anything else")
        cli.state.hasLegacyHome = false
        await new.refresh().value
        try expect(new.isFirstStart && new.canUseSettings, "after the move Connect works")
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

    /// The config files are not in the status. The page still must not say that everything works above "3 need a look".
    private static func checkOverviewAnswer() async throws {
        let cli = PageBackend()
        cli.state.signedOut = []
        let store = await makePageStore(cli)
        cli.files = [("web-app", "claude", ".mcp.json", "unchanged", ""), ("web-app", "codex", ".codex/config.toml", "unchanged", "")]
        func page(_ slug: String) -> [Answer.Line] { store.answer(for: .repo(slug)).lines }
        await store.loadConfigFiles().value
        try expect(fact(.configFiles, store).value == "Up to date" && fact(.configFiles, store).glyph == nil && store.overviewAnswer == store.answer(), "files that are fine")

        cli.files[0].status = "refused_drift"
        await store.loadConfigFiles().value
        let review = store.overviewAnswer
        try expect(fact(.configFiles, store).value == "1 needs a look" && fact(.configFiles, store).glyph == .problem, "a file that somebody has changed")
        try expect(review.lines.map(\.title) == ["1 config file needs a look"] && review.headline.glyph == .problem && review.headline.button == "Show Details",
                   "no good news above a problem: \(review)")
        try value(of: review.headline.problem.map(store.fix))
        try expect(store.route == .health, "the page that knows more")
        try expect(page("web-app").map(\.title) == review.lines.map(\.title) && page("web-app").map(\.button) == ["Review…"]
            && page("docs-site").map(\.glyph) == [.fine] && store.repos.map(store.glyph) == [nil, .problem], "the page of the repository says the same: \(page("web-app"))")

        cli.files[1].status = "drift"
        cli.state.signedOut = ["linear"]
        cli.state.paused = ["notion"]
        cli.state.revision += 1
        await store.refresh().value
        await store.loadConfigFiles().value
        try expect(fact(.configFiles, store).value == "1 out of date" && fact(.configFiles, store).place == .health, "a file that MCPScope can repair")
        try expect(store.overviewAnswer.lines.map(\.title) == ["Sign in to linear", "1 config file is out of date", "1 config file needs a look", "notion is paused"]
            && store.overviewAnswer.lines[1].detail == "Agents in web-app still get the old settings.", "a line for each problem, then the choices: \(store.overviewAnswer)")
        try expect(store.overviewProblemCount == 3, "the badge counts the lines that need somebody, not \(store.overviewProblemCount)")
        try expect(page("web-app").map(\.title) == store.overviewAnswer.lines.map(\.title)
            && page("web-app").map(\.button) == ["Sign In", "Rewrite Config Files", "Review…", "Resume"], "each line with its own repair: \(page("web-app"))")
        (cli.calls, cli.files[1].status) = ([], "unchanged")
        store.repair(page("web-app")[1])
        try await eventually("the files are up to date, and the page knows it") { page("web-app").count == 3 }
        try expect(cli.calls.first == "render web-app", "only the files of this repository: \(cli.calls)")

        // A newer status can know it too.
        cli.files[1].status = "drift"
        await store.loadConfigFiles().value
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
        try expect(headline.title == "MCPScope cannot read its state" && headline.glyph == .problem && headline.button == "Try Again"
            && headline.detail?.hasPrefix("You see the state from ") == true && headline.detail?.hasSuffix(".\npermission denied") == true,
                   "an old state that does not look new: \(headline)")
        try expect(store.overviewFacts.map(\.value) == ["Not known", "Not known", "Not checked", "Not installed", "Not known"]
            && store.overviewFacts.map(\.glyph) == [store.serviceLine.glyph, nil, nil, nil, nil],
                   "facts that nobody knows any more: \(store.overviewFacts.map(\.value))")
        cli.broken = []
        await store.refresh().value
        try expect(store.overviewAnswer.headline.title == "Everything works", "a state that is new again")
    }
}
