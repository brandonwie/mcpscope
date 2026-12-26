import Foundation
import MCPScopeCore

/// The words for what the service reports about a request.
enum RequestWords {
    /// How a request ended.
    struct Ending {
        /// Nil when the server simply answered.
        var words: String?
        var glyph: StateGlyph?
        /// MCPScope has answered in the place of the server.
        var isRefusal = false
    }

    static func request(of event: ActivityEvent) -> String {
        if let tool = event.tool, !tool.isEmpty, event.method != "worktree/sync" { return tool }
        switch event.method {
        case "initialize": return "Start of a session"
        case "tools/list": return "List of tools"
        case "tools/call", "gateway/": return "Tool call"
        case "resources/list": return "List of resources"
        case "resources/templates/list": return "List of resource templates"
        case "resources/read": return "Resource"
        case "prompts/list": return "List of prompts"
        case "prompts/get": return "Prompt"
        case "gateway/mcpscope_list": return "List of live servers"
        case "gateway/mcpscope_search_tools": return "Search for tools"
        case "gateway/mcpscope_call_tool": return "Tool call"
        case "worktree/sync": return "Update of worktree files"
        // The service has renewed a sign-in by itself, and its key store did not take it at once.
        case "sign-in/save": return "Save of a new sign-in"
        // The words of the agent. The gateway stands in the row already.
        default: return event.method.replacing(#/^gateway\//#, with: "")
        }
    }

    /// - Parameter server: The name that stands in the same row. The words need not have it again.
    static func ending(of event: ActivityEvent, server: String) -> Ending {
        if let refusal = refusal(of: event) { return refusal }
        if event.failed { return Ending(words: shortError(event, server: server), glyph: .problem) }
        if event.isCacheHit { return Ending(words: "From cache") }
        return Ending(words: event.cacheStatus == "COALESCED" ? "Shared answer" : nil)
    }

    static func duration(_ milliseconds: Int64) -> String {
        switch milliseconds {
        case ..<1: return "< 1 ms"
        case ..<1000: return "\(milliseconds) ms"
        case ..<60_000: return (Double(milliseconds) / 1000).formatted(.number.precision(.fractionLength(1))) + " s"
        default: return "\(milliseconds / 60_000) min \(milliseconds % 60_000 / 1000) s"
        }
    }

    /// Why MCPScope itself has stopped a request. Nil when the server got it, and for the few reasons without a code: those
    /// have words of their own.
    private static func refusal(of event: ActivityEvent) -> Ending? {
        if event.isForLiveServer { return Ending(words: "Live through the gateway", isRefusal: true) }
        switch event.blocked {
        case "paused": return Ending(words: "Blocked: paused", glyph: .paused, isRefusal: true)
        case "off": return Ending(words: "Blocked: off", isRefusal: true)
        case "signed_out": return Ending(words: "Blocked: signed out", glyph: .problem, isRefusal: true)
        case "key_missing": return Ending(words: "Blocked: key missing", glyph: .problem, isRefusal: true)
        case .some: return Ending(words: "Blocked", glyph: .problem, isRefusal: true)
        case nil: break
        }
        // An older service gives no code, only these texts.
        guard let error = event.error, error.hasPrefix("MCPScope: server ") else { return nil }
        if error.contains("is currently disabled") { return Ending(words: "Blocked: off or paused", isRefusal: true) }
        if error.contains("requires sign-in") { return Ending(words: "Blocked: signed out", glyph: .problem, isRefusal: true) }
        if error.contains("is missing a vaulted header") { return Ending(words: "Blocked: key missing", glyph: .problem, isRefusal: true) }
        return error.contains("disabled or revoked while calling") ? Ending(words: "Turned off meanwhile", isRefusal: true) : nil
    }

    /// What an error contains in small letters, and the words for it. The first one that fits counts.
    private static let known: [(signs: [String], words: String)] = [
        (["sign-in required", "requires sign-in", "rejected oauth token"], "Signed out"),
        (["missing vaulted header", "missing a vaulted header"], "Key missing"),
        (["rejected vaulted header"], "Key not accepted"),
        (["deadline exceeded", "timeout", "time out", "timedout", "timed out"], "No answer in time"),
        (["no such host", "connection refused", "connection reset", "no route to host", "network is unreachable", "network is down"], "Not reachable"),
    ]

    /// The reason in a few words. The whole text stands below the table.
    private static func shortError(_ event: ActivityEvent, server: String) -> String {
        let error = (event.error ?? "").split(whereSeparator: \.isWhitespace).joined(separator: " ")
        // The server or MCPScope has written such a text for people, so a word such as "timeout" in it is no sign.
        if !error.hasPrefix("upstream RPC error"), !error.hasPrefix("MCPScope: ") {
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
        }
        guard let reason = reason(of: event) else { return (error.hasPrefix("MCPScope: ") ? String(error.dropFirst("MCPScope: ".count)) : error).withCapital }
        // The names of the server and of the tool stand in the same row.
        var words = reason.hasPrefix(server + " ") ? String(reason.dropFirst(server.count + 1)) : reason.replacingOccurrences(of: " of \(server)", with: "")
        if let tool = event.tool { words = words.replacingOccurrences(of: " the tool `\(tool)`", with: "") }
        return words.withCapital.withoutBackticks
    }

    /// The words of the service for an error. Nil when they only quote it.
    static func reason(of event: ActivityEvent) -> String? {
        event.reason.flatMap { $0.hasPrefix("The request to ") ? nil : $0 }
    }

    /// The code in a text such as "the server answered HTTP 502".
    private static func httpCode(in error: String) -> String? {
        error.components(separatedBy: "HTTP ").dropFirst().lazy.map { $0.prefix(while: \.isNumber) }.first { $0.count == 3 }.map(String.init)
    }
}

extension ActivityEvent {
    /// True when the agent did not get what it asked for. That includes a request that a pause has stopped: it is no
    /// fault, but it is what somebody looks for who wonders why an agent cannot use a server.
    var isProblem: Bool {
        // The agent gets the tools of this server through the gateway, so an empty list takes nothing from it.
        if isForLiveServer, method.hasSuffix("/list") { return false }
        return failed || blocked != nil
    }

    /// An agent also asks the own entry of a server that is live, and gets its tools through the gateway. The service stops
    /// this request like one to a server that is off, but nothing is off.
    var isForLiveServer: Bool {
        guard let error, error.hasPrefix("MCPScope: ") else { return false }
        return error.contains("through the gateway") || error.contains("Plane B gateway")
    }
}
