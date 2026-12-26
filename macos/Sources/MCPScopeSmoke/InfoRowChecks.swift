import MCPScopeCore
import MCPScopeUI

// A row of the status about something that works, such as one call that a server refused. It is neither a problem nor a
// pause. The command line tool gets more of these rows, so a code that the app does not know counts as the same.
@MainActor
extension MCPScopeSmoke {
    static func checkInfoRows() async throws {
        let cli = PageBackend()
        cli.state.signedOut = []
        cli.state.paused = ["linear"]
        cli.state.attention = [
            ["code": "call_refused", "severity": "info", "title": "notion refused the tool `private` (HTTP 401)", "detail": "If it needs an API key, save one.",
             "server": "notion", "action": "set_header", "command": "mcpscope vault set-header notion Authorization --value-stdin"],
            ["code": "server_paused", "severity": "info", "title": "linear is paused", "server": "linear", "action": "resume", "command": "mcpscope resume linear"],
        ]
        let store = await makePageStore(cli)
        let titles = ["Everything works except for 2 things", "linear is paused", "notion refused the tool \u{201C}private\u{201D} (HTTP 401)"]
        let lines = store.answer().lines
        try expect(lines.map(\.title) == titles && lines.map(\.glyph) == [.fine, .paused, .note] && lines[2].button == "Enter Key…"
            && lines[2].detail == "If it needs an API key, save one.", "no alarm and no pause, and it comes last: \(lines)")
        let notion = store.answer(for: .server("notion")).lines
        try expect(store.problemCount == 0 && store.overall == .fine && notion.map(\.glyph) == [.fine, .note]
            && store.server("notion").flatMap(store.state) == nil, "the server works: \(notion)")

        let panel = store.panelLines
        try expect(panel.map(\.title) == titles && panel[2].glyph == .note && panel[2].detail == lines[2].detail, "the words of the tool: \(panel)")
        try expect(store.solved(panel[1])?.title == "linear works again" && store.solved(panel[2]) == nil, "it worked all the time")

        await store.loadHealth().value
        await store.loadAudit().value
        try expect(store.healthSummary.findings.map(\.title) == Array(titles.dropFirst()), "Health has the same lines: \(store.healthSummary)")
        cli.files = [("web-app", "claude", ".mcp.json", "drift", "")]
        await store.loadConfigFiles().value
        try expect(store.overviewAnswer.lines.map(\.glyph) == [.problem, .paused, .note], "what is wrong comes first: \(store.overviewAnswer)")

        // While everything is paused, the pause is the answer.
        cli.state.on = ["web-app": ["linear": true]]
        cli.state.attention = [["code": "a_new_code", "severity": "info", "title": "Codex does not trust web-app yet", "repo": "web-app", "command": "x"],
                               ["code": "server_paused", "severity": "info", "title": "linear is paused", "server": "linear", "action": "resume", "command": "x"]]
        cli.state.revision += 1
        cli.files = []
        await store.refresh().value
        await store.loadConfigFiles().value
        try expect(store.answer().lines.map(\.title) == ["linear is paused", "Codex does not trust web-app yet"], "no notice at the top: \(store.answer())")
        let page = store.answer(for: .repo("web-app")).lines
        try expect(page.map(\.button) == ["Resume", nil] && page[1].problem?.command == "x", "no button that opens the same page: \(page)")
    }

    /// The command line tool also warns about a server that works, and about something in a repository that no click repairs.
    static func checkRowsOfNewerTool() async throws {
        let cli = PageBackend()
        (cli.state.signedOut, cli.state.paused) = ([], [])
        cli.state.attention = [
            ["code": "a_second_server", "severity": "warning", "title": "T3 Code has its own notion", "server": "notion"],
            ["code": "an_old_key", "severity": "warning", "title": "An agent in web-app uses an old key", "repo": "web-app", "command": "x"],
        ]
        let store = await makePageStore(cli)
        try expect(store.problemCount == 2 && store.servers.allSatisfy { store.state(of: $0) == nil }, "the lists of servers name no problem of notion")
        let panel = store.panelLines
        try expect(panel.map(\.button) == ["Show Details", "Show Details"] && panel.allSatisfy { store.solved($0) == nil }, "nobody knows what is better after that: \(panel)")
        try expect(store.answer(for: .repo("web-app")).lines.map(\.button) == ["Show Details", nil], "the way to the server, and none to the same page")

        // The page of the repository does what these commands do. Then the config files need no line of their own.
        cli.files = [("web-app", "claude", ".mcp.json", "drift", "")]
        await store.loadConfigFiles().value
        for (command, button) in [("mcpscope render --repo web-app", "Rewrite Config Files"), ("mcpscope adopt ~/web-app --claude-local-fallback", "Review…")] {
            cli.state.attention = [["code": "old_local_key", "severity": "warning", "title": "An agent in web-app uses an old key", "repo": "web-app", "command": command]]
            cli.state.revision += 1
            await store.refresh().value
            let page = store.answer(for: .repo("web-app")).lines
            try expect(page.map(\.button) == [button] && page[0].problem?.command == command, "\(command): \(page)")
            try expect(store.overviewAnswer.lines.map(\.button) == ["Show Details"], "one line, and the way to that button: \(store.overviewAnswer)")
        }
    }

