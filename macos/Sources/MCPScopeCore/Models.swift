import Foundation

public struct CacheStats: Codable, Equatable, Sendable {
    public let entries: Int
    public let maxEntries: Int
    public let hits: Int64
    public let misses: Int64
    public let coalesced: Int64
    public let shadowHits: Int64
    public let invalidations: Int64
    public let bytesSaved: Int64
    public var tier2Enabled: Bool

    enum CodingKeys: String, CodingKey {
        case entries, hits, misses, coalesced, invalidations
        case maxEntries = "max_entries"
        case shadowHits = "shadow_hits"
        case bytesSaved = "bytes_saved"
        case tier2Enabled = "tier2_enabled"
    }
}

public struct ServiceStatus: Codable, Equatable, Sendable {
    public let platform: String
    public let label: String
    public let plistPath: String
    public let binaryPath: String
    public var installed: Bool
    public let loaded: Bool
    public let socketAlive: Bool

    enum CodingKeys: String, CodingKey {
        case platform, label, installed, loaded
        case plistPath = "plist_path"
        case binaryPath = "binary_path"
        case socketAlive = "socket_alive"
    }
}

public struct StatusSnapshot: Codable, Equatable, Sendable {
    public let version: String
    public let manifestPath: String
    public let homeDir: String?
    public let hasLegacyHome: Bool?
    public let brokerReachable: Bool
    public let brokerTransport: String
    public let brokerURL: String
    public var cache: CacheStats?
    public var catalog: [CatalogServerRow]
    public var repos: [RepoRow]

    // Since 0.4. An older CLI leaves these out.
    public let cliVersion: String?
    public let daemonVersion: String?
    public let daemonCommit: String?
    public let daemonOutdated: Bool?
    /// Changes when the daemon restarts. `revision` only compares within one instance.
    public let instanceID: String?
    /// The snapshot is at least this new. 0 when the daemon does not answer.
    public let revision: UInt64?
    public let socketPath: String?
    /// What needs the user, most severe first.
    public var attention: [AttentionItem]

    enum CodingKeys: String, CodingKey {
        case version, cache, catalog, repos, revision, attention
        case manifestPath = "manifest_path"
        case homeDir = "home_dir"
        case hasLegacyHome = "has_legacy_home"
        case brokerReachable = "broker_reachable"
        case brokerTransport = "broker_transport"
        case brokerURL = "broker_url"
        case cliVersion = "cli_version"
        case daemonVersion = "daemon_version"
        case daemonCommit = "daemon_commit"
        case daemonOutdated = "daemon_outdated"
        case instanceID = "instance_id"
        case socketPath = "socket_path"
    }
}

/// What a server row says no matter if it comes from the catalog or from a repo.
public protocol ServerFacts {
    var name: String { get }
    var transport: String { get }
    var stdioMode: String? { get }
    var allowDaemonStdio: Bool? { get }
    var command: String? { get }
    var args: [String]? { get }
    var authTier: String { get }
    var brokerID: String? { get }
    var killed: Bool { get }
    var isPaused: Bool { get }
    var oauthStatus: String? { get }
    /// As `oauthStatus`, but also right for a paused server. Only the catalog of a newer tool has it.
    var accountStatus: String? { get }
    /// The agents that may use this server, as in `RepoRow.vendors`. Nil when all may, and from an older tool.
    var allowedAgents: [String]? { get }
}

extension ServerFacts {
    public var accountStatus: String? { nil }
    /// True for a server on the network, false for a command on this Mac.
    public var isRemote: Bool { transport != "stdio" }
    /// The service has paused this server.
    public var isPaused: Bool { killed }
    public var isDaemonProxied: Bool { authTier == "broker" || authTier == "vaulted_header" }
    public var effectiveStdioMode: String { stdioMode ?? (transport == "stdio" ? "shim" : "") }
    public var commandPreview: String {
        ([command].compactMap { $0 } + (args ?? [])).joined(separator: " ")
    }
    /// The name that the daemon and the activity events use for this server. A command gets `name`.
    public var brokerKey: String { brokerID ?? name }
    /// The service runs, but it has not loaded this server. It cannot sign in to it then.
    public var isUnknownToService: Bool { oauthStatus == "unregistered" }

