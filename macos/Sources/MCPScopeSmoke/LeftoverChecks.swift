import Foundation
import MCPScopeCore
import MCPScopeUI

// What the notice says when a change could not take back everything. The answers have the form of the command line tool.
@MainActor
extension MCPScopeSmoke {
    static func checkLeftovers() async throws {
        try await checkDisconnectNotice()
        try await checkRemovalNotice()
        try await checkPermissionNotice()
        try await checkAgentsNotice()
        try await checkReviewOfRefusal()
    }

    private static func store(_ cli: FakeBackend, _ timing: AppStore.Timing = .init()) async -> AppStore {
        let store = AppStore(backend: cli, preferences: AppPreferences(defaults: MemoryDefaults()), timing: timing)
        await store.refresh().value
        return store
    }

    /// Accepts the open question and waits for the notice about it.
    private static func accept(_ store: AppStore, _ text: String) async throws -> Notice {
        guard let question = store.confirmation else { throw Failure(description: "expected a question") }
        store.accept(question)
        try await eventually(text) { store.notices.last?.text == text }
        return store.notices.last!
    }

    private static let tracked = "Git tracks this file, so MCPScope does not change it"
    private static func file(_ agent: String, _ path: String, _ reason: String, _ repair: String = "") -> [String: Any] {
        ["agent": agent, "path": path, "reason": reason, "repair": repair]
    }

    private static func checkDisconnectNotice() async throws {
        let cli = FakeBackend(), store = await store(cli)
        store.askToDisconnect("docs-site", removingFiles: false)
        var notice = try await accept(store, "docs-site is disconnected.")
        try expect(notice.kind == .success && notice.detail == nil && notice.backupID == "backup-4" && cli.calls.contains("remove-repo docs-site"),
                   "a way back: \(notice)")

        cli.left = [file("claude", NSHomeDirectory() + "/web-app/.mcp.json", tracked + ", so the entries of MCPScope stay in it"),
                    file("", "/tmp/web-app-login", "this worktree is not there now", "mcpscope adopt /tmp/web-app")]
        cli.worktreeOf = "api-server"
        store.askToDisconnect("web-app", removingFiles: true)
        try expect(store.confirmation?.message.hasPrefix("MCPScope makes a backup first.") == true, "a backup, also when the files go away")
        notice = try await accept(store, "web-app is disconnected.")
        try expect(notice.kind == .warning && notice.detail == """
            It is a worktree of api-server, so it gets the servers of api-server now.
            ~/web-app/.mcp.json: \(tracked), so the entries of MCPScope stay in it.
            /tmp/web-app-login: this worktree is not there now. Repair it with: mcpscope adopt /tmp/web-app
            """, "each file that stays, with its reason: \(notice.detail ?? "")")

        // The words about a change that somebody stopped, and a worktree whose files could not get the servers of its repo.
        let other = FakeBackend(), next = await self.store(other)
        other.worktreeOf = "web-app"
        other.blocked = [file("claude", "/tmp/web-app-login/.mcp.json", tracked), file("", "/tmp/web-app-login", "permission denied")]
        other.notes = ["The last change of this folder was stopped in the middle. After an undo of this change, `mcpscope restore 1` brings it back."]
        other.notes.append("The entries of MCPScope went out of .mcp.json, because web-app has no servers for Claude Code.")
        next.askToDisconnect("docs-site", removingFiles: true)
        notice = try await accept(next, "docs-site is disconnected.")
        try expect(notice.kind == .warning && notice.detail == """
            It is a worktree of web-app, so it gets the servers of web-app now.
            /tmp/web-app-login/.mcp.json is out of date, so Claude Code does not get them there: \(tracked).
            /tmp/web-app-login is out of date, so its agents do not get them there: permission denied.
            The last change of this folder was stopped in the middle. After an undo of this change, \u{201C}mcpscope restore 1\u{201D} brings it back.
            The entries of MCPScope went out of .mcp.json, because web-app has no servers for Claude Code.
            """, "who gets no servers, and what else happened: \(notice.detail ?? "")")
    }

