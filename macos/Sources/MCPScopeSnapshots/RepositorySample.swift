import Foundation
import MCPScopeCore

/// `Sample` with what can be special about a repository, such as config files that lead elsewhere or a missing folder.
/// It changes the answers of `Sample` and does not repeat them.
@MainActor
final class RepositorySample: PartialBackend {
    typealias Row = [String: Any]

    /// What the test of a server reports beside the usual answer. Without an entry the server works.
    var reports: [String: Row] = [:]
    /// The config files that MCPScope may not write again, by agent.
    var refusedFiles: [String] = []
    /// Those that are out of date until MCPScope writes them again.
    var oldFiles: [String] = []
    /// How often the state can be read before somebody damages the settings file.
    var readableTimes = Int.max
    private let sample: Sample
    private let edit: (inout Row) -> Void
    /// The switches that the user has moved, by repository and server.
    private var switches: [String: [String: Bool]] = [:]

    init(_ mood: Sample.Mood = .fine, _ edit: @escaping (inout Row) -> Void = { _ in }) {
        sample = Sample(mood)
        self.edit = edit
    }

    // MARK: Answers

    func status() async throws -> StatusSnapshot {
        readableTimes -= 1
        guard readableTimes >= 0 else { throw refusal("parse manifest ~/.mcpscope/manifest.json: unexpected end of JSON input") }
        var json = try JSONSerialization.jsonObject(with: JSONEncoder().encode(await sample.status())) as? Row ?? [:]
        edit(&json)
        for (repo, servers) in switches {
            for (server, isOn) in servers { Self.change(server, of: repo, in: &json, ["enabled": isOn]) }
        }
        return try decode(json)
    }

    func ensureInitialized() async throws {}
    func activity() async throws -> [ActivityEvent] { try await sample.activity() }
    func scan(rootPath: String, depth: Int) async throws -> ScanReport { try await sample.scan(rootPath: rootPath, depth: depth) }
    func audit(repoPath: String?) async throws -> AuditReport { try await sample.audit(repoPath: repoPath) }

    /// Agents see the change in new sessions.
    func toggle(repo: String, server: String, enabled: Bool, exposure: String?, approveStdio: Bool) async throws -> ToggleResult {
        switches[repo, default: [:]][server] = enabled
        return try decode(["repo": repo, "server": server, "enabled": enabled, "applies_to": "new_sessions"])
    }

    func verify(repo: String, server: String, killTest: Bool) async throws -> VerifyReport {
        let tools = try await sample.status().catalog.first { $0.name == server }?.toolCount ?? 0
        let report = reports[server] ?? [:], isOK = report["failures"] == nil
        let usual: Row = [
            "ok": isOK, "verdict": isOK ? "READY" : "FAILED", "repo_slug": repo, "server": server, "expected_endpoint": "", "failures": [String](),
            "warnings": [String](), "conflicts": [Row](),
            "live_probe": ["endpoint": "", "http_status": isOK ? 200 : 502, "upstream_tool_count": tools == 0 ? 6 : tools,
                           "latency_ms": server == "linear" ? 2310 : 88 + 31 * tools] as Row,
        ]
        return try decode(usual.merging(report) { $1 })
    }

    func render(repo: String) async throws -> ConfigFilesReport {
        oldFiles = []
        if !refusedFiles.isEmpty { throw refusal("could not write all files") }
        return try await checkConfigFiles()
    }

    func checkConfigFiles() async throws -> ConfigFilesReport {
        let files = refusedFiles.map { ($0, "refused_drift") } + oldFiles.map { ($0, "would_update") }
        return try decode(["actions": files.map { agent, status in
            ["repo": "web-app", "vendor": agent, "path": "~/dev/web-app/" + (agent == "claude" ? ".mcp.json" : ".codex/config.toml"), "status": status]
        }])
    }

    private func refusal(_ text: String) -> CLIRunnerError { .executionFailed(code: 1, stderr: text) }

    private func decode<T: Decodable>(_ json: Row) throws -> T {
        try JSONDecoder().decode(T.self, from: JSONSerialization.data(withJSONObject: json))
    }

    // MARK: Changes

    /// Changes one repository of the status.
    static func change(_ slug: String, in json: inout Row, _ more: Row) {
        json["repos"] = (json["repos"] as? [Row] ?? []).map { $0["slug"] as? String == slug ? $0.merging(more) { $1 } : $0 }
    }

    /// Changes one server of a repository.
    static func change(_ server: String, of slug: String, in json: inout Row, _ more: Row) {
        change(slug, in: &json, ["servers": servers(of: slug, in: json).map { $0["name"] as? String == server ? $0.merging(more) { $1 } : $0 }])
    }

    /// Leaves only these servers in a repository.
    static func keep(_ names: [String], of slug: String, in json: inout Row) {
        change(slug, in: &json, ["servers": servers(of: slug, in: json).filter { names.contains($0["name"] as? String ?? "") }])
    }

    private static func servers(of slug: String, in json: Row) -> [Row] {
        (json["repos"] as? [Row] ?? []).first { $0["slug"] as? String == slug }?["servers"] as? [Row] ?? []
    }

    /// Something in the config files that leads around MCPScope.
    static func conflict(_ code: String, _ agent: String, _ message: String) -> Row {
        ["severity": "warning", "code": code, "vendor": agent, "message": message]
    }

    /// The row about a folder that Codex does not trust, in the words of the command line tool.
    static func ignoredByCodex(_ slug: String, isRefusal: Bool = false) -> Row {
        ["code": "codex_not_trusted", "severity": "info", "title": "Codex does not use the servers of \(slug)", "repo": slug,
         "command": "mcpscope trust \(slug)",
         "detail": isRefusal ? "You told Codex not to trust the folder, so it ignores the settings in it."
             : "It ignores the settings of a folder that it does not trust. Codex asks for that in a terminal, and other apps do not."]
    }
}
