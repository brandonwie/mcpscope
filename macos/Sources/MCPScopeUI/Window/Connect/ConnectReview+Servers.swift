import Foundation
import MCPScopeCore

// The servers and the agents of a found repo, and the options to connect it.
extension ConnectReview {
    /// The servers that go through MCPScope after this. In a connected repo only those that are new there, or that are
    /// in a file that MCPScope writes. Another file, for example one of Cursor, can name them for ever.
    public var handled: [String] {
        let servers = repo.plan?.adoptedServers.sorted() ?? []
        guard let row, !row.isReadOnly else { return servers }
        return servers.filter { name in !row.servers.contains { $0.name == name } || repo.canRedirect(name) }
    }

    public struct KeptServer: Equatable, Identifiable, Sendable {
        /// Two files can have a server of this name, each with a problem of its own.
        public var id: [String] { [name, reason] }
        public let name: String
        public let reason: String
    }

    /// The servers that stay as they are, and why.
    public var kept: [KeptServer] {
        guard let plan = repo.plan else { return [] }
        let names = repo.files.flatMap(\.servers).map(\.name)
        let here = Set((plan.preservedDirect ?? []) + (plan.skippedSecretServers ?? [])).sorted().map { entry in
            // The reason can stand behind the name.
            guard !names.contains(entry), entry.hasSuffix(")"), let start = entry.range(of: " (", options: .backwards) else {
                return KeptServer(name: entry, reason: reason(toKeep: entry))
            }
            let reason = entry[start.upperBound...].dropLast()
            return KeptServer(name: String(entry[..<start.lowerBound]),
                              reason: reason == "catalog URL mismatch" ? "MCPScope knows this name with another address." : "\(reason).")
        }
        let known = names + here.map(\.name) + plan.adoptedServers + (row?.servers.map(\.name) ?? [])
        return (here + onlyInWorktrees.filter { !known.contains($0.name) }).sorted { $0.name < $1.name }
    }

    /// The servers in the files of worktrees. MCPScope writes its own entries beside them.
    private var onlyInWorktrees: [KeptServer] {
        var places: [String: Set<String>] = [:]
        for source in repo.audit?.sources ?? [] {
            guard let worktree = worktree(of: source.configPath) else { continue }
            for server in source.servers where !server.routesThroughProxy && server.disabled != true {
                places[server.name, default: []].insert(worktree)
            }
        }
        return places.map { name, worktrees in
            KeptServer(name: name, reason: "Only in the \(worktrees.count == 1 ? "worktree" : "worktrees") \(worktrees.sorted().inWords).")
        }
    }

    /// The worktree that has this config file. Nil for a file of the repo itself.
    func worktree(of configPath: String) -> String? {
        guard repo.audit?.sources.contains(where: { $0.scope == "worktree" && $0.configPath == configPath }) == true else { return nil }
        // The file can be in a hidden folder of the worktree, such as .codex.
        var folder = (configPath as NSString).deletingLastPathComponent as NSString
        while folder.lastPathComponent.hasPrefix(".") { folder = folder.deletingLastPathComponent as NSString }
        return folder.lastPathComponent
    }

    private func reason(toKeep name: String) -> String {
        let entries = repo.files.flatMap(\.servers).filter { $0.name == name && $0.disabled != true }
        if entries.contains(where: \.hasInlineSecrets) { return "Has a key in the file." }
        if entries.contains(where: { $0.transport != "http" }) { return "Each agent starts it on this Mac." }
        if entries.contains(where: { $0.hasSecretRefs == true }) { return "Reads its key from another place." }
        return "Each agent signs in to it itself."
    }

    // MARK: Agents

    public struct AgentBox: Equatable, Identifiable, Sendable {
        /// The ID in `Agent.connectable`.
        public let id: String
        public let isOn: Bool
        /// False for an agent that MCPScope must leave out, and for the last one that is on.
        public let canChange: Bool
        public var name: String { Agent.name(of: id) }
    }

    public var agents: [AgentBox] {
        let on = repo.agents
        return Agent.connectable.map { id in
            AgentBox(id: id, isOn: on.contains(id), canChange: !isLeftOut(id) && on != [id])
        }
    }

    /// Why an agent cannot be chosen. The option for Claude Code says it itself.
    public var leftOut: [String] {
        Agent.connectable.filter { $0 != "claude" }.compactMap(repo.fileInGit).map { "\(Agent.name(of: $0.agent)) is left out. \(sentence($0))" }
    }

    private func isLeftOut(_ id: String) -> Bool {
        repo.fileInGit(of: id) != nil && !(id == "claude" && repo.options.usesOwnClaudeSettings)
    }

    /// Why MCPScope does not write this file: Git shares it, or would see the access token in it.
    private func sentence(_ note: FileNote) -> String {
        let reason = note.reason.isEmpty ? "Git shares this file, so MCPScope does not change it" : note.reason
        return reason.replacing("this file", with: file(at: note.path)) + "."
    }

    // MARK: Options

    /// What the option to use the own settings of Claude Code is for. Nil when nothing stops MCPScope from writing .mcp.json.
    public var ownClaudeSettings: String? {
        repo.fileInGit(of: "claude").map {
            "\(sentence($0)) This writes the servers to ~/.claude.json instead. Without it, Claude Code is left out."
        }
    }

    /// The option to remove the global copies too. Nil when MCPScope would remove nothing.
    public var removal: String? {
        let servers = Self.servers(repo.removableEntries)
        guard !servers.isEmpty else { return nil }
        return "Also remove \(servers.count > 3 ? "these \(servers.count) servers" : servers.inWords) from my global settings"
    }

    /// What that option means for other repositories.
    public var removalEffect: String {
        let isOne = Self.servers(repo.removableEntries).count == 1
        return "MCPScope makes a backup first. Every repository that MCPScope does not manage loses \(isOne ? "it" : "them")."
    }
}
