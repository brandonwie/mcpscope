import MCPScopeCore
import MCPScopeUI

// Rows of the status that need more than one click: the own settings of Codex are in the way of a server, now or as soon as it
// trusts the folder, or Git sees the access token of MCPScope in a config file. Each row is there once, at the right repositories, and where it leads there is
// a button or the command.
@MainActor
extension MCPScopeSmoke {
    static func checkWaysOut() async throws {
        try await checkServersInCodex()
        try await checkCodexThatWouldStop()
        try await checkTokenInGit()
    }

    /// linear is off in api-server. Its entry is in the file of Codex all the same, so Codex does not start there either.
    /// docs-site has no Codex.
    private static func checkServersInCodex() async throws {
        let cli = PageBackend(), effect = "The command takes linear out of Codex in every folder, with its keys."
        cli.state.signedOut = []
        cli.state.on = ["api-server": ["linear": false, "notion": true], "docs-site": ["linear": true], "web-app": ["linear": true]]
        cli.state.attention = [
            ["code": "codex_does_not_start", "severity": "warning", "title": "linear keeps Codex from starting", "server": "linear",
             "detail": "Codex does not start in api-server and web-app, because its own settings have a command for linear.",
             "repos": ["api-server", "web-app"], "command": "codex mcp remove linear", "effect": effect],
            ["code": "off_in_codex", "severity": "warning", "title": "notion is turned off in Codex", "server": "notion",
             "repos": ["api-server"], "command": "mcpscope render"],
        ]
        let store = await makePageStore(cli), titles = store.attention.map(\.title)
        func lines(_ slug: String) -> [String] { store.answer(for: .repo(slug)).lines.map(\.title) }
        try expect(lines("api-server") == titles && lines("web-app") == [titles[0]] && lines("docs-site") == ["Everything works"]
            && store.repos.map(store.glyph) == [.problem, nil, .problem], "the repositories that the status names: \(store.repos.map(store.glyph))")

        cli.checks = [("codex.servers", "fail", "codex_does_not_start: linear", "Codex does not start in api-server and web-app.",
                       "Repair it with: codex mcp remove linear"), ("render.drift", "fail", "x", "Some config files are out of date: a.", "x")]
        cli.files = [("api-server", "codex", ".codex/config.toml", "drift", "")]
        cli.conflicts = [("api-server", "codex_does_not_start", "codex", "linear", "x"), ("web-app", "codex_does_not_start", "codex", "linear", "x"),
                         ("api-server", "off_in_codex", "codex", "notion", "x")]
        await store.loadHealth().value
        await store.loadAudit().value
        let findings = store.healthSummary.findings
        try expect(findings.map(\.title) == titles && findings.map(\.button) == ["Show Details", "Rewrite"]
            && findings.map(\.command) == ["codex mcp remove linear", "mcpscope render"], "Health says each of them once: \(findings)")
        try expect(store.overviewAnswer.lines.map(\.title) == titles, "and so does the Overview: \(store.overviewAnswer)")

        // The status knows about linear, but only the check names the second server.
        cli.checks.append(("codex.servers", "fail", "own_key_in_codex: sentry", "Codex cannot use sentry in web-app.",
                           "Repair it with: codex mcp remove sentry"))
        await store.loadHealth().value
        let commands = store.healthSummary.findings.compactMap(\.command)
        try expect(commands == ["codex mcp remove linear", "mcpscope render", "codex mcp remove sentry"],
                   "one check must not hide another server: \(commands)")
        cli.checks.removeLast()

        // Only the page of the server has the command, so only there the app says what the command does.
        let detail = store.attention[0].detail, page = store.answer(for: .server("linear")).headline
        try expect(page.detail == "\(detail) \(effect)" && page.problem?.command == "codex mcp remove linear", "the page of the server: \(page)")
        let others = [store.overviewAnswer.headline.detail, store.answer(for: .repo("web-app")).headline.detail, findings[0].detail]
        try expect(others == [detail, detail, detail] && store.overviewAnswer.headline.commandToCopy == nil, "the pages without the command: \(others)")
        let panel = store.panelLines[0]
        try expect(panel.detail == "Codex does not start in api-server and web-app." && panel.fullDetail == detail && panel.button == "Show Details",
                   "the panel has less room: \(panel)")

        (cli.state.attention, cli.files) = ([], [])
        cli.state.revision += 1
        cli.checks.removeLast()
        await store.refresh().value
        await store.loadHealth().value
        let check = store.healthSummary.findings
        try expect(check.map(\.button) == [nil] && check.map(\.command) == ["codex mcp remove linear"], "only the check knows it: \(check)")
    }