    /// Read this instead of `oauthStatus`, which hides the sign-in of a paused server behind "disabled".
    public var signIn: SignInState {
        guard isRemote else { return .notNeeded }
        // MCPScope never writes any other remote server into a config file, so it controls nothing there.
        guard isDaemonProxied else { return .byAgent }
        switch isPaused ? accountStatus ?? oauthStatus : oauthStatus {
        case "authenticated": return .signedIn
        case "sign_in_required": return .required
        case "vaulted_header": return .secretStored
        case "header_missing": return .secretMissing
        case "none": return .notNeeded
        // The daemon is offline, still connecting, or an old one that hides the state of a paused server.
        default: return .unknown
        }
    }
}

/// Whether a server can use an account, in the words the app needs.
public enum SignInState: Equatable, Sendable {
    /// A command on this Mac has no account, and some remote servers let everybody in.
    case notNeeded
    /// Each agent signs in to this server on its own. MCPScope is not involved.
    case byAgent
    case signedIn
    case required
    /// An API key or another secret header is in the vault.
    case secretStored
    case secretMissing
    /// Nobody can tell now, for example because the service is stopped.
    case unknown
}

public struct CatalogServerRow: Codable, Equatable, Identifiable, Sendable, ServerFacts {
    public var id: String { name }
    public let name: String
    public let transport: String
    public let stdioMode: String?
    public let allowDaemonStdio: Bool?
    public let command: String?
    public let args: [String]?
    public let url: String?
    public let authTier: String
    public let account: String?
    public let brokerID: String?
    public let brokerAlive: Bool
    public var killed: Bool
    public let oauthStatus: String?
    public let accountStatus: String?
    public let toolCount: Int?
    public let readOnlyToolCount: Int?

    // Since 0.4.
    public let lastError: String?
    public let tokenExpiresAt: String?
    public let connected: Bool?
    /// Slugs of the repos where this server is on.
    public var usedBy: [String]
    /// The headers for which the vault holds a key or needs one.
    public let keyHeaders: [String]
    /// The names of the environment values of a local server. The values never leave the CLI.
    public let envNames: [String]
    public let allowedAgents: [String]?
    /// True when this catalog server is currently enabled globally.
    public var global: Bool?
    /// Selected agents when global or already used, or suggested agents otherwise.
    public var globalAgents: [String]
    /// Why this server cannot be enabled globally. Nil or empty for eligible rows.
    public let globalProblem: String?
    /// Name of the global server covering this entry, if any.
    public let globalBy: String?
    /// Repository slugs that stay on via their own project settings when Global is turned off.
    public var projectOn: [String]

    public var isConnected: Bool { connected ?? brokerAlive }
    public var tokenExpiryDate: Date? { tokenExpiresAt.flatMap(Date.init(goTimestamp:)) }
    public var isGlobal: Bool { global == true }
    public var globalBlockReason: String? { globalProblem.flatMap { $0.isEmpty ? nil : $0 } }
    public var coveredByGlobal: String? { globalBy.flatMap { $0.isEmpty ? nil : $0 } }
    public var coveredByOtherGlobal: String? { coveredByGlobal.flatMap { $0 == name ? nil : $0 } }

    enum CodingKeys: String, CodingKey {
        case name, transport, command, args, url, account, killed, connected, global
        case stdioMode = "stdio_mode"
        case allowDaemonStdio = "allow_daemon_stdio"
        case authTier = "auth_tier"
        case brokerID = "broker_id"
        case brokerAlive = "broker_alive"
        case oauthStatus = "oauth_status"
        case accountStatus = "account_status"
        case toolCount = "tool_count"
        case readOnlyToolCount = "readonly_tool_count"
        case lastError = "last_error"
        case tokenExpiresAt = "token_expires_at"
        case usedBy = "used_by"
        case keyHeaders = "key_headers"
        case envNames = "env_names"
        case allowedAgents = "vendors"
        case globalAgents = "global_agents"
        case globalProblem = "global_problem"
        case globalBy = "global_by"
        case projectOn = "project_on"
    }
}

public struct RepoRow: Codable, Equatable, Identifiable, Sendable {
    public var id: String { slug }
    public let slug: String
    public let path: String
    public let trackOnly: Bool?
    public let gatewayEnabled: Bool?
    public var isGatewayEnabled: Bool { gatewayEnabled ?? false }
    /// MCPScope only watches this repo. It changes no file there, so its servers have no switch.
    public var isReadOnly: Bool { trackOnly ?? vendors.isEmpty }
    /// The agents that get the servers: `claude`, `codex`, `agy` (Antigravity) and `opencode`.
    public var vendors: [String]
    public var servers: [RepoServerRow]

