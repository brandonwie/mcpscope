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
        try await checkRepoScopedFileStatus(cli, store)
    }

    /// A repo-scoped `file_changed` or `files_old` status item must only suppress config-file lines of that repo,
    /// keep concise non-terminal wording in the panel, and hold its place when solved under the pointer.
    private static func checkRepoScopedFileStatus(_ cli: PageBackend, _ store: AppStore) async throws {
        cli.files = [("docs-site", "claude", ".mcp.json", "refused_drift", "somebody changed the entry notion")]
        cli.checks = [("render.drift", "fail", "x", "Some config files are out of date: a.", "x")]
        cli.problem = [
            "code": "file_changed", "severity": "warning", "repo": "web-app",
            "command": "mcpscope adopt ~/web-app --vendors codex",
            "title": "A config file of web-app needs a look",
            "detail": "~/web-app/.mcp.json: somebody changed the entry notion. MCPScope leaves it alone, so Claude Code may not get the right servers there. Put it right yourself, or use the command: it connects web-app without Claude Code.",
        ]
        cli.state.revision += 1
        await store.refresh().value
        await store.loadHealth().value
        await store.loadAudit().value

        try expect(headline("docs-site", store).title == "1 config file needs a look" && headline("docs-site", store).glyph == .problem,
                   "another repo's config-file problem is not hidden: \(headline("docs-site", store))")
        try expect(store.overviewAnswer.lines.map(\.title) == ["A config file of web-app needs a look", "1 config file needs a look"],
                   "Overview shows both repositories: \(store.overviewAnswer)")
        try expect(store.healthSummary.findings.map(\.title) == ["A config file of web-app needs a look", "A config file of docs-site was changed by hand"],
                   "Health keeps web-app status item when configFiles only covers docs-site: \(store.healthSummary.findings)")

        let panel = PanelModel(store: store)
        panel.remember(panel.lines)
        panel.isPointerInside = true
        let first = panel.lines[0].line
        try expect(first.detail == "MCPScope leaves it alone. Agents there may not follow the switches."
            && first.detail?.contains("use the command") == false, "no raw terminal prose in panel: \(first)")

        cli.problem = nil
        cli.state.revision += 1
        await store.refresh().value
        try expect(panel.lines.count == 1 && panel.lines[0].line.title == "web-app has its config files"
            && panel.lines[0].line.glyph == .fine && panel.lines[0].solvedFrom == first,
                   "resolved file_changed holds its place and room while pointer is inside: \(panel.lines)")
    }
}
