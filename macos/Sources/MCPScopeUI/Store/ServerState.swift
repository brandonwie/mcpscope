import MCPScopeCore

/// What stands beside the switch of a server when the switch alone would mislead.
public struct ServerState: Hashable, Sendable {
    public let word: String
    public let glyph: StateGlyph?

    init(_ word: String, _ glyph: StateGlyph? = nil) {
        self.word = word
        self.glyph = glyph
    }
}

extension AppStore {
    /// The state of a server in one repo. Nil while there is nothing to say: the server works, or it is off.
    public func state(of server: RepoServerRow, in repo: RepoRow) -> ServerState? {
        if server.signIn == .byAgent { return ServerState("Signs in inside each agent") }
        let isLate = waitsForNewSession(server.name, in: repo.slug)
        guard server.enabled else { return isLate ? ServerState("Off from the next session") : nil }
        if let state = trouble(with: server) { return state }
        // No agent gets a live server without the gateway.
        if server.isGateway, !repo.isGatewayEnabled { return ServerState("Not working", .problem) }
        return isLate ? ServerState("From the next session") : nil
    }

    /// The state of a server for all repos. Nil while nothing is wrong with it. When no agent misses the server, its
    /// trouble is no alarm, so the word stands alone.
    public func state(of server: CatalogServerRow) -> ServerState? {
        let state = trouble(with: server)
        return state?.glyph == .problem && use(of: server.name).active.isEmpty ? state.map { ServerState($0.word) } : state
    }

    /// Whether the server has a switch at all. Agents sign in to some servers on their own, and then
    /// MCPScope cannot turn the server on or off.
    public func hasSwitch(_ server: some ServerFacts, in repo: RepoRow) -> Bool {
        !repo.isReadOnly && server.signIn != .byAgent
    }

    private func trouble(with server: some ServerFacts) -> ServerState? {
        if isSigningIn(to: server.name) { return ServerState("Waiting for the browser…", .working) }
        if server.isPaused { return ServerState("Paused", .paused) }
        switch server.signIn {
        case .required: return ServerState("Signed out", .problem)
        case .secretMissing: return ServerState("Key missing", .problem)
        default: break
        }
        let fails = attention.contains { $0.server == server.name && $0.severity != .info }
        return fails ? ServerState("Not working", .problem) : nil
    }
}