    /// Where a file could not change, nobody starts the server.
    private static func checkPermissionNotice() async throws {
        let cli = FakeBackend(), store = await store(cli)
        await store.disallowCommand(of: "linear").value
        try expect(store.notices.last?.kind == .success && store.notices.last?.text == "MCPScope no longer runs the command of linear."
            && store.notices.last?.detail == "Agents in web-app start it themselves, in new sessions." && store.notices.last?.review == nil,
                   "who starts it now: \(store.notices)")
        cli.left = [file("claude", "/tmp/web-app/.mcp.json", tracked, "mcpscope adopt /tmp/web-app --claude-local-fallback")]
        await store.disallowCommand(of: "linear").value
        try expect(store.notices.last?.kind == .warning && store.notices.last?.detail == """
            Agents in web-app start it themselves, in new sessions.
            /tmp/web-app/.mcp.json is out of date, so Claude Code does not get linear there: \(tracked).
            """, "an agent that has it no longer: \(store.notices.last?.detail ?? "")")
        try expect(store.notices.last?.review == "web-app", "the page Connect can do that, so nobody needs the command")

        // Somebody has to read a command before he can use it.
        var timing = AppStore.Timing()
        timing.warning = .milliseconds(20)
        let quick = await self.store(cli, timing)
        await quick.disallowCommand(of: "linear").value
        cli.left = [file("claude", "/tmp/web-app/.mcp.json", tracked)]
        await quick.disallowCommand(of: "notion").value
        try expect(quick.notices.count == 2, "two notices: \(quick.notices)")
        try await eventually("a warning that leaves by itself") { quick.notices.map(\.item) == [.server("linear")] }
    }

    private static func checkRemovalNotice() async throws {
        let cli = FakeBackend(), store = await store(cli)
        let changed = "somebody changed the entry notion after MCPScope wrote it"
        cli.left = [file("claude", "/tmp/web-app/.mcp.json", changed, "mcpscope adopt /tmp/web-app --takeover-foreign"),
                    file("claude", "/tmp/web-app-login/.mcp.json", changed, "mcpscope adopt /tmp/web-app-login --takeover-foreign"),
                    file("codex", "/tmp/web-app/.codex/config.toml", tracked)]
        cli.skipped = ["The key of notion stays."]
        store.askToRemoveServer("notion")
        let notice = try await accept(store, "Removed notion.")
        try expect(notice.kind == .warning && notice.backupID == "backup-5" && notice.review == "web-app" && notice.detail == """
            The key of notion stays.
            /tmp/web-app/.mcp.json: \(changed).
            /tmp/web-app-login/.mcp.json: \(changed). Repair it with: mcpscope adopt /tmp/web-app-login --takeover-foreign
            /tmp/web-app/.codex/config.toml: \(tracked). Take notion out of it by hand.
            """, "where the server still is: \(notice.detail ?? "")")
    }

    private static func checkAgentsNotice() async throws {
        let cli = FakeBackend(), store = await store(cli)
        func change(_ actions: [(status: String, detail: String)]) async -> Notice? {
            cli.files = actions.map { ["repo": "web-app", "vendor": "codex", "path": "/tmp/web-app/.codex/config.toml", "status": $0.status, "detail": $0.detail] }
            await store.setAgents(["claude"], of: "web-app").value
            return store.notices.last
        }
        try expect(await change([]) == nil, "no words about a choice that the same check box takes back")
        let changed = await change([("removed", "somebody changed the entry linear after MCPScope wrote it. Only the backup has that now")])
        try expect(changed?.kind == .success && changed?.text == "Changed the agents of web-app." && changed?.backupID == "backup-6"
            && changed?.detail == "/tmp/web-app/.codex/config.toml: somebody changed the entry linear after MCPScope wrote it. Only the backup has that now.",
                   "a change that only the backup can bring back: \(String(describing: changed))")
        let kept = await change([("kept", tracked + ", so the entries of MCPScope stay in it"), ("removed", "")])
        try expect(kept?.kind == .warning && kept?.detail?.hasSuffix("stay in it.") == true && kept?.detail?.contains("\n") == false, "a file that stays")
    }

