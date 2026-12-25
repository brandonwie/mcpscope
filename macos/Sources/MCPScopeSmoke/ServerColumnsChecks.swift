import Foundation
import MCPScopeCore
import MCPScopeUI

// Which columns the table of the servers has, and what a connection test says there.
@MainActor
extension MCPScopeSmoke {
    /// Every letter has the same width here, and a heading some room around it.
    private nonisolated static func width(_ text: String) -> CGFloat { CGFloat(text.count) * 7 + 8 }

    private static func columns(_ room: CGFloat, _ repos: [String], isFree: Bool = true, longestName: CGFloat = 100,
                                sorted: ServerColumns.Kind? = nil) -> ServerColumns {
        ServerColumns(room: room, repos: repos, isFree: isFree, longestName: longestName, sorted: sorted.map { .init($0, needs: 100) }, heading: width)
    }

    static func checkServerColumns() throws {
        let four = ["api-server", "docs-site", "mobile-app", "web-app"], boxes = four.map(ServerColumns.Kind.repo)
        func kinds(_ columns: ServerColumns) -> [ServerColumns.Kind] { columns.all.map(\.kind) }
        try expect(kinds(columns(650, four)) == [.server, .state, .type, .tools] + boxes, "the normal window beside the inspector")
        try expect(kinds(columns(560, four)) == [.server, .state, .tools] + boxes && kinds(columns(530, four)) == [.server, .state] + boxes,
                   "the columns that the inspector repeats go first")
        try expect(kinds(columns(370, four)) == [.server, .state, .usedBy], "names when the checkboxes have no room")
        try expect(kinds(columns(370, ["api", "web-app"])) == [.server, .state, .repo("api"), .repo("web-app")], "two checkboxes in the smallest window")
        try expect(kinds(columns(650, [])) == [.server, .state, .type, .tools], "no repository")
        try expect(kinds(columns(900, four + ["a", "b", "c"])) == [.server, .state, .type, .tools, .usedBy], "names instead of seven checkboxes")
        let six = four + ["billing-service", "playground"]
        try expect(kinds(columns(633, six)) == [.server, .state] + six.map(ServerColumns.Kind.repo), "six checkboxes in the normal window beside a scroll bar")
        try expect(kinds(columns(900, four, isFree: false)) == [.server, .state, .type, .tools, .usedBy]
                   && kinds(columns(370, four, isFree: false)) == [.server, .state, .usedBy], "the two tables before macOS 14.4")

        // Everything stays in sight, whatever the size is.
        let names = four + ["customer-support-dashboard", "infrastructure", "playground", "data"]
        for room in stride(from: CGFloat(350), through: 1500, by: 5) {
            for count in 0...names.count {
                let result = columns(room, Array(names.prefix(count)), longestName: 300)
                let total = result.all.map(\.width).reduce(26, +) + result.spacing * CGFloat(result.all.count)
                try expect(total <= room && total > room - 12, "\(count) repositories in \(room) points take \(total)")
                for kind in result.all.map(\.kind) {
                    let sorted = columns(room, Array(names.prefix(count)), longestName: 300, sorted: kind)
                    try expect(kinds(sorted) == kinds(result), "a click on the heading of \(kind) takes no column away")
                }
            }
        }

        let wide = columns(1100, four, longestName: 180), narrow = columns(650, four, longestName: 180)
        try expect(wide.all[0].width >= 180 && wide.all[1].width >= 170 && narrow.all[1].width == 97, "the long word for a state only when all of it fits")
        try expect(columns(1000, names, longestName: 500).all.last.map { $0.width >= 200 } == true
                   && columns(370, four, longestName: 300).all.last.map { $0.width >= 100 } == true, "a long name leaves room for the repositories")
        let calm = columns(700, four, longestName: 180), sorted = columns(700, four, longestName: 180, sorted: .repo("docs-site"))
        try expect(sorted.all[5].width == 100 && sorted.all[0].width < calm.all[0].width && sorted.all[4] == calm.all[4], "the arrow takes its room from the names")
    }