    // Since 0.4.
    public let pathExists: Bool?
    public let absPath: String?
    public let worktrees: [Worktree]
    /// The folder is gone. An older CLI does not say, and then this is false.
    public var isMissing: Bool { pathExists == false }
    /// The agents here that may not use this server.
    public func agents(without server: some ServerFacts) -> [String] {
        server.allowedAgents.map { allowed in vendors.filter { !allowed.contains($0) } } ?? []
    }

    enum CodingKeys: String, CodingKey {
        case slug, path, vendors, servers, worktrees
        case trackOnly = "track_only"
        case gatewayEnabled = "gateway_enabled"
        case pathExists = "path_exists"
        case absPath = "abs_path"
    }
}

/// A linked Git worktree of a connected repo. MCPScope keeps its config files up to date too.
public struct Worktree: Codable, Equatable, Identifiable, Sendable {
    public var id: String { path }
    public let path: String
    /// `detached` without a branch, nil or empty when Git does not say.
    public let branch: String?
}

public struct RepoServerRow: Codable, Equatable, Identifiable, Sendable, ServerFacts {
    public var id: String { name }
    public let name: String
    public let transport: String
    public let stdioMode: String?
    public let allowDaemonStdio: Bool?
    public let command: String?
    public let args: [String]?
    public let authTier: String
    public let account: String?
    public var enabled: Bool
    public var exposure: String?
    public var isGateway: Bool { exposure == "gateway" }
    public var runsDirectly: Bool { effectiveStdioMode == "direct" && !isGateway }
    public var isPaused: Bool { killed && !runsDirectly }
    public let brokerID: String?
    public let brokerAlive: Bool
    public var killed: Bool
    public let oauthStatus: String?
    public let allowedAgents: [String]?
    /// Name of the global server when this repository row is fully covered by Global.
    public let globalBy: String?
    /// A subset of this repository’s agents uses a personal entry.
    public let partialGlobalBy: String?
    /// Underlying repository switch saved while covered by Global.
    public let savedEnabled: Bool?
    /// Agents receiving this server globally when applicable.
    public let globalAgents: [String]

    public var coveredByGlobal: String? { (globalBy ?? partialGlobalBy).flatMap { $0.isEmpty ? nil : $0 } }
    public var isGlobalCovered: Bool { coveredByGlobal != nil }

    enum CodingKeys: String, CodingKey {
        case name, transport, command, args, account, enabled, exposure, killed
        case allowedAgents = "vendors"
        case stdioMode = "stdio_mode"
        case allowDaemonStdio = "allow_daemon_stdio"
        case authTier = "auth_tier"
        case brokerID = "broker_id"
        case brokerAlive = "broker_alive"
        case oauthStatus = "oauth_status"
        case globalBy = "global_by"
        case partialGlobalBy = "partial_global_by"
        case savedEnabled = "saved_enabled"
        case globalAgents = "global_agents"
    }
}

extension RepoServerRow {
    /// The row that a catalog server gets when a repo starts to use it.
    public init(_ server: CatalogServerRow, enabled: Bool, exposure: String?) {
        self.init(
            name: server.name, transport: server.transport, stdioMode: server.stdioMode,
            allowDaemonStdio: server.allowDaemonStdio, command: server.command, args: server.args,
            authTier: server.authTier, account: server.account, enabled: enabled, exposure: exposure,
            brokerID: server.brokerID, brokerAlive: server.brokerAlive, killed: server.killed,
            oauthStatus: server.oauthStatus, allowedAgents: server.allowedAgents,
            globalBy: nil, partialGlobalBy: nil, savedEnabled: nil, globalAgents: []
        )
    }
}

public struct OnboardPlan: Codable, Equatable, Sendable {
    public let planSHA256: String
    public let sourcesScanned: [String]
    public let candidates: [OnboardCandidate]
    public let projectHints: [OnboardProjectHint]?
    public let warnings: [String]?

    enum CodingKeys: String, CodingKey {
        case candidates, warnings
        case planSHA256 = "plan_sha256"
        case sourcesScanned = "sources_scanned"
        case projectHints = "project_hints"
    }
}

