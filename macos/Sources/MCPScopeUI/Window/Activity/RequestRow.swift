import Foundation
import MCPScopeCore

/// One request of an agent in words for people.
///
/// Each new request builds the whole list again, but the table shows only some of its rows. So the words are made when
/// somebody reads them.
public struct RequestRow: Identifiable, Equatable, Sendable {
    public var id: String { event.id }
    public let event: ActivityEvent
    /// The name of the server in the catalog. The service also reports work that belongs to no server.
    public let server: String
    public let repo: String?

    /// - Parameter names: The names of the servers in the catalog by their broker ID, which an event has.
    public init(_ event: ActivityEvent, names: [String: String]) {
        self.event = event
        let gateway = "gateway:"
        if event.server.hasPrefix(gateway) {
            (server, repo) = ("Gateway", event.repo ?? String(event.server.dropFirst(gateway.count)))
        } else if event.method == "worktree/sync" {
            // Older services put the repository into the place of the server.
            (server, repo) = ("MCPScope", event.repo ?? event.server)
        } else {
            (server, repo) = (names[event.server] ?? event.server, event.repo)
        }
    }

    public var request: String { RequestRow.words(for: event) }

    /// How it ended, in a few words. Nil when the server simply answered.
    public var result: String? { RequestRow.ending(of: event).words }

    public var glyph: StateGlyph? { RequestRow.ending(of: event).glyph }

    /// How long the server took. Nil when the request never reached it.
    public var duration: String? { event.blocked == nil ? RequestRow.duration(event.latencyMS) : nil }

    /// True when the agent did not get what it asked for. That includes a request that a pause has stopped: it is no
    /// fault, but it is what somebody looks for who wonders why an agent cannot use a server.
    public var isProblem: Bool { event.failed || event.blocked != nil }

    /// - Parameter search: Each of its words must be in one of the columns or in the error.
    public func matches(_ search: String) -> Bool {
        let words = search.split(whereSeparator: \.isWhitespace)
        guard !words.isEmpty else { return true }
        let columns = [server, request, event.method, repo, result, event.error].compactMap { $0 }
        return words.allSatisfy { word in columns.contains { $0.localizedStandardContains(word) } }
    }
}

// MARK: - Words

extension RequestRow {
    private static func words(for event: ActivityEvent) -> String {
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

    private static func ending(of event: ActivityEvent) -> (words: String?, glyph: StateGlyph?) {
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

    /// The reason in a few words. The whole text stands below the table.
    private static func shortError(_ event: ActivityEvent) -> String {
        let error = (event.error ?? "").split(whereSeparator: \.isWhitespace).joined(separator: " ")
        func has(_ pattern: some RegexComponent) -> Bool { error.firstMatch(of: pattern) != nil }
        if has(#/context canceled$/#) { return "Cancelled by the agent" }
        if has(#/disabled or revoked while calling/#) { return "Turned off meanwhile" }
        // An older service gives no reason code for a request that it stops itself, only these words.
        if has(#/is currently disabled/#) { return "Blocked: off or paused" }
        if has(#/is routed through the Plane B gateway/#) { return "Blocked: live through the gateway" }
        if has(#/sign-in required|requires sign-in|rejected OAuth token/#) { return "Signed out" }
        if has(#/missing (a )?vaulted header/#) { return "Key missing" }
        if has(#/rejected vaulted header/#) { return "Key not accepted" }
        if has(#/deadline exceeded|timed? ?out/#.ignoresCase()) { return "No answer in time" }
        if has(#/no such host|connection re(fused|set)|no route to host|network is (unreachable|down)|EOF$/#) { return "Not reachable" }
        if let code = error.firstMatch(of: #/HTTP ([1-5]\d\d)/#)?.1 ?? (error.isEmpty ? Substring("\(event.statusCode)") : nil) {
            switch code {
            case "401", "403": return "Not allowed (HTTP \(code))"
            case "429": return "Too many requests (HTTP 429)"
            case "504": return "No answer in time (HTTP 504)"
            default: return "Failed (HTTP \(code))"
            }
        }
        return error.hasPrefix("MCPScope: ") ? String(error.dropFirst("MCPScope: ".count)) : error
    }

    static func duration(_ milliseconds: Int64) -> String {
        switch milliseconds {
        case ..<1: return "< 1 ms"
        case ..<1000: return "\(milliseconds) ms"
        case ..<60_000: return (Double(milliseconds) / 1000).formatted(.number.precision(.fractionLength(1))) + " s"
        default: return "\(milliseconds / 60_000) min \(milliseconds % 60_000 / 1000) s"
        }
    }

    /// The time alone, or with the day when it was not today.
    public static func time(_ date: Date, seconds: Bool = true, calendar: Calendar = .current) -> String {
        let time = date.formatted(date: .omitted, time: seconds ? .standard : .shortened)
        return calendar.isDateInToday(date) ? time : date.formatted(.dateTime.day().month(.abbreviated)) + ", " + time
    }

    /// Everything about the request, for the clipboard.
    public var report: String {
        var lines = ["Time: \(event.time.formatted(.iso8601))", "Server: \(server)", "Request: \([event.method, event.tool].compactMap { $0 }.joined(separator: " "))"]
        if let repo { lines.append("Repository: \(repo)") }
        lines.append("Result: \(result ?? "Answered")")
        if let duration { lines.append("Duration: \(duration)") }
        if let error = event.error, !error.isEmpty { lines.append("Error: \(error)") }
        return lines.joined(separator: "\n")
    }
}

extension AppStore {
    /// The names of the servers by the ID that a request has.
    var namesByBrokerID: [String: String] {
        Dictionary(servers.map { ($0.brokerKey, $0.name) }) { first, _ in first }
    }
}
