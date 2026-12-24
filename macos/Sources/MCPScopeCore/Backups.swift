import Foundation

/// A copy of the config files from before MCPScope changed them. `mcpscope backups --json` lists them.
public struct BackupRecord: Codable, Equatable, Identifiable, Sendable {
    /// The change that made MCPScope save the files.
    public enum Reason: Equatable, Sendable {
        case connectedRepo(String)
        /// The repo stayed in the list, but no agent gets its servers from MCPScope any more.
        case madeReadOnly(String)
        case disconnectedRepo(String)
        case importedServers
        case movedHome
        /// A restore took back a change of this repo, an import, or the move of the old data. Its own backup can
        /// bring that change back.
        case restoredRepo(String), restoredImport, restoredHome
    }

    public let id: String
    /// The change in a word for programs. Nil from a CLI before version 0.4.
    public let kind: String?
    public let createdAt: String
    public let repoSlug: String
    public let repoPath: String
    public let planSHA256: String?
    public let items: [BackupItem]
    public let createdPaths: [String]
    public let completedAt: String?
    public let restoredAt: String?
    /// The space on the disk. Nil from a CLI that does not say.
    public let sizeBytes: Int64?

    public var date: Date? { Date(goTimestamp: createdAt) }
    public var restoredDate: Date? { restoredAt.flatMap(Date.init(goTimestamp:)) }
    public var reason: Reason {
        let isRepo = !repoPath.isEmpty, isHome = repoSlug == "home"
        switch kind {
        case "read_only": return .madeReadOnly(repoSlug)
        case "disconnect": return .disconnectedRepo(repoSlug)
        case "restore": return isRepo ? .restoredRepo(repoSlug) : isHome ? .restoredHome : .restoredImport
        default: return isRepo ? .connectedRepo(repoSlug) : isHome ? .movedHome : .importedServers
        }
    }
    /// The agents' config files in this backup, without MCPScope's own records. A disconnect and a restore also look
    /// for the files of agents that the repo never had, so only files that were there count for them.
    public var configFiles: [String] {
        let countsNew = !["disconnect", "restore"].contains(kind)
        return items.filter { ["repo_stub", "foreign_plugin", "global_config"].contains($0.kind) && (countsNew || $0.entryType != "absent") }
            .map(\.originalPath)
    }

    enum CodingKeys: String, CodingKey {
        case id, kind, items
        case createdAt = "created_at"
        case repoSlug = "repo_slug"
        case repoPath = "repo_path"
        case planSHA256 = "plan_sha256"
        case createdPaths = "created_paths"
        case completedAt = "completed_at"
        case restoredAt = "restored_at"
        case sizeBytes = "size_bytes"
    }
}

public struct BackupItem: Codable, Equatable, Sendable {
    public let kind: String
    public let vendor: String?
    public let originalPath: String
    /// `absent` means that the file did not exist, so a restore removes it.
    public let entryType: String

    enum CodingKeys: String, CodingKey {
        case kind, vendor
        case originalPath = "original_path"
        case entryType = "entry_type"
    }
}
