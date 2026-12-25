import Foundation
import MCPScopeCore
import MCPScopeUI

// What the notice says when a change could not take back everything. The answers have the form of the command line tool.
@MainActor
extension MCPScopeSmoke {
    static func checkLeftovers() async throws {
        try await checkDisconnectNotice()
        try await checkRemovalNotice()
        try await checkAgentsNotice()
        try await checkReviewOfRefusal()
    }

    private static func store(_ cli: FakeBackend) async -> AppStore {
        let store = AppStore(backend: cli, preferences: AppPreferences(defaults: MemoryDefaults()))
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
            It is a worktree of api-server, so its agents get the servers of api-server now.
            ~/web-app/.mcp.json: \(tracked), so the entries of MCPScope stay in it.
            /tmp/web-app-login: this worktree is not there now. Repair it with: mcpscope adopt /tmp/web-app
            """, "each file that stays, with its reason: \(notice.detail ?? "")")
    }

    private static func checkRemovalNotice() async throws {
        let cli = FakeBackend(), store = await store(cli)
        cli.left = [file("claude", "/tmp/web-app/.mcp.json", "somebody changed the entry notion after MCPScope wrote it", "mcpscope adopt /tmp/web-app --takeover-foreign"),
                    file("codex", "/tmp/web-app/.codex/config.toml", tracked)]
        cli.skipped = ["The key of notion stays."]
        store.askToRemoveServer("notion")
        let notice = try await accept(store, "Removed notion.")
        try expect(notice.kind == .warning && notice.backupID == "backup-5" && notice.detail == """
            The key of notion stays.
            /tmp/web-app/.mcp.json: somebody changed the entry notion after MCPScope wrote it. Repair it with: mcpscope adopt /tmp/web-app --takeover-foreign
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

    /// The Connect page can do what the command says, so the notice leads there.
    private static func checkReviewOfRefusal() async throws {
        let cli = FakeBackend(), store = await store(cli)
        cli.failures = ["agents": "MCPScope may not change these config files, so nothing changed:\n  /tmp/web-app/.mcp.json: \(tracked).\n"
            + "To use your own Claude Code settings instead of the shared file: mcpscope adopt /tmp/web-app --vendors claude --claude-local-fallback"]
        await store.setAgents(["claude"], of: "web-app").value
        try expect(store.notices.last?.kind == .error && store.notices.last?.review == "web-app", "Review for a file that MCPScope may not write")
        cli.failures = ["agents": "permission denied"]
        await store.setAgents(["claude"], of: "web-app").value
        try expect(store.notices.last?.detail == "permission denied" && store.notices.last?.review == nil, "no review of another error")
    }
}
