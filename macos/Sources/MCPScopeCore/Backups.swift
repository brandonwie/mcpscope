import Foundation

/// A copy of the config files from before MCPScope changed them. `mcpscope backups --json` lists them.
public struct BackupRecord: Codable, Equatable, Identifiable, Sendable {
    /// The change that made MCPScope save the files.
    public enum Reason: Equatable, Sendable {
        case connectedRepo(String)
        /// The repo stayed in the list, but no agent gets its servers from MCPScope any more.
        case madeReadOnly(String)
        case disconnectedRepo(String)
        /// Other agents get the servers of the repo since then.
        case changedAgents(String)
        /// Git or somebody else replaced or deleted config files of the repo, and with them servers of the user. The backup has
        /// only these servers.
        case lostServers(String)
        /// Git still ignores the file. The servers were in it when MCPScope made the copy.
        case copiedServers(String)
        /// A restore put such servers back.
        case foundServers(String)
        case importedServers
        case movedHome
        /// The server left the catalog and all repos.
        case removedServer(String)
        /// New, empty settings took the place of the old ones.
        case startedOver
        /// Codex uses the settings of the repo since then.
        case trustedRepo(String)
        /// A server was turned on or off globally.
        case globalServer(String), restoredGlobalServer(String)
        /// A restore took back a change of this repo, the removal of this server, an import, the move of the old data,
        /// a new start, or the trust of Codex in this repo. Its own backup can bring that change back.
        case restoredRepo(String), restoredServer(String), restoredImport, restoredHome, restoredSettings, restoredTrust(String)
        /// A newer CLI knows more kinds of changes than this app. The slug is nil when the change was about no repo.
        case other(repo: String?)
    }

    public let id: String
    /// The change in a word for programs. Nil from a CLI before version 0.4.
    public let kind: String?
    public let createdAt: String
    public let repoSlug: String
    public let repoPath: String
    /// The server that the change removed, or that its restore brought back. Nil for every other change.
    public let server: String?
    public let globalServer: String?
    /// The sign-in of `server` went away with it. A restore cannot bring that back.
    public let signedOut: Bool?
    public let planSHA256: String?
    public let items: [BackupItem]
    public let createdPaths: [String]
    /// A removed server's saved key is separate from the file list.
    public let keysRel: String?
    public let completedAt: String?
    public let restoredAt: String?
    /// The space on the disk. Nil from a CLI that does not say.
    public let sizeBytes: Int64?
    /// Whether a restore can help, and why not in words for people. The tool refuses the others. Nil from a CLI that does not say.
    public let isRestorable: Bool?, whyNot: String?
    /// The backup to restore first when a later change superseded an unfinished one.
    public let later: String?
    public let ahead: Bool?
    /// What the user has nowhere else, with the server names and files in the words of the tool.
    public let onlyCopyOf: [String]

    public var date: Date? { Date(goTimestamp: createdAt) }
    public var restoredDate: Date? { restoredAt.flatMap(Date.init(goTimestamp:)) }
    public var reason: Reason {
        let isRepo = !repoPath.isEmpty, isHome = repoSlug == "home"
        switch kind {
        case nil, "connect", "import", "move": return isRepo ? .connectedRepo(repoSlug) : isHome ? .movedHome : .importedServers
        case "read_only": return .madeReadOnly(repoSlug)
        case "disconnect": return .disconnectedRepo(repoSlug)
        case "agents": return .changedAgents(repoSlug)
        case "lost": return ahead == true ? .copiedServers(repoSlug) : .lostServers(repoSlug)
        case "restore" where items.contains(where: \.isLost): return .foundServers(repoSlug)
        case "remove": return .removedServer(server ?? "a server")
        case "start_over": return .startedOver
        case "trust": return .trustedRepo(repoSlug)
        case "global": return .globalServer(globalServer ?? "a server")
        // It names the repo, and like every backup of the trust it has no folder of it. The next restore gives the trust back.
        case "restore" where items.contains { $0.isCodexTrust && $0.trustLevel == "trusted" }: return .trustedRepo(repoSlug)
        case "restore" where globalServer != nil: return .restoredGlobalServer(globalServer ?? "a server")
        case "restore" where items.contains(where: \.isCodexTrust): return .restoredTrust(repoSlug)
        case "restore": return isRepo ? .restoredRepo(repoSlug) : server.map(Reason.restoredServer) ?? restoredReason
        default: return .other(repo: isRepo ? repoSlug : nil)
        }
    }
    /// What a restore took back that was about no repo and no server. The slug then says which kind of change it was.
    private var restoredReason: Reason {
        switch repoSlug {
        case "": return .restoredImport
        case "home": return .restoredHome
        case "start-over": return .restoredSettings
        default: return .other(repo: nil)
        }
    }
    /// True for a kind of change that no CLI before version 0.4 made. Its backup always says whether the change was
    /// finished. It also names the config files of agents that a repo never had, because the change looks for them.
    public var isNewKind: Bool { ![nil, "connect", "import", "move"].contains(kind) }
    /// The agents' config files in this backup, without MCPScope's own records and without files that never were.
    public var configFiles: [String] {
        items.filter { ($0.isGlobalConfig || ["repo_stub", "foreign_plugin"].contains($0.kind)) && !(isNewKind && $0.entryType == "absent") }
            .map(\.originalPath)
    }

    enum CodingKeys: String, CodingKey {
        case globalServer = "global_server"
        case id, kind, items, server, later, ahead
        case onlyCopyOf = "only_copy_of"
        case createdAt = "created_at"
        case repoSlug = "repo_slug"
        case repoPath = "repo_path"
        case signedOut = "signed_out"
        case keysRel = "keys_rel"
        case planSHA256 = "plan_sha256"
        case createdPaths = "created_paths"
        case completedAt = "completed_at"
        case restoredAt = "restored_at"
        case sizeBytes = "size_bytes"
        case isRestorable = "can_restore"
        case whyNot = "why_not"
    }
}

public struct BackupItem: Codable, Equatable, Sendable {
    /// One server in a config file.
    public struct Entry: Codable, Equatable, Sendable { public let name: String }

    /// The servers of the user in a file that Git or somebody else replaced or deleted.
    public var isLost: Bool { kind == "lost_servers" }
    /// The names of these servers. In the backup of a restore they are the ones that it put back.
    public var lostServers: [String] { isLost ? (removedEntries ?? addedEntries ?? []).map(\.name) : [] }
    let removedEntries, addedEntries: [Entry]?

    public let kind: String
    public let vendor: String?
    public let originalPath: String
    /// `absent` means that the file did not exist, so a restore removes it.
    public let entryType: String
    /// What Codex thinks of the folder since this change, in its own words. Nil when it has no answer about the folder.
    let trustLevel: String?

    /// The global settings of Codex, from before a change of the folders that it trusts.
    var isCodexTrust: Bool { kind == "codex_trust" }
    /// The global settings of an agent. A restore puts back single entries of them.
    public var isGlobalConfig: Bool { kind == "global_config" || isCodexTrust }

    enum CodingKeys: String, CodingKey {
        case removedEntries = "removed_entries", addedEntries = "added_entries"
        case kind, vendor
        case originalPath = "original_path"
        case entryType = "entry_type"
        case trustLevel = "trust_level"
    }
}
