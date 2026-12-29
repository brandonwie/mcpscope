import Foundation
import MCPScopeCore

/// One server with everything that the table shows and sorts by.
public struct ServerRow: Identifiable, Equatable, Sendable {
    public var id: String { name }
    public let name: String
    /// What the State column says. Nil when there is nothing to say.
    public let state: ServerState?
    /// A shorter word for a narrow column. Nil when the word of the state is short itself.
    public var shortState: String? { state.flatMap { $0.shortWord == $0.word ? nil : $0.shortWord } }
    public let type: String
    /// The web address, or the command of a local server.
    public let target: String
    /// Nil while nobody knows it: the service learns the number when it connects, and it never sees the tools of
    /// a server that each agent starts itself.
    public let toolCount: Int?
    /// The repositories where it is on, sorted by name.
    public let usedBy: [String]
    public let isGlobal: Bool
    /// MCPScope has no switch for a server with own sign-in.
    private let hasSwitch: Bool

    init(_ server: CatalogServerRow, state: ServerState?, usedBy: [String]) {
        name = server.name
        self.state = state
        type = server.isRemote ? "Remote" : "Local"
        target = server.isRemote ? server.url ?? "" : server.commandPreview
        toolCount = server.toolCount.flatMap { $0 > 0 ? $0 : nil }
        self.usedBy = usedBy
        self.isGlobal = server.isGlobal
        hasSwitch = server.signIn != .byAgent
    }

    public var needsAttention: Bool { urgency < ServerRow.calm }

    /// The order of the State column: what needs the user comes first, and what works comes last.
    public var urgency: Int {
        switch state?.glyph {
        case .critical: return 0
        case .problem: return 1
        case .working: return 2
        case .paused, .note: return ServerRow.calm
        case .fine, nil: return state == nil ? ServerRow.calm + 2 : ServerRow.calm + 1
        }
    }
    private static let calm = 3

    /// The order of the column of a repository: servers that are on come first, and those without a checkbox last.
    public subscript(rankIn repo: String) -> Int { !hasSwitch ? 2 : usedBy.contains(repo) ? 0 : 1 }
}

extension AppStore {
    /// The servers for the table, sorted by name.
    public var serverRows: [ServerRow] {
        servers.map { server in
            let state = server.signIn == .byAgent ? .ownSignIn
                : state(of: server) ?? (failedTests(of: server).isEmpty ? nil : ServerState("Test failed", .problem))
            return ServerRow(server, state: state, usedBy: use(of: server.name).all)
        }
    }

    /// The repositories that use a server, in one line. A repository that MCPScope only reads counts like the others,
    /// because the server can be off there.
    public func users(of row: ServerRow) -> String {
        if row.isGlobal { return "Global" }
        return repos.count > 1 && repos.map(\.slug).allSatisfy(row.usedBy.contains) ? "All repositories" : row.usedBy.joined(separator: ", ")
    }

    /// Where a server runs, and who starts it.
    public func kind(of server: CatalogServerRow) -> String {
        guard !server.isRemote else { return "Remote" }
        let rows = repos.compactMap { $0.servers.first { $0.name == server.name && $0.enabled } }
        let live = rows.filter(\.isGateway).count
        if server.effectiveStdioMode == "daemon_managed" || live > 0 && live == rows.count { return "Local, MCPScope starts it" }
        if live > 0 { return "Local, MCPScope starts it where it is live" }
        return server.effectiveStdioMode == "direct" ? "Local, not controlled by MCPScope" : "Local, each agent starts it"
    }

    /// Why the feed has no request to this server. The service keeps only the last requests, so nobody knows about
    /// older ones.
    public func whyNoRequests(to server: CatalogServerRow) -> String {
        let can = controls(of: server)
        guard server.isRemote || can.canTest else { return "Each agent starts this server itself, so its requests do not appear here." }
        if let obstacle = can.serviceObstacle { return obstacle }
        if let error = activity.error { return "MCPScope could not read the last requests: \(error)" }
        return activity.hasLoaded ? "None of the last requests went to it." : "Reading the last requests…"
    }
}

extension RepoRow {
    /// The row that this repository has for a server, or the one that it would get.
    func row(for server: CatalogServerRow) -> RepoServerRow {
        servers.first { $0.name == server.name } ?? RepoServerRow(server, enabled: false, exposure: nil)
    }
}
