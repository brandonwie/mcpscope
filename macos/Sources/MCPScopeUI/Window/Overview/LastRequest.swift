import Foundation
import MCPScopeCore

/// One request of an agent in words, for the short list of the Overview.
public struct LastRequest: Identifiable, Equatable, Sendable {
    public let id: String
    public let time: Date
    /// The name of the server in the catalog. The service also reports work that belongs to no server.
    public let server: String
    public let request: String
    public let repo: String?
    /// How it ended, in a few words. Nil when the server simply answered.
    public let result: String?
    public let glyph: StateGlyph?
    /// How long the server took. Nil when the request never reached it.
    public let duration: String?
    /// The whole text of the error, for a person who wants to know more.
    public let error: String?

    /// - Parameter names: The names of the servers by the broker ID that an event has.
    public init(_ event: ActivityEvent, names: [String: String]) {
        (id, time) = (event.id, event.time)
        let gateway = "gateway:"
        if event.server.hasPrefix(gateway) {
            (server, repo) = ("Gateway", event.repo ?? String(event.server.dropFirst(gateway.count)))
        } else if event.method == "worktree/sync" {
            // This is no request of an agent. The service names the repository in the place of the server.
            (server, repo) = ("MCPScope", event.repo ?? event.server)
        } else {
            (server, repo) = (names[event.server] ?? event.server, event.repo)
        }
        request = LastRequest.words(for: event)
        let refusal = LastRequest.refusal(of: event)
        (result, glyph) = refusal ?? LastRequest.ending(of: event, server: server)
        duration = refusal == nil ? LastRequest.duration(event.latencyMS) : nil
        error = LastRequest.wholeError(of: event)
    }

    /// The time, with the day when it was not today.
    public var when: String {
        Calendar.current.isDateInToday(time) ? time.formatted(date: .omitted, time: .standard) : DayWords.short(time)
    }

    /// The row as one sentence for VoiceOver.
    public var sentence: String {
        let place = repo.map { " in \($0)" } ?? ""
        return ["\(when): \(server), \(request)\(place)", result ?? "Answered", duration].compactMap { $0 }.joined(separator: ", ")
    }
}

extension LastRequest {
    private static func words(for event: ActivityEvent) -> String {
        if let tool = event.tool, !tool.isEmpty, event.method != "worktree/sync" { return tool }
        switch event.method {
        case "initialize": return "Start of a session"
        case "tools/list": return "List of tools"
        case "tools/call", "gateway/mcpscope_call_tool": return "Tool call"
        case "resources/list": return "List of resources"
        case "resources/templates/list": return "List of resource templates"
        case "resources/read": return "Resource"
        case "prompts/list": return "List of prompts"
        case "prompts/get": return "Prompt"
        case "gateway/mcpscope_list": return "List of live servers"
        case "gateway/mcpscope_search_tools": return "Search for tools"
        case "worktree/sync": return "Update of worktree files"
        default: return event.method
        }
    }

    private static func ending(of event: ActivityEvent, server: String) -> (String?, StateGlyph?) {
        if event.failed { return (shortError(of: event, server: server), .problem) }
        if event.isCacheHit { return ("From cache", nil) }
        return (event.cacheStatus == "COALESCED" ? "Shared answer" : nil, nil)
    }

    /// Why MCPScope has answered in the place of the server. Nil when the request went through.
    private static func refusal(of event: ActivityEvent) -> (String?, StateGlyph?)? {
        let error = event.error ?? ""
        guard event.blocked != nil || error.hasPrefix("MCPScope: ") else { return nil }
        // An agent also asks the own entry of a server that is live, and gets its tools through the gateway. This is
        // no failure, and the server is not off either.
        if error.contains("through the gateway") || error.contains("Plane B gateway") { return ("Live through the gateway", nil) }
        switch event.blocked {
        case nil: break
        case "paused": return ("Blocked: paused", .paused)
        case "off": return ("Blocked: off", nil)
        case "signed_out": return ("Blocked: signed out", .problem)
        case "key_missing": return ("Blocked: key missing", .problem)
        default: return ("Blocked", .problem)
        }
        // An older service has no field for it. It has only these texts.
        guard error.hasPrefix("MCPScope: server") else { return nil }
        if error.contains("is currently disabled") { return ("Blocked: off or paused", nil) }
        if error.contains("requires sign-in") { return ("Blocked: signed out", .problem) }
        if error.contains("is missing a vaulted header") { return ("Blocked: key missing", .problem) }
        return error.contains("disabled or revoked while calling") ? ("Turned off meanwhile", nil) : nil
    }

    /// The words for a person, and below them the text of the error. MCPScope's own texts have the words already.
    private static func wholeError(of event: ActivityEvent) -> String? {
        guard let error = event.error, !error.isEmpty else { return nil }
        guard let reason = event.reason, !error.contains(reason) else { return error }
        return "\(reason)\n\(error)"
    }

    /// The words for a person, without the name of the server, which stands in the same row. Nil when they only quote
    /// the error.
    private static func reason(of event: ActivityEvent, server: String) -> String? {
        guard let reason = event.reason, !reason.hasPrefix("The request to ") else { return nil }
        let words = reason.hasPrefix(server + " ") ? String(reason.dropFirst(server.count + 1))
            : reason.replacingOccurrences(of: " of \(server)", with: "")
        return words.prefix(1).uppercased() + words.dropFirst()
    }

    private static func shortError(of event: ActivityEvent, server: String) -> String {
        let error = (event.error ?? "").split(whereSeparator: \.isWhitespace).joined(separator: " ")
        func has(_ pattern: some RegexComponent) -> Bool { error.firstMatch(of: pattern) != nil }
        // The server has written the rest of this text, so a word such as "timeout" says nothing about the connection.
        if error.hasPrefix("upstream RPC error") { return reason(of: event, server: server) ?? error }
        if has(#/context canceled$/#) { return "Cancelled by the agent" }
        if has(#/sign-in required|requires sign-in|rejected OAuth token/#) { return "Signed out" }
        if has(#/missing (a )?vaulted header/#) { return "Key missing" }
        if has(#/rejected vaulted header/#) { return "Key not accepted" }
        if has(#/deadline exceeded|timed? ?out/#.ignoresCase()) { return "No answer in time" }
        if has(#/no such host|connection re(fused|set)|no route to host|network is (unreachable|down)|EOF$/#) { return "Not reachable" }
        guard error.isEmpty || has(#/HTTP [1-5]\d\d/#) else { return reason(of: event, server: server) ?? error }
        let code = error.firstMatch(of: #/HTTP ([1-5]\d\d)/#).map { String($0.1) } ?? String(event.statusCode)
        switch code {
        case "401", "403": return "Not allowed (HTTP \(code))"
        case "429": return "Too many requests (HTTP 429)"
        case "504": return "No answer in time (HTTP 504)"
        default: return "Failed (HTTP \(code))"
        }
    }

    static func duration(_ milliseconds: Int64) -> String {
        switch milliseconds {
        case ..<1: return "< 1 ms"
        case ..<1000: return "\(milliseconds) ms"
        case ..<60_000: return (Double(milliseconds) / 1000).formatted(.number.precision(.fractionLength(1))) + " s"
        default: return "\(milliseconds / 60_000) min \(milliseconds % 60_000 / 1000) s"
        }
    }
}
