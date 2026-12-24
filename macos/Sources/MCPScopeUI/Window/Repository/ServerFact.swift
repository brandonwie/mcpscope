import MCPScopeCore

/// What stands beside the name of a server: what the last test said, or how many tools the server has.
public struct ServerFact: Equatable, Sendable {
    public let text: String
    public let glyph: StateGlyph?
    /// Why the server has no test. Nil when nobody has asked for one.
    public let reason: String?
    /// For VoiceOver, which does not see the green check mark.
    public var spoken: String { glyph == .fine && text != "Works" ? "Works, \(text)" : text }

    init(_ text: String, _ glyph: StateGlyph? = nil, because reason: String? = nil) {
        self.text = text
        self.glyph = glyph
        self.reason = reason
    }
}

extension AppStore {
    /// Nil when there is nothing to say. A server that is off has no facts, because no agent uses it.
    public func fact(about server: RepoServerRow, in repo: RepoRow) -> ServerFact? {
        if let result = testResult(of: server.name, in: repo.slug) {
            guard result.date != nil else { return ServerFact("Testing…", .working) }
            return result.success.map { ServerFact($0, .fine) } ?? ServerFact("Test failed", .problem)
        }
        guard server.enabled else { return nil }
        // Beside the results of other servers a number of tools would look like one.
        if isTesting(repo) || testedText(of: repo) != nil { return ServerFact("Not tested", because: whyNotTested(server)) }
        // The service learns the number when it connects. Until then it is 0.
        guard let tools = self.server(server.name)?.toolCount, tools > 0 else { return nil }
        return ServerFact("\(tools) \(tools == 1 ? "tool" : "tools")")
    }
}
