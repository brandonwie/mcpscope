import MCPScopeCore

/// A finished connection test in words for people.
public struct TestSummary: Equatable, Sendable {
    public let works: Bool
    /// One sentence, or one for each thing that is wrong.
    public let text: String
    /// The words of the test itself, for Copy.
    public let source: String

    public init(_ report: VerifyReport) {
        works = report.ok
        source = report.failures.joined(separator: "\n")
        guard !report.ok else {
            let tools = report.liveProbe.map { "\($0.upstreamToolCount) \($0.upstreamToolCount == 1 ? "tool" : "tools") in \($0.latencyMS) ms" }
            text = [tools.map { "Works: \($0)." } ?? "Works.", report.killTest?.passed == true ? "The pause works too." : nil]
                .compactMap { $0 }.joined(separator: " ")
            return
        }
        var sentences: [String] = []
        for failure in report.failures.map({ TestSummary.sentence(for: $0, about: report.server) }) where !sentences.contains(failure) {
            sentences.append(failure)
        }
        text = sentences.isEmpty ? "The test failed." : sentences.joined(separator: "\n")
    }

    /// The test speaks to people who know how MCPScope works inside. An unknown text stays as it is.
    static func sentence(for failure: String, about server: String) -> String {
        func has(_ text: String) -> Bool { failure.contains(text) }
        if let agent = failure.firstMatch(of: #/^(\S+) config check failed:/#) {
            return "The \(Agent.name(of: String(agent.1))) settings here do not point to MCPScope. Rewrite the config files."
        }
        if has("failed to re-enable") { return "\(server) is still paused after the test. Resume it." }
        if has("daemon unreachable") { return "The service is not running." }
        if has("is not registered in daemon") { return "The service does not know \(server) yet. Restart the service." }
        if has("is currently disabled") { return "\(server) is paused everywhere." }
        if has("requires sign-in") { return "\(server) needs a sign-in." }
        if has("is missing a vaulted header secret") { return "\(server) needs a key." }
        if has("returned 0 upstream tools") { return "\(server) offers no tools here." }
        if has("mcpscope_list does not include") { return "The gateway does not offer \(server) here." }
        if has("missing X-MCPScope-Instance") || has("unexpected MCP serverInfo.name") {
            return "Another program answers at the address of MCPScope."
        }
        if has("wrong repo or") || has("targets wrong repo") {
            return "A config file here points to another repository. Rewrite the config files."
        }
        if has("still points directly to") || failure.hasPrefix("Global ") { return "\(server) is also set up outside MCPScope." }
        let probe = "loopback MCP probe failed:"
        if failure.hasPrefix(probe) {
            return "\(server) did not answer: \(failure.dropFirst(probe.count).trimmingPrefix(while: \.isWhitespace))"
        }
        return failure
    }
}
