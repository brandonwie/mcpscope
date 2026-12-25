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
        let titles = ["Everything works", "linear is paused", "notion refused the tool \u{201C}private\u{201D} (HTTP 401)"]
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
        await store.refresh().value
        try expect(store.answer().lines.map(\.title) == ["linear is paused", "Codex does not trust web-app yet"], "no notice at the top: \(store.answer())")
    }
}
