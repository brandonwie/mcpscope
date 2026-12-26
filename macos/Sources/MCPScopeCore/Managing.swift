import Foundation

/// A server that the user adds to the catalog by hand.
public struct NewServer: Equatable, Sendable {
    public enum Address: Equatable, Sendable {
        /// With `keyHeader` the server wants a key in that header. Otherwise it uses a sign-in.
        case remote(url: String, keyHeader: String?)
        case local(command: [String], environment: [String: String])
    }

    public let name: String
    public let address: Address
    /// The value for `keyHeader`. The CLI reads it from its standard input, because other programs can see
    /// the arguments of a command.
    public let key: String?

    public init(name: String, address: Address, key: String? = nil) {
        self.name = name
        self.address = address
        self.key = key
    }
}

public struct RemoveServerResult: Codable, Equatable, Sendable {
    public let server: String
    /// The repos where it was on or off, sorted.
    public let repos: [String]
    public let backupID: String?
    /// The config files that still have an entry for it.
    public let left: [FileNote]?
    /// What else stays, in a sentence each.
    public let skipped: [String]?

    enum CodingKeys: String, CodingKey {
        case server, repos, left, skipped
        case backupID = "backup_id"
    }
}

public struct RemoveRepoResult: Codable, Equatable, Sendable {
    public let removed: String
    public let backupID: String?
    /// The files and folders that still have entries of MCPScope, although it was asked to take them out.
    public let left: [FileNote]?
    /// The repo that this one is a worktree of. Its agents get the servers of that repo now. Empty for any other.
    public let worktreeOf: String?
    /// The files that could not get the servers of that repo.
    public let blockedFiles: [FileNote]?
    /// What else MCPScope found, in a sentence each, such as an earlier change that somebody stopped in the middle.
    public let notes: [String]?

    enum CodingKeys: String, CodingKey {
        case removed, left, notes
        case backupID = "backup_id"
        case worktreeOf = "worktree_of"
        case blockedFiles = "blocked_files"
    }
}

public struct AgentsResult: Codable, Equatable, Sendable {
    public let repo: String
    public let agents: [String]
    /// The config files of the agents that came or left.
    public let files: ConfigFilesReport?
    /// Empty when the same choice as before brings everything back.
    public let backupID: String?

    enum CodingKeys: String, CodingKey {
        case repo, agents
        case files = "render"
        case backupID = "backup_id"
    }
}

public struct DisallowResult: Codable, Equatable, Sendable {
    public let server: String
    /// The repos where the server was live and is now for new sessions.
    public let changedRepos: [String]
    /// The files that could not get the server, so their agents have it no longer.
    public let left: [FileNote]?
    /// What else MCPScope found, in a sentence each.
    public let notes: [String]?
    /// Why the command can still run, although the permission is gone: the service did not take the change.
    public let stillRuns: String?
    /// Why a config file is still as before.
    public let outdated: String?

    enum CodingKeys: String, CodingKey {
        case server, left, notes, outdated
        case changedRepos = "changed_repos"
        case stillRuns = "still_runs"
    }
}

public struct DeleteBackupsResult: Codable, Equatable, Sendable {
    public let deleted: [String]
}

/// What a command prints after a change of a server.
private struct ChangedServer: Decodable { let server: String }

extension CLIRunner {
    public func addServer(_ server: NewServer) async throws {
        var args = ["add", "--json"] + manifestArgs()
        switch server.address {
        case let .remote(url, keyHeader):
            if let keyHeader { args += ["--key-header", keyHeader] }
            if server.key != nil { args.append("--value-stdin") }
            args += ["--", server.name, url]
        case let .local(command, environment):
            args += environment.sorted { $0.key < $1.key }.flatMap { ["--env", "\($0.key)=\($0.value)"] }
            args += ["--", server.name, "--"] + command
        }
        let _: ChangedServer = try decode(await change(args, input: server.key))
    }

    public func removeServer(name: String) async throws -> RemoveServerResult {
        try decode(await change(["remove", "--json"] + manifestArgs() + ["--", name]))
    }

    public func takeOff(server: String, repo: String) async throws -> ToggleResult {
        try report(await runToEnd(["off", "--remove", "--repo", repo, "--json"] + manifestArgs() + ["--", server]))
    }

    public func setAgents(repo: String, agents: [String]) async throws -> AgentsResult {
        try decode(await change(["agents", "--repo", repo, "--json"] + manifestArgs() + ["--"] + agents))
    }

    public func disallow(server: String) async throws -> DisallowResult {
        try report(await runToEnd(["disallow", "--json"] + manifestArgs() + ["--", server]))
    }

    public func storeKey(server: String, header: String, key: String, replacesSignIn: Bool) async throws {
        let flags = ["--value-stdin", "--json"] + (replacesSignIn ? ["--confirm", "sign-in"] : []) + manifestArgs()
        let _: ChangedServer = try decode(await change(["vault", "set-header"] + flags + ["--", server, header], input: key))
    }

    public func removeKeys(of server: String) async throws {
        let _: ChangedServer = try decode(await change(["vault", "clear-headers", "--json"] + manifestArgs() + ["--", server]))
    }

    public func deleteBackups(ids: [String], accepting: [String: [String]] = [:]) async throws -> DeleteBackupsResult {
        let consent = accepting.isEmpty ? ["--confirm", "delete"] : ["--confirm", "lost", "--check-loss-stdin"]
        let input = accepting.isEmpty ? nil : String(decoding: try JSONEncoder().encode(accepting), as: UTF8.self)
        return try decode(await change(["backups", "delete", "--json"] + consent + ["--"] + ids, input: input))
    }
}
