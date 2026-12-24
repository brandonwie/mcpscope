import MCPScopeCore

extension Answer.Line {
    /// The ID of the line about failed tests.
    static let failedTests = "tests"
}

extension AppStore {
    /// What the page of a repository knows beyond the `attention` of the status. Without these lines it would say that
    /// everything works, and the rows below would say something else.
    func findings(in scope: Answer.Scope, besides known: [AttentionItem]) -> [Answer.Line] {
        guard case let .repo(slug) = scope, let repo = repo(slug), !repo.isReadOnly, !repo.isMissing else { return [] }
        let named = known.filter { $0.severity != .info }.compactMap(\.server)
        let on = repo.servers.filter { $0.enabled && !named.contains($0.name) }
        // Nothing but the gateway brings a live server to the agents.
        let lost = repo.isGatewayEnabled ? [] : on.filter(\.isGateway).map(\.name)
        let failed = on.map(\.name).filter { !lost.contains($0) && testResult(of: $0, in: slug)?.problems.isEmpty == false }
        var lines: [Answer.Line] = []
        if !lost.isEmpty {
            lines.append(.init(
                id: "gateway", glyph: .problem,
                title: lost.count == 1 ? "No agent gets \(lost[0]) here" : "No agent gets the \(lost.count) live servers here",
                detail: "The settings file of MCPScope turns the gateway off for \(slug). Choose In New Sessions for "
                    + (lost.count == 1 ? "it." : "them.")
            ))
        }
        if !failed.isEmpty {
            lines.append(.init(
                id: Answer.Line.failedTests, glyph: .problem,
                title: failed.count == 1 ? "The connection test of \(failed[0]) failed" : "\(failed.count) connection tests failed",
                detail: "The list below says why."
            ))
        }
        return lines
    }
}