    static func checkShortNames() throws {
        func headings(_ columns: ServerColumns) -> [String] {
            columns.all.compactMap { column in
                guard case let .repo(name) = column.kind else { return nil }
                return ServerColumns.cut(name, to: column.width, width)
            }
        }
        try expect(ServerColumns.cut("web-app", to: 60, width) == "web-app" && ServerColumns.cut("customer-portal-backend", to: 64, width) == "cus…kend",
                   "a name without its middle, and more of its end")
        let portals = ["customer-portal-backend", "customer-portal-frontend", "customer-portal-mobile", "customer-portal-website"]
        let short = headings(columns(650, portals))
        try expect(short.count == 4 && Set(short).count == 4 && short.allSatisfy { $0.count < 13 }, "similar names stay apart: \(short)")
        // Nothing of the difference fits, so no click can hit the wrong repository.
        let versions = ["billing-service-v1-production", "billing-service-v2-production"]
        try expect(headings(columns(500, versions)).isEmpty && headings(columns(1100, versions)) == versions, "whole names, or no checkboxes")
    }

    static func checkServerTestWords() throws {
        func summary(_ failures: [String], ok: Bool = false, more: String = "") throws -> TestSummary {
            let list = String(decoding: try JSONEncoder().encode(failures), as: UTF8.self)
            return TestSummary(try decode("""
            {"ok": \(ok), "verdict": "", "repo_slug": "web-app", "server": "notion", "expected_endpoint": "", "failures": \(list), "warnings": []\(more)}
            """))
        }
        let probe = #", "live_probe": {"endpoint": "", "http_status": 200, "upstream_tool_count": 1, "latency_ms": 87}"#
        let pause = #", "kill_test": {"attempted": true, "passed": true, "tools_before_kill": 1, "tools_while_killed": 0, "tools_after_restore": 1, "restored_enabled": true, "detail": ""}"#
        try expect(try summary([], ok: true).success == "Works.", "a test without numbers")
        try expect(try summary([], ok: true, more: probe + pause).success == "Works: 1 tool in 87 ms. The pause works too.", "a test with a pause")
        try expect(try summary([]).reasons.map(\.text) == ["The test failed."], "a failure without a reason")

        let failed = try summary(["codex config check failed: no entry", "server \"notion-id\" requires sign-in (status=sign_in_required)",
                                  "claude config check failed: wrong address", "something new"])
        try expect(!failed.works && failed.reasons.map(\.text) == ["The Codex and Claude Code settings here do not point to MCPScope.", "notion needs a sign-in.", "something new"],
                   "one reason for all agents: \(failed.reasons)")
        try expect(failed.reasons.map(\.remedy) == [.rewriteFiles, .signIn, .testAgain], "what helps against each")
        try expect(failed.source.split(separator: "\n").count == 4, "all words of the test for Copy")
        // The entries that go around MCPScope: only a look at the repository helps, and the text names the file.
        let around = ["The entry notion of Codex in ~/dev/web-app/.codex/config.toml belongs to another repository or server.",
                      "The entry notion of Claude Code in ~/dev/web-app/.mcp.json goes directly to https://mcp.notion.example, not through MCPScope.",
                      "notion is also in the global settings of Codex (~/.codex/config.toml). Codex can load it twice or go around MCPScope."]
        let entries = try summary(around).reasons
        try expect(entries.map(\.text) == around && entries.map(\.remedy) == [.rewriteFiles, .openRepository, .openRepository], "entries around MCPScope: \(entries)")

        func pauseTest(restored: Bool, _ detail: String) throws -> TestSummary.Reason? {
            let result = #"{"attempted": true, "passed": false, "tools_before_kill": 5, "tools_while_killed": 5, "tools_after_restore": 5,"#
                + #" "restored_enabled": \#(restored), "detail": "\#(detail)"}"#
            return try summary([detail], more: #", "kill_test": "# + result).reasons.first
        }
        let stuck = try pauseTest(restored: false, "MCPScope failed to re-enable notion after the test, so it is still paused")
        try expect(stuck?.text == "notion is still paused after the test." && stuck?.remedy == .resume, "a pause that did not end")
        let useless = try pauseTest(restored: true, "the server still had 5 tools while it was paused")
        try expect(useless?.text == "The pause test of notion failed: the server still had 5 tools while it was paused" && useless?.remedy == .testAgain, "a pause without effect")

        let answer = try summary(["loopback MCP probe failed: server is currently disabled"]).reasons
        try expect(answer.map(\.text) == ["notion did not answer: server is currently disabled"] && answer[0].remedy == .testAgain, "the answer of the server is no word of the test")
    }

    /// What the page makes of the tests: the first line, the table, the buttons, and when a test says nothing any more.
    static func checkServerTests() async throws {
        let shelf = Shelf()
        let store = await shelf.open()
        func test(_ name: String, _ repo: String) throws -> TestSummary? { store.testSummary(of: try server(store, name), in: store.repo(repo)!) }
        func buttons(_ name: String, _ repo: String) throws -> [TestSummary.Remedy?] {
            try test(name, repo).map { store.reasons(of: $0, for: try server(store, name)).map(\.button) } ?? []
        }

        shelf.failures["web-app"] = ["codex config check failed: no entry", "mcpscope_list does not include notion", "loopback MCP probe failed: HTTP 502"]
        await store.testConnection(of: "notion", in: "web-app").value
        let line = store.answer(for: .server("notion")).headline
        try expect(line.title == "The connection test in web-app failed" && line.glyph == .problem && store.repoOfFirstLine(about: try server(store, "notion")) == "web-app",
                   "no green check above a failed test: \(line)")
        try expect(store.serverRows.first { $0.name == "notion" }?.state?.word == "Test failed", "the same in the table")
        try expect(try buttons("notion", "web-app") == [.rewriteFiles, nil, .testAgain], "one button for each remedy, at its last reason")

        shelf.calls = []
        await store.apply(.rewriteFiles, to: "notion", in: "web-app").value
        try expect(shelf.calls == ["render", "verify web-app notion"], "the repair, and then the test again: \(shelf.calls)")
        try expect(try buttons("notion", "web-app") == [nil, .testAgain], "what is still wrong")
        shelf.failures["web-app"] = []
        await store.apply(.testAgain, to: "notion", in: "web-app").value
        try expect(try test("notion", "web-app")?.works == true && store.answer(for: .server("notion")).headline.title == "Works", "the test passes")
        await store.testConnection(of: "github", in: "web-app").value
        try expect(store.answer(for: .server("github")).headline.title == "Works", "a test knows it before the service has connected")

        // A newer state can show that the old success says nothing any more.
        shelf.set("notion", ["killed": true, "oauth_status": "disabled"])
        await store.refresh().value
        try expect(try test("notion", "web-app") == nil, "no success beside a pause")
        shelf.set("notion", ["killed": false, "oauth_status": "authenticated"])
        shelf.repos[3]["servers"] = [Shelf.use("notion", on: false), Shelf.use("linear", on: true)]
        await store.refresh().value
        try expect(try test("notion", "web-app") == nil, "no result where the server is off")

        // The first lines have the button for a sign-in, and after the sign-in the reason is gone.
        shelf.failures["web-app"] = ["server \"linear\" requires sign-in (status=sign_in_required)"]
        shelf.warn("linear", "sign_in")
        await store.testConnection(of: "linear", in: "web-app").value
        await store.refresh().value
        try expect(try test("linear", "web-app")?.works == false && buttons("linear", "web-app") == [nil], "not the same button twice")
        shelf.set("linear", ["oauth_status": "authenticated"])
        await store.refresh().value
        try expect(try test("linear", "web-app") == nil && store.failedTests(of: server(store, "linear")).isEmpty, "a reason that is gone")

        // A test that could not run has its own words.
        await store.testConnection(of: "notion", in: "api-server").value
        try expect(try test("notion", "api-server")?.reasons.first?.remedy == .testAgain && buttons("notion", "api-server") == [.testAgain], "a test that could not run")
    }
}