public struct OnboardCandidate: Codable, Equatable, Identifiable, Sendable {
    public let id: String
    public let name: String
    public let transport: String
    public let url: String?
    public let command: String?
    public let args: [String]?
    public let suggestedAuthTier: String
    public let headerKeys: [String]?
    public let envKeys: [String]?
    public let hasInlineSecrets: Bool
    public let vaultImportable: Bool
    public let importable: Bool
    public let alreadyInCatalog: Bool
    public let skipReason: String?
    /// `skipReason` in words. Nil from an older CLI.
    public let reason: String?
    public let sources: [OnboardSource]

    enum CodingKeys: String, CodingKey {
        case id, name, transport, url, command, args, importable, reason, sources
        case suggestedAuthTier = "suggested_auth_tier"
        case headerKeys = "header_keys"
        case envKeys = "env_keys"
        case hasInlineSecrets = "has_inline_secrets"
        case vaultImportable = "vault_importable"
        case alreadyInCatalog = "already_in_catalog"
        case skipReason = "skip_reason"
    }
}

extension OnboardCandidate {
    /// Why MCPScope cannot import this server, in words for people. Nil when it can.
    public var skipExplanation: String? {
        switch skipReason {
        case nil, "": return nil
        case _ where reason?.isEmpty == false: return reason
        case "already_in_catalog": return "Already in MCPScope."
        case "vendor_managed": return "Each agent signs in to this server itself. MCPScope leaves it alone."
        case "inline_secrets": return "The command contains a key or password. MCPScope does not copy it."
        case "missing_command": return "The entry has no command."
        case "invalid_or_nonportable_paths": return "The entry has a name or path that MCPScope cannot store."
        case "conflicting_credentials": return "Your agents use different keys for this server. Make them the same first."
        default: return "MCPScope cannot add this server."
        }
    }
}

public struct OnboardSource: Codable, Equatable, Sendable {
    public let vendor: String
    public let configPath: String
    public let serverName: String

    enum CodingKeys: String, CodingKey {
        case vendor
        case configPath = "config_path"
        case serverName = "server_name"
    }
}

public struct OnboardProjectHint: Codable, Equatable, Identifiable, Sendable {
    public var id: String { vendor + ":" + repoPath }
    public let repoPath: String
    public let vendor: String
    public let servers: [String]

    enum CodingKeys: String, CodingKey {
        case vendor, servers
        case repoPath = "repo_path"
    }
}

public struct OnboardApplyResult: Codable, Equatable, Sendable {
    public let dryRun: Bool
    public let planSHA256: String
    public let backupID: String?
    public let importedServers: [String]
    public let vaultedServers: [String]
    public let skippedServers: [String]
    public let prunedGlobal: [String]
    public let warnings: [String]?

    enum CodingKeys: String, CodingKey {
        case warnings
        case dryRun = "dry_run"
        case planSHA256 = "plan_sha256"
        case backupID = "backup_id"
        case importedServers = "imported_servers"
        case vaultedServers = "vaulted_servers"
        case skippedServers = "skipped_servers"
        case prunedGlobal = "pruned_global"
    }
}

public struct ScanReport: Codable, Equatable, Sendable {
    public let rootsScanned: [String]
    public let skippedDirs: Int
    public let configs: [DiscoveredConfig]
    public let globalConfigs: [DiscoveredConfig]?
    public let warnings: [String]?

    enum CodingKeys: String, CodingKey {
        case rootsScanned = "roots_scanned"
        case skippedDirs = "skipped_dirs"
        case configs, warnings
        case globalConfigs = "global_configs"
    }
}

public struct DiscoveredConfig: Codable, Equatable, Identifiable, Sendable {
    public var id: String { configPath }
    public let repoRoot: String
    public let configPath: String
    public let format: String
    public let sha256: String
    public let isSymlink: Bool
    public let symlinkTarget: String?
    public let gitTracked: Bool?
    public let foreignManager: String?
    public let containsSecrets: Bool
    public let hasSecretRefs: Bool?
    public let servers: [DiscoveredServer]
    public let parseError: String?
    /// Like `RepoAudit.gitRoot` and `RepoAudit.mainWorktree`, for `repoRoot`.
    public let gitRoot: String?
    public let mainWorktree: String?

