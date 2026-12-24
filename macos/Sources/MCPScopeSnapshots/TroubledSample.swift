import Foundation
import MCPScopeCore

/// `Sample` with the trouble that few people have: github misses its key, figma fails with a long error, `docs-site` is
/// read only, and the folder of `mobile-app` is gone. It changes the answers of `Sample` and does not repeat them.
@MainActor
final class TroubledSample: PartialBackend {
    /// The one repository that is left, when a picture is about a small setup.
    var onlyRepo: String?
    /// Nobody can read the settings, so every list is empty.
    var hasDamagedSettings = false
    private let sample = Sample(.fine)
    private var requests: [ActivityEvent] = []

    static let longError = "initialize upstream figma: Post \"https://mcp.figma.com/mcp\": the server answered with HTTP 502 Bad Gateway and "
        + "the body {\"error\":{\"code\":-32603,\"message\":\"The design service is not available in this region at the moment. Please try "
        + "again in some minutes, or ask the administrator of your organization.\"}} (attempt 4 of 4)"

    func status() async throws -> StatusSnapshot {
        try change(await sample.status()) { json in
            if hasDamagedSettings {
                (json["catalog"], json["repos"]) = ([], [])
                json["attention"] = [["code": "settings_damaged", "severity": "critical", "title": "The settings file is damaged",
                                      "detail": "manifest.json, line 12: a comma is missing after \"linear\".", "action": "", "command": "mcpscope doctor"]]
                return
            }
            json["catalog"] = Self.rows(json["catalog"]).map(trouble)
            json["repos"] = Self.rows(json["repos"]).filter { onlyRepo == nil || $0["slug"] as? String == onlyRepo }.map { repo in
                var repo = repo
                repo["servers"] = Self.rows(repo["servers"]).map(trouble)
                if repo["slug"] as? String == "docs-site" { (repo["track_only"], repo["vendors"]) = (true, []) }
                if repo["slug"] as? String == "mobile-app" { repo["path_exists"] = false }
                return repo
            }
            if let onlyRepo {
                json["catalog"] = Self.rows(json["catalog"]).map { $0.merging(["used_by": ($0["used_by"] as? [String] ?? []).filter { $0 == onlyRepo }]) { $1 } }
            } else {
                json["attention"] = [
                    ["code": "server_error", "severity": "warning", "title": "The last request to figma failed", "server": "figma",
                     "detail": "It answered with HTTP 502, so agents in web-app may not be able to use it.", "action": "", "command": "mcpscope verify web-app figma"],
                    ["code": "header_missing", "severity": "warning", "title": "github needs its API key", "server": "github",
                     "detail": "Agents in api-server cannot use it until you save a value for Authorization.", "action": "set_header",
                     "command": "mcpscope vault set-header github Authorization --value-stdin"],
                    ["code": "repo_missing", "severity": "warning", "title": "The folder of mobile-app is missing", "repo": "mobile-app",
                     "detail": "~/dev/mobile-app was moved or deleted, so MCPScope cannot update it.", "action": "remove_repo",
                     "command": "mcpscope remove-repo mobile-app"],
                ]
            }
        }
    }

    private func trouble(with server: [String: Any]) -> [String: Any] {
        guard onlyRepo == nil else { return server }
        switch server["name"] as? String {
        case "github": return server.merging(["oauth_status": "header_missing", "tool_count": 0]) { $1 }
        case "figma": return server.merging(["last_error": Self.longError]) { $1 }
        default: return server
        }
    }

    /// Every further call has five requests more.
    func activity() async throws -> [ActivityEvent] {
        if hasDamagedSettings { return [] }
        if requests.isEmpty { requests = try await sample.activity() }
        requests += try (1 ... 5).map { index in
            let fails = index == 4
            return try decode([
                "timestamp": ISO8601DateFormatter().string(from: .now), "server": fails ? "figma" : "notion", "repo": "web-app", "method": "tools/call",
                "tool": fails ? "get_screenshot" : "notion-search", "cache_status": "MISS", "status_code": fails ? 502 : 200,
                "latency_ms": 340 + index, "error": fails ? Self.longError : "",
            ] as [String: Any])
        }
        return requests
    }

    func verify(repo: String, server: String, killTest: Bool) async throws -> VerifyReport {
        let works = repo == "web-app"
        let pause: [String: Any] = ["attempted": true, "passed": true, "tools_before_kill": 19, "tools_while_killed": 0, "tools_after_restore": 19,
                                    "restored_enabled": true, "detail": ""]
        return try decode([
            "ok": works, "verdict": works ? "proxied" : "failed", "repo_slug": repo, "server": server, "expected_endpoint": "", "warnings": [],
            "live_probe": ["endpoint": "", "http_status": 200, "upstream_tool_count": works ? 19 : 0, "latency_ms": 212] as [String: Any],
            "kill_test": killTest ? pause : NSNull(),
            "failures": works ? [] : ["claude config check failed: entry not found", "server \"\(server)\" requires sign-in (status=sign_in_required)"],
        ] as [String: Any])
    }

    private static func rows(_ value: Any?) -> [[String: Any]] { value as? [[String: Any]] ?? [] }

    private func decode<T: Decodable>(_ json: Any) throws -> T {
        try JSONDecoder().decode(T.self, from: JSONSerialization.data(withJSONObject: json))
    }

    private func change<T: Codable>(_ value: T, _ edit: (inout [String: Any]) -> Void) throws -> T {
        var json = try JSONSerialization.jsonObject(with: JSONEncoder().encode(value)) as? [String: Any] ?? [:]
        edit(&json)
        return try decode(json)
    }
}
