import Foundation

/// Whether Codex uses the settings in a folder. Codex ignores them until it trusts the folder.
public enum CodexTrust: String, Sendable {
    case trusted
    /// Nobody has told Codex yet. It asks for that only in a terminal.
    case notTrusted = "not_trusted"
    /// The user has told Codex not to trust the folder.
    case refused
    /// Codex has no settings on this Mac, or MCPScope cannot read them.
    case unknown
}

/// What `mcpscope trust` did.
public struct TrustResult: Codable, Equatable, Sendable {
    public let repo: String
    private let trust: String?
    /// The settings of Codex from before the change. Empty when nothing changed.
    public let backupID: String?

    /// Nil for an answer of a newer CLI that this app does not know.
    public var codexTrust: CodexTrust? { trust.flatMap(CodexTrust.init) }

    enum CodingKeys: String, CodingKey {
        case repo
        case trust = "codex_trust"
        case backupID = "backup_id"
    }
}

extension CLIRunner {
    /// Lets Codex use all settings in this folder. The command line tool changes nothing when no connected repository has it.
    public func trustCodex(repoPath: String) async throws -> TrustResult {
        try decode(await change(["trust", "--yes", "--json"] + manifestArgs() + ["--", repoPath]))
    }
}
