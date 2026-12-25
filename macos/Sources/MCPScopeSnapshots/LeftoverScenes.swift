import Foundation
import MCPScopeCore
import MCPScopeUI

/// What stays when a server or a repository leaves, and a file that MCPScope may not change.
@MainActor
extension Scene {
    static let leftovers: [Scene] = [
        page("repository-disconnected", .repos("docs-site")) { store in
            store.askToDisconnect("docs-site", removingFiles: true)
            await accept(in: store)
        },
        page("servers-removed", .servers("linear")) { store in
            store.askToRemoveServer("linear")
            await accept(in: store)
        },
        page("servers-removal", .servers("github")) { $0.askToRemoveServer("github") },
        page("servers-disallowed", .servers("playwright")) { await $0.disallowCommand(of: "playwright").value },
        page("repository-agents-changed", .repos("web-app")) { await $0.setAgents(["claude"], of: "web-app").value },
        page("repository-agents-refused", .repos("docs-site")) { await $0.setAgents(Agent.connectable, of: "docs-site").value },
    ]

    private static func page(_ name: String, _ route: Route, _ prepare: @escaping @MainActor (AppStore) async -> Void) -> Scene {
        Scene(name: "window-" + name, surface: .window(route), mood: .fine, prepare: prepare, sample: { _ in LeftoverSample() })
    }

    private static func accept(in store: AppStore) async {
        guard let question = store.confirmation else { return }
        store.accept(question)
        for _ in 0 ..< 100 where store.notices.isEmpty { try? await Task.sleep(for: .milliseconds(20)) }
    }
}

/// `Sample` with changes that cannot take everything back.
@MainActor
private final class LeftoverSample: PartialBackend {
    private let sample = Sample(.fine)
    private var gone: Set<String> = []
    private let tracked = "Git tracks this file, so MCPScope does not change it"

    func status() async throws -> StatusSnapshot {
        try changed(await sample.status()) { json in
            json["repos"] = EditedSample.rows(json["repos"]).filter { !gone.contains($0["slug"] as? String ?? "") }.map { repo in
                repo.merging(["servers": EditedSample.rows(repo["servers"]).filter { !gone.contains($0["name"] as? String ?? "") }]) { $1 }
            }
            json["catalog"] = EditedSample.rows(json["catalog"]).filter { !gone.contains($0["name"] as? String ?? "") }
        }
    }

    func removeRepo(slug: String, clean: Bool) async throws -> RemoveRepoResult {
        gone.insert(slug)
        return try decode(["removed": slug, "backup_id": "backup-1", "left": [
            note("claude", "\(slug)/.mcp.json", tracked + ", so the entries of MCPScope stay in it"),
            note("", "\(slug)-login", "this worktree is not there now, so the entries of MCPScope stay in its files. To remove them when it is back, "
                + "connect the repository again, and then disconnect it"),
        ]])
    }

    func removeServer(name: String) async throws -> RemoveServerResult {
        gone.insert(name)
        return try decode(["server": name, "repos": ["web-app"], "backup_id": "backup-1", "left": [
            note("claude", "web-app/.mcp.json", "somebody changed the entry \(name) after MCPScope wrote it", "mcpscope adopt ~/dev/web-app --takeover-foreign"),
            note("codex", "web-app/.codex/config.toml", tracked),
        ]])
    }

    func disallow(server: String) async throws -> DisallowResult {
        try decode(["server": server, "changed_repos": ["docs-site", "web-app"], "left": [
            note("claude", "web-app/.mcp.json", tracked, "mcpscope adopt ~/dev/web-app --claude-local-fallback"),
        ]])
    }

    func setAgents(repo: String, agents: [String]) async throws -> AgentsResult {
        guard agents.count == 1 else {
            throw CLIRunnerError.executionFailed(code: 1, stderr: """
                mcpscope: MCPScope may not change these config files, so nothing changed:
                  ~/dev/\(repo)/.mcp.json: \(tracked).
                To leave Claude Code out: mcpscope agents codex agy opencode --repo \(repo)
                To use your own Claude Code settings instead of the shared file: mcpscope adopt ~/dev/\(repo) --vendors claude,codex,agy,opencode \
                --claude-local-fallback
                """)
        }
        return try decode(["repo": repo, "agents": agents, "backup_id": "backup-1", "render": ["actions": [
            ["repo": repo, "vendor": "codex", "path": path("\(repo)/.codex/config.toml"), "status": "removed",
             "detail": "somebody changed the entry linear after MCPScope wrote it. Only the backup has that now"],
        ]]])
    }

    func ensureInitialized() async throws {}
    func activity() async throws -> [ActivityEvent] { try await sample.activity() }
    func serviceStatus() async throws -> ServiceStatus { try await sample.serviceStatus() }

    private func path(_ place: String) -> String { NSHomeDirectory() + "/dev/" + place }
    private func note(_ agent: String, _ place: String, _ reason: String, _ repair: String = "") -> [String: Any] {
        ["agent": agent, "path": path(place), "reason": reason, "repair": repair]
    }
    private func decode<T: Decodable>(_ json: [String: Any]) throws -> T {
        try JSONDecoder().decode(T.self, from: JSONSerialization.data(withJSONObject: json))
    }
}
