import Foundation
import MCPScopeCore
import MCPScopeUI

/// Answers with the servers and the repositories that a check lists. There is one server of every kind.
@MainActor
final class Shelf: PartialBackend {
    var isRunning = true
    var attention: [[String: Any]] = [["code": "server_paused", "severity": "info", "title": "sentry is paused everywhere", "server": "sentry",
                                       "action": "resume", "command": "mcpscope resume sentry"]]
    /// Why the next test in a repository fails. A test in another repository cannot run at all.
    var failures: [String: [String]] = [:]
    var requests: [ActivityEvent] = []
    var activityFails = false
    /// The service needs as long as the check wants.
    var isSlow = false
    var calls: [String] = []
    var cachedAnswers = 3
    private var revision = 0

    var catalog = [
        remote("notion", ["broker_id": "notion-id", "tool_count": 14]), remote("linear", ["oauth_status": "sign_in_required"]),
        remote("sentry", ["oauth_status": "disabled", "killed": true]),
        remote("github", ["auth_tier": "vaulted_header", "oauth_status": "vaulted_header", "key_headers": ["Authorization"], "connected": false]),
        remote("figma", ["auth_tier": "vaulted_header", "oauth_status": "header_missing", "key_headers": ["Authorization"]]),
        remote("slack", ["auth_tier": "vendor_managed"]), remote("zapier", ["auth_tier": "byo"]), remote("vercel", ["auth_tier": "none"]),
        local("playwright"), local("postgres-local", ["allow_daemon_stdio": true]),
        local("memory", ["allow_daemon_stdio": true, "stdio_mode": "daemon_managed"]), local("files", ["stdio_mode": "direct"]),
    ]
    var repos: [[String: Any]] = [
        ["slug": "api-server", "servers": [use("notion", on: true), use("github", on: false)]],
        ["slug": "docs-site", "track_only": true, "servers": [use("notion", on: true)]],
        ["slug": "mobile-app", "path_exists": false, "servers": [use("notion", on: true)]],
        ["slug": "web-app", "servers": ["notion", "linear", "sentry", "github", "figma", "slack", "zapier", "vercel", "playwright", "memory", "files"]
            .map { use($0, on: true) } + [use("postgres-local", on: true, "gateway")]],
    ]

    static func remote(_ name: String, _ more: [String: Any] = [:]) -> [String: Any] {
        ["name": name, "transport": "http", "auth_tier": "broker", "oauth_status": "authenticated", "url": "https://mcp.\(name).example/mcp",
         "broker_alive": true, "killed": false].merging(more) { $1 }
    }
    static func local(_ name: String, _ more: [String: Any] = [:]) -> [String: Any] {
        ["name": name, "transport": "stdio", "auth_tier": "none", "stdio_mode": "shim", "command": "npx", "args": [name], "tool_count": 0,
         "broker_alive": false, "killed": false].merging(more) { $1 }
    }
    static func use(_ name: String, on: Bool, _ exposure: String = "native") -> [String: Any] { ["name": name, "enabled": on, "exposure": exposure] }

    func open() async -> AppStore {
        let store = AppStore(backend: self, preferences: AppPreferences(defaults: MemoryDefaults()))
        await store.refresh().value
        return store
    }

    func set(_ name: String, _ more: [String: Any]) {
        catalog = catalog.map { $0["name"] as? String == name ? $0.merging(more) { $1 } : $0 }
    }

    /// Adds a problem to the list, as the command line tool does it for a server that an agent misses.
    func warn(_ server: String, _ action: String) {
        attention.append(["code": "server_error", "severity": "warning", "title": "trouble", "server": server, "action": action, "command": ""])
    }

    func status() async throws -> StatusSnapshot {
        revision += 1
        func uses(_ repo: [String: Any]) -> [[String: Any]] { repo["servers"] as? [[String: Any]] ?? [] }
        func name(_ row: [String: Any]) -> String { row["name"] as? String ?? "" }
        let servers = catalog.map { server -> [String: Any] in
            var row = server
            // The command line tool leaves out a repository that MCPScope only reads.
            row["used_by"] = repos.filter { $0["track_only"] == nil && uses($0).contains { name($0) == name(server) && $0["enabled"] as? Bool == true } }.map { $0["slug"] ?? "" }
            if !isRunning, row["transport"] as? String == "http" { row["oauth_status"] = "daemon_offline" }
            return row
        }
        let rows = repos.map { repo in
            ["path": "/tmp", "vendors": ["claude"], "gateway_enabled": true].merging(repo) { $1 }.merging(["servers": uses(repo).compactMap { use in
                servers.first { name($0) == name(use) }?.merging(use) { $1 }
            }]) { $1 }
        }
        return try decode([
            "version": "0.4.0", "manifest_path": "/tmp/manifest.json", "broker_reachable": isRunning, "broker_transport": "unix",
            "broker_url": "http://127.0.0.1:1", "instance_id": "shelf", "revision": revision, "catalog": servers, "repos": rows,
            "attention": attention,
        ])
    }

    func activity() async throws -> [ActivityEvent] {
        if activityFails { throw NSError(domain: "shelf", code: 1, userInfo: [NSLocalizedDescriptionKey: "no answer in time"]) }
        return requests
    }

    func verify(repo: String, server: String, killTest: Bool) async throws -> VerifyReport {
        calls.append("verify \(repo) \(server)" + (killTest ? " pause" : ""))
        guard let failures = failures[repo] else { throw CommandUnavailable() }
        return try decode(["ok": failures.isEmpty, "verdict": "", "repo_slug": repo, "server": server, "expected_endpoint": "", "warnings": [], "failures": failures])
    }

    func render(repo: String) async throws -> ConfigFilesReport {
        calls.append("render \(repo)")
        failures[repo]?.removeAll { $0.contains("config check failed") }
        return try decode(["actions": [String]()])
    }

    func restartService() async throws -> ServiceStatus {
        calls.append("restart")
        for _ in 0..<1000 where isSlow { try? await Task.sleep(for: .milliseconds(5)) }
        return try decode(["platform": "", "label": "", "plist_path": "", "binary_path": "", "installed": true, "loaded": true, "socket_alive": true])
    }

    func logoutBroker(server: String) async throws { calls.append("logout \(server)") }

    func addServer(_ server: NewServer) async throws {
        calls.append("add \(server.name)")
        catalog.append(Self.remote(server.name))
    }

    func storeKey(server: String, header: String, key: String, replacesSignIn: Bool) async throws {
        calls.append("key \(server) \(header) \(key)" + (replacesSignIn ? " instead of a sign-in" : ""))
    }

    func removeKeys(of server: String) async throws { calls.append("no key \(server)") }
    func clearCache(server: String?) async throws -> ClearCacheResult { try decode(["cleared": cachedAnswers]) }

    private func decode<T: Decodable>(_ json: [String: Any]) throws -> T {
        try JSONDecoder().decode(T.self, from: JSONSerialization.data(withJSONObject: json))
    }
}