    /// The same with the real command line tool, in the temporary home of `run()`.
    static func checkLeftovers(with cli: CLIRunner, in home: URL) async throws {
        let root = home.appendingPathComponent("docs-site"), git = try CLIRunner(binaryURL: URL(fileURLWithPath: "/usr/bin/git"))
        _ = try await git.runRaw(["init", "--quiet", root.path])
        func write(_ text: String, to file: String) throws { try text.write(to: root.appendingPathComponent(file), atomically: true, encoding: .utf8) }
        try write(#"{"mcpServers": {"linear": {"type": "http", "url": "https://linear.example/mcp"}}}"#, to: ".mcp.json")
        try write("!.mcp.json\n", to: ".gitignore")
        let store = AppStore(backend: cli, preferences: AppPreferences(defaults: MemoryDefaults()))
        await store.refresh().value

        // Git would see the access token in .mcp.json, so Claude Code gets the servers from its own settings.
        await store.scan(folder: root).value
        guard let found = store.scan.value?.repos.first else { throw Failure(description: "expected a repo: \(store.scan)") }
        let review = ConnectReview(found, connected: store.repos)
        try expect(!review.isBlocked && review.agents.allSatisfy(\.isOn)
            && review.ownClaudeSettings?.hasPrefix("Git sees .mcp.json, because .gitignore has the rule !.mcp.json in line 1, so") == true,
                   "another way for Claude Code: \(review.text) \(review.ownClaudeSettings ?? "none")")
        await store.connect(found).value
        let settings = try String(contentsOf: home.appendingPathComponent(".claude/.claude.json"), encoding: .utf8)
        let config = try String(contentsOf: root.appendingPathComponent(".mcp.json"), encoding: .utf8)
        try expect(settings.contains("/r/docs-site/") && !config.contains("/r/docs-site/") && store.repo("docs-site") != nil,
                   "the servers in the own settings only: \(store.notices)")
        await store.checkAgain(found).value
        guard let after = store.scan.value?.repos.first else { throw Failure(description: "expected a repo") }
        try expect(ConnectReview(after, connected: store.repos).glyph == .fine, "nothing left to repair: \(ConnectReview(after, connected: store.repos).text)")

        // Git tracks the file of an agent that leaves, so the entries stay in it.
        _ = try await git.runRaw(["-C", root.path, "add", "--force", ".codex/config.toml"])
        await store.setAgents(["claude", "agy", "opencode"], of: "docs-site").value
        let kept = store.notices.last?.detail ?? ""
        try expect(store.notices.last?.kind == .warning && store.notices.last?.text == "Changed the agents of docs-site."
            && kept.contains(".codex/config.toml: Git tracks this file with the access token of MCPScope in it, ")
            && kept.contains("so the entries of MCPScope stay in it. Take them out before the next commit, or take the file out of Git with: git -C ")
            && kept.hasSuffix(" rm --cached -f .codex/config.toml."),
                   "a file that stays: \(store.notices)")

        store.askToDisconnect("docs-site", removingFiles: true)
        let goodbye = try await accept(store, "docs-site is disconnected.")
        try expect(goodbye.backupID != nil, "a way back: \(goodbye)")
        try await eventually("a repo that is gone") { store.repo("docs-site") == nil }
        await store.askToUndo(goodbye).value
        guard let undo = store.confirmation else { throw Failure(description: "expected a question before the undo") }
        store.accept(undo)
        try await eventually("a repo that is back") { store.repo("docs-site")?.vendors.count == 3 }
    }

    /// The Connect page can do what the command says, so the notice leads there.
    private static func checkReviewOfRefusal() async throws {
        let cli = FakeBackend(), store = await store(cli)
        let claude = "/tmp/web-app/.mcp.json: \(tracked).", codex = "/tmp/web-app/.codex/config.toml: somebody changed the entry linear after MCPScope wrote it."
        cli.failures = ["agents": "MCPScope may not change these config files, so nothing changed:\n  \(claude)\n"
            + "To use your own Claude Code settings instead of the shared file: mcpscope adopt /tmp/web-app --vendors claude --claude-local-fallback"]
        await store.setAgents(["claude"], of: "web-app").value
        try expect(store.notices.last?.kind == .error && store.notices.last?.review == "web-app"
            && store.notices.last?.detail == "MCPScope may not change this config file, so nothing changed: \(claude)", "Review in place of the command: \(store.notices)")
        cli.failures = ["agents": "MCPScope may not change these config files, so nothing changed:\n  \(claude)\n  \(codex)\n"
            + "To let MCPScope write them, after a backup: mcpscope adopt /tmp/web-app --vendors claude,codex --claude-local-fallback --takeover-foreign"]
        await store.setAgents(["claude", "codex"], of: "web-app").value
        try expect(store.notices.last?.review == "web-app"
            && store.notices.last?.detail == "MCPScope may not change these config files, so nothing changed:\n  \(claude)\n  \(codex)", "a line for each file: \(store.notices)")
        cli.failures = ["agents": "permission denied"]
        await store.setAgents(["claude"], of: "web-app").value
        try expect(store.notices.last?.detail == "permission denied" && store.notices.last?.review == nil, "no review of another error")
    }
}
