import MCPScopeCore
import MCPScopeUI

// The service could not write some config files of a repository. The servers are fine, so each place says only that, and
// the page of the repository repairs it.
@MainActor
extension MCPScopeSmoke {
    static func checkUnwrittenFiles() async throws {
        let cli = PageBackend()
        cli.state.signedOut = []
        cli.problem = unwritten
        let store = await makePageStore(cli)
        try checkPlaces(store)
        try await checkHealth(cli, store)
        try await checkRewriteOfOne(cli, store)
    }

    /// The words of the command line tool.
    private static let unwritten = [
        "code": "files_not_written", "severity": "warning", "repo": "web-app", "command": "mcpscope adopt ~/web-app --takeover-foreign",
        "title": "MCPScope could not write all config files of web-app",
        "detail": "MCPScope may not change ~/web-app/.mcp.json: somebody changed the entry notion after MCPScope wrote it. Agents in 2 folders may miss servers.",
    ]

    private static func headline(_ slug: String, _ store: AppStore) -> Answer.Line { store.answer(for: .repo(slug)).headline }

    private static func checkPlaces(_ store: AppStore) throws {
        let lines = store.panelLines
        try expect(lines.map(\.title) == ["web-app misses config files"] && lines[0].detail == "Agents there may miss servers."
            && lines[0].fullTitle == unwritten["title"] && lines[0].button == "Show Details", "short words for the panel: \(lines)")
        store.fixFromPanel(lines[0])
        try expect(store.route == .repos("web-app"), "the page that repairs it: \(store.route)")
        try expect(store.solved(lines[0])?.title == "web-app has its config files", "what the panel says after that")

        let page = headline("web-app", store)
        try expect(page.title == unwritten["title"] && page.detail == unwritten["detail"] && page.button == "Rewrite Config Files",
                   "the page has the button, and not one that opens the same page: \(page)")
        try expect(store.repairsInAnswer(for: store.repo("web-app")!) == [.rewriteFiles], "no second button for the same in the list below")
        try expect(headline("docs-site", store).glyph == .fine && store.repos.map(store.glyph) == [nil, .problem], "only this repository")
        try expect(store.state(of: store.server("notion")!) == nil, "its servers are fine")
    }

    private static func checkHealth(_ cli: PageBackend, _ store: AppStore) async throws {
        func titles() async -> [String] {
            await store.loadHealth().value
            await store.loadAudit().value
            return store.healthSummary.findings.map(\.title)
        }
        func fact() -> OverviewFact { store.overviewFacts.first { $0.kind == .configFiles }! }

        // The report looks at the files, and does not know that a new worktree could not get any.
        cli.checks = [("render.drift", "ok", "", "All config files are up to date.", "")]
        try expect(await titles() == [unwritten["title"]!], "the problem stays while no other line names it")
        let finding = store.healthSummary.findings[0]
        try expect(finding.button == "Rewrite" && finding.command == "mcpscope render", "a repair in Health: \(finding)")
        try expect(fact().value == "Some are missing" && fact().glyph == .problem, "a fact that does not contradict the first line: \(fact())")
        try expect(store.overviewAnswer.lines.map(\.button) == ["Show Details"], "the way to the page: \(store.overviewAnswer)")

        cli.checks = [("render.drift", "fail", "x", "Some config files are out of date: a.", "x")]
        cli.files = [("docs-site", "claude", ".mcp.json", "refused_drift", "somebody changed the entry notion")]
        try expect(await titles() == [unwritten["title"]!, "A config file of docs-site was changed by hand"], "another repository is another problem")
        try expect(headline("web-app", store).button == "Rewrite Config Files", "and says nothing about the files of this one")
        cli.files = [("web-app", "claude", ".mcp.json", "refused_drift", "somebody changed the entry notion")]
        try expect(await titles() == ["A config file of web-app was changed by hand"], "only the line that names the file")
        try expect(store.overviewAnswer.lines.map(\.title) == [unwritten["title"]!] && fact().value == "1 needs a look", "once on Overview: \(store.overviewAnswer)")
        try expect(headline("web-app", store).button == "Review…" && store.repairsInAnswer(for: store.repo("web-app")!) == [.review],
                   "Health and the page offer the same, because MCPScope would only leave the file alone")
        cli.files.append(("web-app", "codex", ".codex/config.toml", "would_update", ""))
        await store.loadConfigFiles().value
        try expect(headline("web-app", store).button == "Rewrite Config Files", "there is another file to write")
    }

    private static func checkRewriteOfOne(_ cli: PageBackend, _ store: AppStore) async throws {
        cli.calls = []
        store.repair(headline("web-app", store))
        try await eventually("the reason, after the attempt") { store.notices.contains { $0.kind == .error } }
        let notice = store.notices.last!
        try expect(cli.calls.first == "render web-app" && notice.text == "Could not rewrite the config files of web-app."
            && notice.detail == "Somebody changed the Claude Code settings of web-app after MCPScope wrote them." && notice.review == "web-app",
                   "which files, why, and the review: \(notice)")
        try expect(headline("web-app", store).button == "Review…", "the same click would only be refused again")

        // The user has repaired the file, and the service has written the rest.
        (cli.files, cli.problem) = ([], nil)
        cli.state.revision += 1
        await store.refresh().value
        await store.loadConfigFiles().value
        try expect(store.notices.isEmpty && headline("web-app", store).glyph == .fine, "no reason for something that is over: \(store.notices)")
        cli.problem = unwritten
        cli.state.revision += 1
        await store.refresh().value
        try expect(headline("web-app", store).button == "Rewrite Config Files", "the next time it can have another cause")
    }
}