    enum CodingKeys: String, CodingKey {
        case format, sha256, servers
        case gitRoot = "git_root"
        case mainWorktree = "main_worktree"
        case repoRoot = "repo_root"
        case configPath = "config_path"
        case isSymlink = "is_symlink"
        case symlinkTarget = "symlink_target"
        case gitTracked = "git_tracked"
        case foreignManager = "foreign_manager"
        case containsSecrets = "contains_secrets"
        case hasSecretRefs = "has_secret_refs"
        case parseError = "parse_error"
    }
}

public struct DiscoveredServer: Codable, Equatable, Identifiable, Sendable {
    public var id: String { name }
    public let name: String
    public let transport: String
    public let url: String?
    public let command: String?
    public let args: [String]?
    public let disabled: Bool?
    public let alreadyBrokered: Bool?
    public let hasInlineSecrets: Bool
    public let hasSecretRefs: Bool?
    public let envKeys: [String]?
    public let headerKeys: [String]?
    public let suggestedAuthTier: String

    enum CodingKeys: String, CodingKey {
        case name, transport, url, command, args, disabled
        case alreadyBrokered = "already_brokered"
        case hasInlineSecrets = "has_inline_secrets"
        case hasSecretRefs = "has_secret_refs"
        case envKeys = "env_keys"
        case headerKeys = "header_keys"
        case suggestedAuthTier = "suggested_auth_tier"
    }
}

public struct AuditReport: Codable, Equatable, Sendable {
    public let timestamp: String
    public let repos: [RepoAudit]
    public let conflicts: [ShadowConflict]
    public let summary: AuditSummary
}

public struct AuditSummary: Codable, Equatable, Sendable {
    public let globalSources: Int
    public let reposAudited: Int
    public let criticalCount: Int
    public let warningCount: Int
    public let directRemoteHits: Int

    enum CodingKeys: String, CodingKey {
        case globalSources = "global_sources"
        case reposAudited = "repos_audited"
        case criticalCount = "critical_count"
        case warningCount = "warning_count"
        case directRemoteHits = "direct_remote_hits"
    }
}

public struct RepoAudit: Codable, Equatable, Identifiable, Sendable {
    public var id: String { repoPath }
    public let repoPath: String
    public let slug: String
    public let inManifest: Bool
    public let migrationState: String
    public let canAdoptSafe: Bool
    public let requiresTakeover: Bool
    public let recommendedAction: String
    public let explanation: String
    public let planSHA256: String
    /// Every config file that the check has read for this repo.
    public let sources: [AuditSource]
    public let conflicts: [ShadowConflict]
    public let worktreeOf: String?
    /// The working tree that holds the folder, and the main one of its repository. The main one is the folder
    /// to connect. Both are empty outside Git, and nil when an older CLI does not say.
    public let gitRoot: String?
    public let mainWorktree: String?

    enum CodingKeys: String, CodingKey {
        case slug, explanation, sources, conflicts
        case gitRoot = "git_root"
        case mainWorktree = "main_worktree"
        case repoPath = "repo_path"
        case inManifest = "in_manifest"
        case migrationState = "migration_state"
        case canAdoptSafe = "can_adopt_safe"
        case requiresTakeover = "requires_takeover"
        case recommendedAction = "recommended_action"
        case worktreeOf = "worktree_of"
        case planSHA256 = "plan_sha256"
    }
}

/// One config file of a repo, or a part of a global one that belongs to the repo.
public struct AuditSource: Codable, Equatable, Sendable {
    /// `repo`, `worktree` or `claude_project`, which is Claude Code's own entry for the folder.
    public let scope: String
    public let vendor: String
    public let configPath: String
    public let gitTracked: Bool
    public let parseError: String?
    public let servers: [AuditedServer]

    enum CodingKeys: String, CodingKey {
        case scope, vendor, servers
        case configPath = "config_path"
        case gitTracked = "git_tracked"
        case parseError = "parse_error"
    }
}

public struct AuditedServer: Codable, Equatable, Sendable {
    public let name: String
    public let transport: String
    /// The entry points at MCPScope already.
    public let routesThroughProxy: Bool
    public let disabled: Bool?
    /// A key or a password stands in the file.
    public let hasInlineSecrets: Bool
    /// The entry names a place that holds the key.
    public let hasSecretRefs: Bool?
    public let suggestedAuthTier: String
    /// A stronger file of the same agent replaces this entry.
    public let overridden: Bool?