    /// notion is signed out here, and T3 Code has its own notion. What happens to the one row does not happen to the other.
    static func checkTwoRowsOfOneServer() async throws {
        let cli = FakeBackend()
        cli.signedOut = ["notion"]
        cli.attention = [
            ["code": "also_in_t3code", "severity": "warning", "title": "T3 Code has its own notion", "server": "notion"],
            ["code": "sign_in_required", "severity": "warning", "title": "notion is signed out", "server": "notion", "action": "sign_in", "command": "x"],
            ["code": "files_not_written", "severity": "warning", "title": "MCPScope could not write all config files of web-app", "repo": "web-app"],
            ["code": "old_local_key", "severity": "warning", "title": "An agent in web-app uses an old key", "repo": "web-app"],
        ]
        let store = AppStore(backend: cli, host: FakeHost(), preferences: AppPreferences(defaults: MemoryDefaults()))
        await store.refresh().value
        let findings = store.healthSummary.findings
        try expect(Set(store.panelLines.map(\.id)).count == 4 && Set(findings.map(\.id)).count == 4, "four lines: \(store.panelLines) \(findings)")
        try expect(store.server("notion").flatMap(store.state)?.word == "Signed out", "the lists have the state here")

        cli.failures["login"] = "no browser"
        await store.signIn(to: "notion").value
        try expect(store.panelLines.map { store.failure(of: $0) != nil } == [false, true, false, false], "the error belongs to the button that failed")
        cli.failures = [:]
        await store.signIn(to: "notion").value
        try expect(store.panelLines.map(\.glyph) == [.problem, .working, .problem, .problem], "one of them waits for the browser: \(store.panelLines)")
        let pause = store.setPaused(true, server: "notion")
        try expect(store.attention.map(\.code) == ["also_in_t3code", "files_not_written", "old_local_key", "server_paused"], "a pause does not reach T3 Code")
        await pause.value
    }

    /// T3 Code and Codex leave out servers, because somebody chose that there or can still choose. Nothing is broken.
    static func checkLeftOutServers() async throws {
        let cli = PageBackend()
        cli.state.signedOut = []
        cli.state.attention = [
            ["code": "off_in_t3code", "severity": "info", "title": "linear is turned off in T3 Code", "server": "linear"],
            ["code": "codex_not_trusted", "severity": "info", "title": "Codex does not use the servers of web-app", "repo": "web-app", "command": "x"],
        ]
        cli.checks = [("codex.trust", "warn", "missing", "Codex does not trust these folders yet: /tmp/web-app.", ""),
                      ("t3code.servers", "warn", "off_in_t3code: linear", "linear is turned off in T3 Code.", "Turn it on there.")]
        let store = await makePageStore(cli)
        func headline(_ scope: Answer.Scope) -> String { store.answer(for: scope).headline.title }
        try expect(headline(.everything) == "Everything works except for 2 things" && headline(.repo("web-app")) == headline(.everything)
            && headline(.repo("docs-site")) == "Everything works" && store.overall == .fine, "the words of the command line tool: \(store.answer())")
        await store.loadHealth().value
        await store.loadAudit().value
        try expect(store.healthSummary.findings.map(\.title) == store.attention.map(\.title), "Health says it once: \(store.healthSummary.findings)")

        let trust = "mcpscope trust ~/web-app-fix"
        cli.state.attention?[1] = ["code": "codex_worktree_refused", "severity": "info", "title": "Codex ignores a worktree",
                                  "repo": "web-app", "command": trust]
        await store.refresh().value
        await store.loadHealth().value
        let findings = store.healthSummary.findings
        try expect(findings.count == 2 && findings.contains { $0.button == nil && $0.command == trust },
                   "one worktree notice with a copyable command: \(findings)")
        let warnings = cli.checks
        cli.checks = [("codex.trust", "ok", "", "All trusted.", ""), ("t3code.servers", "ok", "", "None disabled.", "")]
        await store.loadHealth().value
        try expect(!store.healthSummary.fine.contains("All trusted.") && !store.healthSummary.fine.contains("None disabled."),
                   "old checks do not contradict live warnings")
        cli.checks = warnings
        cli.state.attention = [["code": "server_paused", "severity": "info", "title": "linear is paused", "server": "linear", "action": "resume"]]
        cli.checks[1] = ("t3code.servers", "ok", "", "T3 Code leaves your servers as they are.", "")
        await store.refresh().value
        await store.loadHealth().value
        try expect(headline(.everything) == "Everything works" && store.healthSummary.fine.first == "T3 Code leaves your servers as they are."
            && store.healthSummary.findings.map(\.title) == ["linear is paused", "Codex does not trust these folders yet"]
            && store.healthSummary.findings.map(\.glyph) == [.paused, .note], "a pause says enough itself, and the trust is a note as in the status: \(store.healthSummary)")
    }
}