    /// Codex ignores web-app now, and its own settings have linear too. The question would only end in an error.
    private static func checkCodexThatWouldStop() async throws {
        func row(_ command: String) -> [String: Any] {
            ["code": "codex_not_trusted", "severity": "info", "title": "Codex does not use the servers of web-app", "repo": "web-app", "command": command]
        }
        let cli = PageBackend(), command = "codex mcp remove linear && mcpscope trust web-app"
        cli.state.signedOut = []
        cli.state.attention = [row(command)]
        let store = await makePageStore(cli), first = try value(of: store.attention.first)
        let line = store.answer(for: .repo("web-app")).lines.last
        try expect(line?.problem == first && line?.button == nil && line?.commandToCopy == command,
                   "the repository shows the command and its full warning: \(String(describing: line))")
        store.fix(first)
        try expect(first.buttonTitle == "Show Details" && store.confirmation == nil && store.route == .repos("web-app"), "every other page leads there: \(store.route)")

        cli.state.attention = [row("mcpscope trust web-app")]
        cli.state.revision += 1
        await store.refresh().value
        try expect(store.answer(for: .repo("web-app")).lines.last?.button == "Let Codex Use It…", "the user has run the first command: \(store.attention)")
    }

    private static func checkTokenInGit() async throws {
        let cli = PageBackend(), title = "Git sees the access token of MCPScope in web-app"
        cli.state.signedOut = []
        cli.checks = [("render.drift", "fail", "x", "x", "x")]
        cli.files = [("docs-site", "claude", ".mcp.json", "drift", ""), ("web-app", "claude", ".mcp.json", "refused_tracked", "Git sees this file"),
                     ("web-app", "codex", ".codex/config.toml", "refused_drift", "somebody changed the entry notion")]
        cli.exposed = ["web-app/.mcp.json"]
        cli.state.attention = []
        let store = await makePageStore(cli)
        await store.loadHealth().value
        await store.loadAudit().value
        let files = ["1 config file is out of date", "A config file of web-app was changed by hand"]
        try expect(store.healthSummary.findings.map(\.title) == [title] + files,
                   "without the service only the files say it: \(store.healthSummary.findings.map(\.title))")

        // Only the first two commands are something that the app can do.
        for (command, onPage, inHealth, effect) in [
            ("mcpscope adopt ~/web-app --claude-local-fallback", "Review…", "Review…", nil),
            ("mcpscope adopt ~/web-app --vendors claude", "Review…", "Review…", "The command takes Codex out of web-app."),
            ("mcpscope render --repo web-app", "Rewrite Config Files", "Rewrite", nil),
            ("git -C ~/web-app rm --cached -f .mcp.json && mcpscope adopt ~/web-app", nil, "Show Details", "Commit the removal afterwards."),
            ("mcpscope remove-repo web-app --clean", nil, "Show Details", "The command disconnects web-app."),
        ] as [(String, String?, String, String?)] {
            cli.state.attention = [["code": "git_sees_token", "severity": "warning", "title": title, "detail": "Git sees it.", "repo": "web-app",
                                    "command": command, "effect": effect ?? ""]]
            cli.state.revision += 1
            await store.refresh().value
            let page = store.answer(for: .repo("web-app")).headline, health = store.healthSummary.findings
            try expect(page.title == title && page.button == onPage && page.problem?.command == command, "\(command) on the page: \(page)")
            try expect(health.map(\.title) == [title] + files && health[0].button == inHealth, "\(command) in Health: \(health)")
            // Beside such a sentence there is always Copy Command, also when there is another button.
            try expect(page.detail == (["Git sees it.", effect].compactMap { $0 }.joined(separator: " ")) && page.commandToCopy == (effect == nil ? nil : command),
                       "\(command) and what it does: \(page)")
            try expect([health[0].detail, store.overviewAnswer.headline.detail] == ["Git sees it.", "Git sees it."]
                && store.panelLines[0].detail == "Whoever gets a commit with it gets the token too.", "\(command) is not there: \(health[0])")
            try expect(store.overviewAnswer.lines.map(\.title) == [title, "1 config file is out of date", "1 config file needs a look"],
                       "the file is there once: \(store.overviewAnswer)")
        }
    }
}