    enum CodingKeys: String, CodingKey {
        case name, transport, disabled, overridden
        case routesThroughProxy = "routes_through_proxy"
        case hasInlineSecrets = "has_inline_secrets"
        case hasSecretRefs = "has_secret_refs"
        case suggestedAuthTier = "suggested_auth_tier"
    }
}

public struct ShadowConflict: Codable, Equatable, Identifiable, Sendable {
    public var id: String { code + ":" + (server ?? "") + ":" + message }
    public let severity: String
    public let code: String
    public let vendor: String
    public let server: String?
    /// The name of the same server in MCPScope or in the repo, when it is another one.
    public let matchedServer: String?
    public let globalConfigPath: String?
    public let repoConfigPath: String?
    /// The folder of the repository that this is about.
    public let repoPath: String?
    public let message: String
    public let remediation: String?

    enum CodingKeys: String, CodingKey {
        case severity, code, vendor, server, message, remediation
        case repoPath = "repo_path"
        case matchedServer = "matched_server"
        case globalConfigPath = "global_config_path"
        case repoConfigPath = "repo_config_path"
    }
}

/// An effect beyond the adopted repo that the user must accept by name.
public struct AdoptRisk: Codable, Equatable, Sendable {
    public let code: String
    public let message: String
}

public struct AdoptResult: Codable, Equatable, Sendable {
    public let mode: String
    public let slug: String
    public let repoPath: String
    public let planSHA256: String
    public let backupID: String?
    public let adoptedServers: [String]
    public let preservedDirect: [String]?
    public let skippedSecretServers: [String]?
    public let prunedGlobal: [String]?
    public let risks: [AdoptRisk]?
    /// The agents that get the servers. When the user has chosen none, these are the ones that the CLI proposes.
    public let agents: [String]?
    /// The agents that get no servers, because Git shares their file or would see the access token in it. This is never
    /// Claude Code, which has another way.
    public let skippedAgents: [FileNote]?
    /// The files that still have entries for an agent that the user has taken out.
    public let leftFiles: [FileNote]?
    /// The files that stop the change, see `BlockedFiles`.
    public let blockedFiles: [FileNote]?
    /// The folder to connect instead, see `WrongFolder`.
    public let usePath: String?
    /// What else happens, in a sentence each, such as a setting of a server that MCPScope does not keep.
    public let notes: [String]?
    private let trust: String?
    /// Whether Codex uses the new settings. Nil when it is not one of the agents, and from a CLI that does not say.
    public var codexTrust: CodexTrust? { trust.flatMap(CodexTrust.init) }

    enum CodingKeys: String, CodingKey {
        case mode, slug, risks, agents, notes
        case trust = "codex_trust"
        case repoPath = "repo_path"
        case planSHA256 = "plan_sha256"
        case backupID = "backup_id"
        case skippedAgents = "skipped_agents"
        case leftFiles = "left_files"
        case blockedFiles = "blocked_files"
        case usePath = "use_path"
        case adoptedServers = "adopted_servers"
        case preservedDirect = "preserved_direct"
        case skippedSecretServers = "skipped_secret_servers"
        case prunedGlobal = "pruned_global"
    }
}

public struct RestoreResult: Codable, Equatable, Sendable {
    public let backupID: String
    public let restoredItems: [String]
    public let removedPaths: [String]
    /// A sentence for everything that did not go back, for example a server that another repo uses now.
    public let skipped: [String]
    /// The backup from before the restore. Nil from a CLI that makes none.
    public let undoBackupID: String?

    enum CodingKeys: String, CodingKey {
        case skipped
        case backupID = "backup_id"
        case restoredItems = "restored_items"
        case removedPaths = "removed_paths"
        case undoBackupID = "undo_backup_id"
    }
}

public struct VerifyReport: Codable, Equatable, Sendable {
    public let ok: Bool
    public let verdict: String
    public let repoSlug: String
    public let server: String
    public let expectedEndpoint: String
    public let liveProbe: MCPProbeResult?
    public let killTest: KillTestResult?
    public let failures: [String]
    public let warnings: [String]
    /// What is behind those failures and warnings that come from the config files. The `message` of each one
    /// also stands in `failures` or `warnings`. Nil from an older CLI.
    public let conflicts: [ShadowConflict]?

