import MCPScopeCore

/// An agent, and whether it gets the servers of a repository.
public struct AgentChoice: Equatable, Identifiable, Sendable {
    /// The ID that `RepoRow.vendors` uses.
    public let id: String
    public let isOn: Bool
    /// False for the last agent. Without any agent the repository would not be connected.
    public let canChange: Bool

    public var name: String { Agent.name(of: id) }
    /// What MCPScope writes for this agent, seen from the folder of the repository.
    public var file: String? {
        switch id {
        case "claude": return ".mcp.json"
        case "codex": return ".codex/config.toml"
        case "agy": return ".agents/plugins/mcpscope-repo"
        case "opencode": return ".opencode/opencode.json"
        default: return nil
        }
    }

    /// For the tooltip of its check box.
    public func explanation(in repo: String) -> String {
        guard canChange else { return "One agent stays on. To take MCPScope out of \(repo), disconnect it." }
        guard let file else { return "MCPScope writes the config files of \(name)." }
        return "MCPScope writes \(file) for \(name)."
            + (id == "claude" ? " When Git tracks that file, it writes your own ~/.claude.json instead." : "")
    }
}

extension RepoRow {
    /// The agents in the order in which people see them everywhere. One that only a newer version of
    /// MCPScope knows stands at the end.
    public var agentChoices: [AgentChoice] {
        (Agent.connectable + vendors.filter { !Agent.connectable.contains($0) }).map { id in
            AgentChoice(id: id, isOn: vendors.contains(id), canChange: vendors != [id])
        }
    }

    /// Which file belongs to which agent.
    public var agentFiles: String {
        let files = agentChoices.compactMap { agent in agent.file.map { "\($0) for \(agent.name)" } }
        return "MCPScope writes \(files.formatted(.list(type: .and))). Git ignores these files."
    }

    /// The agents of the repository after one of them has changed.
    public func agents(turning id: String, on: Bool) -> [String] {
        agentChoices.filter { $0.id == id ? on : $0.isOn }.map(\.id)
    }
}
