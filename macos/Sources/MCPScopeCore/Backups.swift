import Foundation

/// A copy of the config files from before MCPScope changed them. `mcpscope backups --json` lists them.
public struct BackupRecord: Codable, Equatable, Identifiable, Sendable {
    /// The change that made MCPScope save the files.
    public enum Reason: Equatable, Sendable {
        case connectedRepo(String)
        case importedServers
        case movedHome
    }

    public let id: String
    public let createdAt: String
    public let repoSlug: String
    public let repoPath: String
    public let planSHA256: String?
    public let items: [BackupItem]
    public let createdPaths: [String]
    public let completedAt: String?
    public let restoredAt: String?

    public var date: Date? { Date(goTimestamp: createdAt) }
    public var restoredDate: Date? { restoredAt.flatMap(Date.init(goTimestamp:)) }
    public var reason: Reason {
        if !repoPath.isEmpty { return .connectedRepo(repoSlug) }
        return repoSlug == "home" ? .movedHome : .importedServers
    }
    /// The agents' config files in this backup, without MCPScope's own records.
    public var configFiles: [String] {
        items.filter { ["repo_stub", "foreign_plugin", "global_config"].contains($0.kind) }.map(\.originalPath)
    }

    enum CodingKeys: String, CodingKey {
        case id, items
        case createdAt = "created_at"
        case repoSlug = "repo_slug"
        case repoPath = "repo_path"
        case planSHA256 = "plan_sha256"
        case createdPaths = "created_paths"
        case completedAt = "completed_at"
        case restoredAt = "restored_at"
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