    enum CodingKeys: String, CodingKey {
        case ok, verdict, server, failures, warnings, conflicts
        case repoSlug = "repo_slug"
        case expectedEndpoint = "expected_endpoint"
        case liveProbe = "live_probe"
        case killTest = "kill_test"
    }
}

public struct MCPProbeResult: Codable, Equatable, Sendable {
    public let endpoint: String
    public let httpStatus: Int
    public let instanceHeader: String?
    public let serverInfoName: String?
    public let upstreamToolCount: Int
    public let gatewayServerPresent: Bool?
    public let cacheHeader: String?
    public let latencyMS: Int64
    public let error: String?

    enum CodingKeys: String, CodingKey {
        case endpoint, error
        case httpStatus = "http_status"
        case instanceHeader = "instance_header"
        case serverInfoName = "server_info_name"
        case upstreamToolCount = "upstream_tool_count"
        case gatewayServerPresent = "gateway_server_present"
        case cacheHeader = "cache_header"
        case latencyMS = "latency_ms"
    }
}

public struct KillTestResult: Codable, Equatable, Sendable {
    public let attempted: Bool
    public let passed: Bool
    public let toolsBeforeKill: Int
    public let toolsWhileKilled: Int
    public let toolsAfterRestore: Int
    public let restoredEnabled: Bool
    public let detail: String

    enum CodingKeys: String, CodingKey {
        case attempted, passed, detail
        case toolsBeforeKill = "tools_before_kill"
        case toolsWhileKilled = "tools_while_killed"
        case toolsAfterRestore = "tools_after_restore"
        case restoredEnabled = "restored_enabled"
    }
}

public struct DoctorReport: Codable, Equatable, Sendable {
    public let ok: Bool
    public var checks: [DoctorCheck]
}

public struct DoctorCheck: Codable, Equatable, Identifiable, Sendable {
    public enum Result: Sendable {
        case ok, warning, failure
    }

    public var id: String {
        // Every stopped change has the same detail. Its message names the folder and its advice names the backup.
        if name == "change.stopped" { return "\(name):\(detail):\(message ?? ""):\(remediation ?? "")" }
        return name + ":" + detail
    }
    public let name: String
    public let status: String
    /// What the check found, and often the command that repairs it.
    public let detail: String
    /// The same in a sentence for people. Nil from an older CLI.
    public let message: String?
    /// What a person can do about it. It can name a command.
    public let remediation: String?

    public var result: Result {
        switch status {
        case "ok": return .ok
        case "fail": return .failure
        default: return .warning
        }
    }
    /// What was checked, in words for people.
    public var title: String {
        switch name {
        case "manifest.validate": return "List of servers and repositories"
        case "broker.config": return "Address of the service"
        case "broker.health": return "Service"
        case "service.program": return "Program of the service"
        case "vault.open", "vault.save": return "Key store"
        case "broker.servers": return "Servers in the service"
        case "change.stopped": return "A change did not finish"
        case "render.drift": return "Config files of the repositories"
        case "render.lost": return "Your own servers in the config files"
        case "render.left": return "Config files of folders that are not connected"
        case "render.published": return "Config files in npm packages"
        case "render.two_writers": return "Another MCPScope"
        case "codex.trust": return "Codex trusts the repositories"
        case "codex.servers": return "Servers in the settings of Codex"
        case "codex.start": return "Start of Codex"
        case "claude.needs_auth_cache": return "Sign-in state that Claude Code remembers"
        case "t3code.servers": return "T3 Code"
        // Only a newer CLI knows it.
        default: return server ?? "Another check"
        }
    }
    /// The catalog server that the check is about.
    public var server: String? {
        let prefix = "broker.server."
        return name.hasPrefix(prefix) ? String(name.dropFirst(prefix.count)) : nil
    }
}

public struct ToggleResult: Codable, Equatable, Sendable {
    public let repo: String
    public let server: String
    public let enabled: Bool
    public let exposure: String?
    public let appliesTo: String
    /// The files written or kept for this switch. Nil when no render ran, and from an older CLI.
    public let render: ConfigFilesReport?
    /// Why a config file does not have the switch yet, although the settings do.
    public let outdated: String?
    /// Why the service does not have the saved switch yet.
    public let problem: String?

    enum CodingKeys: String, CodingKey {
        case repo, server, enabled, exposure, render, outdated, problem
        case appliesTo = "applies_to"
    }
}

