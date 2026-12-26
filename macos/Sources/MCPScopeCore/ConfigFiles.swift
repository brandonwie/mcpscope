import Foundation

/// The config files of all connected repos and their worktrees, as `mcpscope render --check --json` finds
/// them. The check changes nothing.
public struct ConfigFilesReport: Codable, Equatable, Sendable {
    public let files: [ConfigFile]
    /// Why the command broke off, such as a folder that nobody may write to. The files after that one are not in the list. Nil when
    /// it has seen all files, and from an older CLI.
    public let error: String?

    enum CodingKeys: String, CodingKey {
        case error
        case files = "actions"
    }
}

/// One config file that MCPScope keeps for an agent.
public struct ConfigFile: Codable, Equatable, Identifiable, Sendable {
    public enum State: Equatable, Sendable {
        case upToDate
        /// MCPScope would write something else now.
        case outOfDate
        /// Somebody changed it after MCPScope had written it. MCPScope does not write over that.
        case changedByHand
        /// The user or another tool made it.
        case foreign
        /// Git shares it, or would see the access token of MCPScope in it, or is busy with its folder. `detail` says which.
        case inGit
        /// The folder of the repo is gone.
        case missingFolder
    }

    public var id: String { [repo, vendor, path, status].joined(separator: ":") }
    /// The slug of the repo.
    public let repo: String
    /// The ID of the agent. `Agent.name(of:)` has the name.
    public let vendor: String
    public let path: String
    public let status: String
    /// Why MCPScope leaves the file alone.
    public let detail: String?
    /// The command that lets MCPScope write the file.
    public let repair: String?
    /// What the user has to do besides that command.
    public let effect: String?
    /// Git sees the access token of MCPScope in it.
    public let exposed: Bool?
    /// True when MCPScope kept a changed entry and the agent still starts the server even though it is off.
    public let starts: Bool?

    /// True when the agent still starts a server that is off in MCPScope.
    public var stillStarts: Bool { starts == true }

    /// The server names listed by a `starts: true` action (`kept the entry a, because …` / `kept the entries a and b, because …`).
    public var startedServers: [String] {
        guard stillStarts, let detail,
              let match = detail.firstMatch(of: #/^kept the entr(?:y|ies) (.+?), because /#) else { return [] }
        let list = String(match.1)
        let parts = list.components(separatedBy: " and ")
        let names = parts.count > 1
            ? parts.dropLast().joined(separator: " and ").components(separatedBy: ", ") + [parts.last!]
            : [list]
        return names.map { $0.trimmingCharacters(in: .whitespaces) }.filter { !$0.isEmpty }
    }

    public var state: State {
        switch status {
        case "drift", "would_update": return .outOfDate
        case "refused_drift": return .changedByHand
        case "refused_tracked": return .inGit
        case "skipped_missing": return .missingFolder
        // MCPScope does not write this one, because the access token is in it already.
        case "unchanged" where exposed == true: return .inGit
        // A newer CLI can refuse a file for a reason that this app does not know.
        default: return status.hasPrefix("refused") ? .foreign : .upToDate
        }
    }

    /// MCPScope does not write this file until the user has decided about it.
    public var isLeftAlone: Bool { [.changedByHand, .foreign, .inGit].contains(state) }

    /// What a rewrite has found out besides its own work, such as servers of the user that are gone, or a folder that another
    /// MCPScope writes too. A newer CLI can find more.
    public var isNews: Bool {
        detail?.isEmpty == false && !isLeftAlone && !["unchanged", "updated", "removed", "would_update", "drift", "skipped_missing"].contains(status)
    }
}

/// A config file that a change left alone, or a folder with such files, and why.
public struct FileNote: Codable, Equatable, Sendable {
    /// The ID of the agent that reads the file. Empty for a folder.
    public let agent: String
    public let path: String
    /// Without a full stop, such as "Git tracks this file, so MCPScope does not change it".
    public let reason: String
    /// The command that repairs it. Nil or empty when there is none.
    public let repair: String?

    public init(agent: String, path: String, reason: String, repair: String? = nil) {
        (self.agent, self.path, self.reason, self.repair) = (agent, path, reason, repair)
    }
}

/// MCPScope may not write these files, so it has changed nothing.
public struct BlockedFiles: LocalizedError {
    public let files: [FileNote]
    /// The words of the command line tool, with the files in them.
    public let errorDescription: String?

    public init(_ files: [FileNote], message: String) {
        (self.files, errorDescription) = (files, message)
    }
}

/// Nobody can connect this folder, but another one of its repository, such as a worktree of a bare one.
public struct WrongFolder: LocalizedError {
    public let folderToUse: String
    /// The words of the command line tool.
    public let errorDescription: String?

    public init(folderToUse: String, message: String) {
        (self.folderToUse, errorDescription) = (folderToUse, message)
    }
}

extension CLIRunner {
    /// Ends with 1 when a file is out of date, and still prints the report.
    public func checkConfigFiles() async throws -> ConfigFilesReport {
        let report: ConfigFilesReport = try await runReport(["render", "--check", "--json"] + manifestArgs(), timeout: Self.longLimit)
        // Nobody may say that all files are fine when some have not had their turn.
        if let error = report.error { throw CLIRunnerError.executionFailed(code: 1, stderr: error) }
        return report
    }
}
