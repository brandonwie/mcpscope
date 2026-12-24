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

    enum CodingKeys: String, CodingKey {
        case server, repos
        case backupID = "backup_id"
    }
}

public struct AgentsResult: Codable, Equatable, Sendable {
    public let repo: String
    public let agents: [String]
}

public struct DisallowResult: Codable, Equatable, Sendable {
    public let server: String
    /// The repos where the server was live and is now for new sessions.
    public let changedRepos: [String]

    enum CodingKeys: String, CodingKey {
        case server
        case changedRepos = "changed_repos"
    }
}

public struct DeleteBackupsResult: Codable, Equatable, Sendable {
    public let deleted: [String]
}

extension CLIRunner {
    public func addServer(_ server: NewServer) async throws {
        var args = ["add", server.name]
        switch server.address {
        case let .remote(url, keyHeader):
            args += [url, "--json"] + manifestArgs()
            if let keyHeader { args += ["--key-header", keyHeader] }
            if server.key != nil { args.append("--value-stdin") }
        case let .local(command, environment):
            args += ["--json"] + manifestArgs()
            args += environment.sorted { $0.key < $1.key }.flatMap { ["--env", "\($0.key)=\($0.value)"] }
            args += ["--"] + command
        }
        try await change(args, input: server.key)
    }

    public func removeServer(name: String) async throws -> RemoveServerResult {
        try decode(await change(["remove", name, "--json"] + manifestArgs()))
    }

    public func takeOff(server: String, repo: String) async throws {
        try await change(["off", server, "--remove", "--repo", repo, "--json"] + manifestArgs())
    }

    public func setAgents(repo: String, agents: [String]) async throws -> AgentsResult {
        try decode(await change(["agents"] + agents + ["--repo", repo, "--json"] + manifestArgs()))
    }

    public func disallow(server: String) async throws -> DisallowResult {
        try decode(await change(["disallow", server, "--json"] + manifestArgs()))
    }

    public func storeKey(server: String, header: String, key: String) async throws {
        try await change(["vault", "set-header", server, header, "--value-stdin", "--json"] + manifestArgs(), input: key)
    }

    public func deleteBackups(ids: [String]) async throws -> DeleteBackupsResult {
        try decode(await change(["backups", "delete"] + ids + ["--json"]))
    }
}
