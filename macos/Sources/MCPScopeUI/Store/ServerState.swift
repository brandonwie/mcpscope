import MCPScopeCore

/// What stands beside the switch of a server when the switch alone would mislead.
public struct ServerState: Hashable, Sendable {
    public let word: String
    /// The same for a row or a column without much room.
    public let shortWord: String
    public let glyph: StateGlyph?

    package init(_ word: String, short: String? = nil, _ glyph: StateGlyph? = nil) {
        (self.word, shortWord, self.glyph) = (word, short ?? word, glyph)
    }

    /// Agents sign in to some servers on their own, and MCPScope has no switch for them.
    static let ownSignIn = ServerState("Signs in inside each agent", short: "Own sign-in")
}

extension AppStore {
    /// The state of a server in one repo. Nil while there is nothing to say: the server works, or it is off.
    public func state(of server: RepoServerRow, in repo: RepoRow) -> ServerState? {
        if server.signIn == .byAgent { return .ownSignIn }
        if isCoveredByGlobal(server, in: repo) {
            return trouble(with: server)
        }
        let isLate = waitsForNewSession(server.name, in: repo.slug)
        guard server.enabled else {
            if !stillStartedFiles(of: server.name, in: repo.slug).isEmpty {
                return ServerState("Still started", short: "Still starts", .problem)
            }
            return isLate ? ServerState("Off from the next session", short: "Off next session") : nil
        }
        if let state = trouble(with: server) { return state }
        if repo.isCutOff(server) { return ServerState("Not working", .problem) }
        return isLate ? ServerState("From the next session", short: "Next session") : nil
    }

    /// The state of a server for all repos. Nil while nothing is wrong with it. When no agent misses the server, its
    /// trouble is no alarm, so the word stands alone.
    public func state(of server: CatalogServerRow) -> ServerState? {
        if server.isPaused && server.effectiveStdioMode == "direct" { return ServerState("Paused for Live sessions", short: "Live paused", .paused) }
        let use = use(of: server.name)
        if let state = trouble(with: server) {
            return state.glyph == .problem && !server.isGlobal && use.active.isEmpty && use.cutOff.isEmpty
                ? ServerState(state.word, short: state.shortWord) : state
        }
        if !use.cutOff.isEmpty { return ServerState("Not working", .problem) }
        if !stillStartedFiles(of: server.name).isEmpty { return ServerState("Still started", short: "Still starts", .problem) }
        return nil
    }

    /// Whether the server has a switch at all. Agents sign in to some servers on their own, and servers
    /// covered globally are managed in Global rather than toggled per repository.
    public func hasSwitch(_ server: some ServerFacts, in repo: RepoRow) -> Bool {
        guard repo.hasSwitches, server.signIn != .byAgent else { return false }
        if let row = server as? RepoServerRow, isCoveredByGlobal(row, in: repo) { return false }
        if let catalog = server as? CatalogServerRow, globalOwner(ofCatalogServer: catalog.name, in: repo) != nil { return false }
        return true
    }

    func trouble(with server: some ServerFacts) -> ServerState? {
        if isSigningIn(to: server.name) { return ServerState("Waiting for the browser…", short: "Signing in…", .working) }
        if server.isPaused { return ServerState("Paused", .paused) }
        switch server.signIn {
        case .required: return ServerState("Signed out", .problem)
        case .secretMissing: return ServerState("Key missing", .problem)
        default: break
        }
        let problem = attention.first { $0.isTrouble(of: server.name) }
        if server.isUnknownToService && snapshot?.brokerReachable == true || problem?.isAboutUnknownServer == true {
            return isServiceNew ? ServerState("Starting…") : ServerState("Not loaded", .problem)
        }
        return problem.map { _ in ServerState("Not working", .problem) }
    }
}

extension RepoRow {
    /// A switch in a read-only repository or in a missing folder would change nothing.
    package var hasSwitches: Bool { !isReadOnly && !isMissing }
}

extension AttentionItem {
    /// The service does not know the server. Nothing else about a server needs a restart.
    var isAboutUnknownServer: Bool { server != nil && action == .restartService }
}