public struct KillResult: Codable, Equatable, Sendable {
    public let server: String
    public let killed: Bool
    public let transport: String
}

public struct SyncResult: Codable, Equatable, Sendable {
    public let created: [String]
    public let skipped: [String]
    public let errors: [String]?
}

public struct ClearCacheResult: Codable, Equatable, Sendable {
    public let cleared: Int
}

public struct MigrateHomeResult: Codable, Equatable, Sendable {
    public let dryRun: Bool
    public let homeDir: String
    public let backupID: String?
    public let migratedFiles: [String]
    public let cleanedLegacyStubs: [String]
    public let skipped: [String]
    public let alreadyMigrated: Bool

    enum CodingKeys: String, CodingKey {
        case skipped
        case dryRun = "dry_run"
        case homeDir = "home_dir"
        case backupID = "backup_id"
        case migratedFiles = "migrated_files"
        case cleanedLegacyStubs = "cleaned_legacy_stubs"
        case alreadyMigrated = "already_migrated"
    }
}

/// The start of a browser sign-in. The daemon finishes it when the browser comes back.
public struct LoginStart: Codable, Equatable, Sendable {
    public let authURL: String?
    /// False when the daemon could not open the browser. Then somebody must open `authURL`.
    public let browserOpened: Bool?
    /// The server lets everybody in, so there is no page to open.
    public var isNotNeeded: Bool { signIn == "not_needed" }
    private let signIn: String?
    /// What such a server refused in the last hour all the same.
    public let refusedCall: RefusedCall?

    public init(authURL: String? = nil, browserOpened: Bool? = nil) {
        (self.authURL, self.browserOpened) = (authURL, browserOpened)
        (signIn, refusedCall) = (nil, nil)
    }

    enum CodingKeys: String, CodingKey {
        case authURL = "auth_url"
        case browserOpened = "browser_opened"
        case signIn = "sign_in"
        case refusedCall = "refused_call"
    }
}

/// A request of an agent that a server refused, although it shows its tools to everybody.
public struct RefusedCall: Codable, Equatable, Sendable {
    public let method: String
    /// Nil when the request was no call of a tool.
    public let tool: String?
    public let httpStatus: Int
    /// Somebody can sign in at this server.
    public let offersSignIn: Bool

    enum CodingKeys: String, CodingKey {
        case method, tool
        case httpStatus = "http_status"
        case offersSignIn = "offers_sign_in"
    }
}

/// The versions of the parts of MCPScope on this Mac. A part that is not there has no version.
public struct VersionInfo: Codable, Equatable, Sendable {
    public let cliVersion: String?
    public let cliCommit: String?
    public let cliPath: String?
    /// Nil when the service does not answer.
    public let daemonVersion: String?
    public let daemonCommit: String?
    /// The running service is not from the same build as the CLI.
    public let isDaemonOutdated: Bool
    /// The app in the Applications folder. It can be another copy than the one that runs.
    public let appVersion: String?
    public let appPath: String?
    public let isAppOutdated: Bool

    enum CodingKeys: String, CodingKey {
        case cliVersion = "cli_version"
        case cliCommit = "cli_commit"
        case cliPath = "cli_path"
        case daemonVersion = "daemon_version"
        case daemonCommit = "daemon_commit"
        case isDaemonOutdated = "daemon_outdated"
        case appVersion = "app_version"
        case appPath = "app_path"
        case isAppOutdated = "app_outdated"
    }

    public init(from decoder: Decoder) throws {
        let c = try decoder.container(keyedBy: CodingKeys.self)
        func text(_ key: CodingKeys) throws -> String? {
            try c.decodeIfPresent(String.self, forKey: key).flatMap { $0.isEmpty ? nil : $0 }
        }
        cliVersion = try text(.cliVersion)
        cliCommit = try text(.cliCommit)
        cliPath = try text(.cliPath)
        daemonVersion = try text(.daemonVersion)
        daemonCommit = try text(.daemonCommit)
        isDaemonOutdated = try c.decodeIfPresent(Bool.self, forKey: .isDaemonOutdated) ?? false
        appVersion = try text(.appVersion)
        appPath = try text(.appPath)
        isAppOutdated = try c.decodeIfPresent(Bool.self, forKey: .isAppOutdated) ?? false
    }
}
