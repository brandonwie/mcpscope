import Foundation
import MCPScopeCore

/// When a change to a server reaches the agents in a repository.
public struct ServerMode: Equatable, Sendable {
    public let current: Exposure
    /// Without a choice the server stays as it is.
    public let canChoose: Bool
    /// What the mode means, and why there is no choice.
    public let explanation: String
}

extension Exposure {
    public var title: String { self == .gateway ? "Live" : "In New Sessions" }
}

extension ServerFacts {
    /// For a local server, Live means that MCPScope runs its command. Until the user has allowed that, the
    /// choice opens a question.
    public var asksBeforeLive: Bool { !isRemote && allowDaemonStdio != true }

    /// The title of the choice in a menu that adds the server.
    func choice(_ mode: Exposure) -> String {
        mode == .gateway && asksBeforeLive ? "Live…" : mode.title
    }
}

extension RepoServerRow {
    /// The title of the choice in the menu of this server.
    public func title(of mode: Exposure) -> String {
        guard mode == .gateway, !isGateway else { return mode.title }
        return enabled ? choice(mode) : "Turn On \(choice(mode))"
    }
}

extension RepoRow {
    /// When the agents here notice a switch. The command says the same after `mcpscope on` and `mcpscope off`: Codex asks
    /// for the tools of a server only at the start of a chat.
    public var whenAgentsNotice: String {
        let next = vendors == ["codex"] ? "in the next chat" : "with the next message" + (vendors.contains("codex") ? ", in Codex in the next chat" : "")
        let off = servers.contains(where: \.runsDirectly)
            ? "Turning off a command that agents run directly affects new chats. End running chats to stop it there. "
            : "A server that you turn off stops working at once, also in running chats. "
        return off
            + "One that you turn on is there \(next), unless its row says otherwise."
    }
}

extension AppStore {
    /// Nil for a server without a switch, because no change to it reaches an agent.
    public func mode(of server: RepoServerRow, in repo: RepoRow) -> ServerMode? {
        guard hasSwitch(server, in: repo) else { return nil }
        let canChoose = canRunLive(server.name, in: repo.slug)
        guard !server.isGateway else {
            return ServerMode(
                current: .gateway, canChoose: canChoose,
                explanation: repo.isGatewayEnabled ? "Agents reach it through the gateway at once, also in running chats."
                    : "No agent gets \(server.name) here, because the settings file of MCPScope turns the gateway off for \(repo.slug). "
                        + "In New Sessions works."
            )
        }
        let closed = repo.agents(without: server).map(Agent.name(of:))
        let isClosed = closed.isEmpty ? "" : " The settings file of MCPScope closes it for \(closed.inWords)."
        let whyNot = repo.isGatewayEnabled ? "Live serves every agent of the repository"
            : "the settings file of MCPScope turns the gateway off for \(repo.slug)"
        return ServerMode(
            current: .native, canChoose: canChoose,
            explanation: "Agents load this server when they start a session." + isClosed
                + (canChoose ? "" : " Live is not possible, because \(whyNot).")
        )
    }

    /// Live also turns the server on: who chooses it wants to use the server now.
    public func setMode(_ mode: Exposure, of server: RepoServerRow, in repo: RepoRow) {
        setServer(server.name, in: repo.slug, on: mode == .gateway || server.enabled, exposure: mode)
    }

    /// Include eligible catalog entries as off switches. Only a click adds one to the repository.
    /// Keep the same order across a switch, an external change or Undo.
    package func serverRows(in repo: RepoRow) -> [RepoServerRow] {
        let available = addableServers(for: repo).map { RepoServerRow($0, enabled: false, exposure: nil) }
        return (repo.servers + available).sorted { $0.name.localizedStandardCompare($1.name) == .orderedAscending }
    }

    /// The other servers the repository can use. Those that sign in inside each agent are not in
    /// it, and neither are those that no agent here may use, because a switch would do nothing.
    public func addableServers(for repo: RepoRow) -> [CatalogServerRow] {
        availableServers(for: repo.slug).filter { hasSwitch($0, in: repo) && repo.agents(without: $0).count < repo.vendors.count }
    }
}
