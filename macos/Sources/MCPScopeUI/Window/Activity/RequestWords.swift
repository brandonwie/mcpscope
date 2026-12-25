import Foundation
import MCPScopeCore

/// The words for what the service reports about a request.
enum RequestWords {
    static func request(of event: ActivityEvent) -> String {
        if let tool = event.tool, !tool.isEmpty, event.method != "worktree/sync" { return tool }
        switch event.method {
        case "initialize": return "Start of a session"
        case "tools/list": return "List of tools"
        case "tools/call": return "Tool call"
        case "resources/list": return "List of resources"
        case "resources/templates/list": return "List of resource templates"
        case "resources/read": return "Resource"
        case "prompts/list": return "List of prompts"
        case "prompts/get": return "Prompt"
        case "gateway/mcpscope_list": return "List of live servers"
        case "gateway/mcpscope_search_tools": return "Search for tools"
        case "gateway/mcpscope_call_tool": return "Tool call"
        case "worktree/sync": return "Update of worktree files"
        default: return event.method
        }
    }

    static func ending(of event: ActivityEvent) -> (words: String?, glyph: StateGlyph?) {
        switch event.blocked {
        case nil: break
        case "paused": return ("Blocked: paused", .paused)
        case "off": return ("Blocked: off", nil)
        case "signed_out": return ("Blocked: signed out", .problem)
        case "key_missing": return ("Blocked: key missing", .problem)
        default: return ("Blocked", .problem)
        }
        if event.failed { return (shortError(event), .problem) }
        if event.isCacheHit { return ("From cache", nil) }
        return (event.cacheStatus == "COALESCED" ? "Shared answer" : nil, nil)
    }

    static func duration(_ milliseconds: Int64) -> String {
        switch milliseconds {
        case ..<1: return "< 1 ms"
        case ..<1000: return "\(milliseconds) ms"
        case ..<60_000: return (Double(milliseconds) / 1000).formatted(.number.precision(.fractionLength(1))) + " s"
        default: return "\(milliseconds / 60_000) min \(milliseconds % 60_000 / 1000) s"
        }
    }

    /// What an error contains in small letters, and the words for it. The first one that fits counts.
    private static let known: [(signs: [String], words: String)] = [
        (["disabled or revoked while calling"], "Turned off meanwhile"),
        // An older service gives no reason code for a request that it stops itself, only these words.
        (["is currently disabled"], "Blocked: off or paused"),
        (["is routed through the plane b gateway"], "Blocked: live through the gateway"),
        (["sign-in required", "requires sign-in", "rejected oauth token"], "Signed out"),
        (["missing vaulted header", "missing a vaulted header"], "Key missing"),
        (["rejected vaulted header"], "Key not accepted"),
        (["deadline exceeded", "timeout", "time out", "timedout", "timed out"], "No answer in time"),
        (["no such host", "connection refused", "connection reset", "no route to host", "network is unreachable", "network is down"], "Not reachable"),
    ]

    /// The reason in a few words. The whole text stands below the table.
    private static func shortError(_ event: ActivityEvent) -> String {
        let error = (event.error ?? "").split(whereSeparator: \.isWhitespace).joined(separator: " ")
        if error.hasSuffix("context canceled") { return "Cancelled by the agent" }
        let small = error.lowercased()
        if let match = known.first(where: { $0.signs.contains(where: small.contains) }) { return match.words }
        if error.hasSuffix("EOF") { return "Not reachable" }
        if let code = httpCode(in: error) ?? (error.isEmpty ? "\(event.statusCode)" : nil) {
            switch code {
            case "401", "403": return "Not allowed (HTTP \(code))"
            case "429": return "Too many requests (HTTP 429)"
            case "504": return "No answer in time (HTTP 504)"
            default: return "Failed (HTTP \(code))"
            }
        }
        return error.hasPrefix("MCPScope: ") ? String(error.dropFirst("MCPScope: ".count)) : error
    }

    /// The code in a text such as "the server answered HTTP 502".
    private static func httpCode(in error: String) -> String? {
        error.components(separatedBy: "HTTP ").dropFirst().lazy.map { $0.prefix(while: \.isNumber) }.first { $0.count == 3 }.map(String.init)
    }
}
