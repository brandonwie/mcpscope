import Foundation

public struct CacheStats: Codable, Sendable {
    public let entries: Int
    public let maxEntries: Int
    public let hits: Int64
    public let misses: Int64
    public let coalesced: Int64
    public let shadowHits: Int64
    public let invalidations: Int64
    public let bytesSaved: Int64
    public let tier2Enabled: Bool

    enum CodingKeys: String, CodingKey {
        case entries, hits, misses, coalesced, invalidations
        case maxEntries = "max_entries"
        case shadowHits = "shadow_hits"
        case bytesSaved = "bytes_saved"
        case tier2Enabled = "tier2_enabled"
    }
}

public struct ServiceStatus: Codable, Sendable {
    public let platform: String
    public let label: String
    public let plistPath: String
    public let binaryPath: String
    public let installed: Bool
    public let loaded: Bool
    public let socketAlive: Bool

    enum CodingKeys: String, CodingKey {
        case platform, label, installed, loaded
        case plistPath = "plist_path"
        case binaryPath = "binary_path"
        case socketAlive = "socket_alive"
    }
}

public struct StatusSnapshot: Codable, Sendable {
    public let version: String
    public let manifestPath: String
    public let homeDir: String?
    public let hasLegacyHome: Bool?
    public let brokerReachable: Bool
    public let brokerTransport: String
    public let brokerURL: String
    public let cache: CacheStats?
    public let catalog: [CatalogServerRow]
    public let repos: [RepoRow]

    enum CodingKeys: String, CodingKey {
        case version, cache, catalog, repos
        case manifestPath = "manifest_path"
        case homeDir = "home_dir"
        case hasLegacyHome = "has_legacy_home"
        case brokerReachable = "broker_reachable"
        case brokerTransport = "broker_transport"
        case brokerURL = "broker_url"
    }
}

public struct CatalogServerRow: Codable, Identifiable, Sendable {
    public var id: String { name }
    public var isDaemonProxied: Bool { authTier == "broker" || authTier == "vaulted_header" }
    public let name: String
    public let transport: String
    public let stdioMode: String?
    public let allowDaemonStdio: Bool?
    public let command: String?
    public let args: [String]?
    public var effectiveStdioMode: String { stdioMode ?? (transport == "stdio" ? "shim" : "") }
    public var commandPreview: String {
        ([command].compactMap { $0 } + (args ?? [])).joined(separator: " ")
    }
    public let url: String?
    public let authTier: String
    public let account: String?
    public let brokerID: String?
    public let brokerAlive: Bool
    public let killed: Bool
    public let oauthStatus: String?
    public let toolCount: Int?
    public let readOnlyToolCount: Int?

    enum CodingKeys: String, CodingKey {
        case name, transport, command, args, url, account, killed
        case stdioMode = "stdio_mode"
        case allowDaemonStdio = "allow_daemon_stdio"
        case authTier = "auth_tier"
        case brokerID = "broker_id"
        case brokerAlive = "broker_alive"
        case oauthStatus = "oauth_status"
        case toolCount = "tool_count"
        case readOnlyToolCount = "readonly_tool_count"
    }
}

public struct RepoRow: Codable, Identifiable, Sendable {
    public var id: String { slug }
    public let slug: String
    public let path: String
    public let trackOnly: Bool?
    public let gatewayEnabled: Bool?
    public var isGatewayEnabled: Bool { gatewayEnabled ?? false }
    public let vendors: [String]
    public let servers: [RepoServerRow]

    enum CodingKeys: String, CodingKey {
        case slug, path, vendors, servers
        case trackOnly = "track_only"
        case gatewayEnabled = "gateway_enabled"
    }
}

public struct RepoServerRow: Codable, Identifiable, Sendable {
    public var id: String { name }
    public var isDaemonProxied: Bool { authTier == "broker" || authTier == "vaulted_header" }
    public let name: String
    public let transport: String
    public let stdioMode: String?
    public let allowDaemonStdio: Bool?
    public let command: String?
    public let args: [String]?
    public var effectiveStdioMode: String { stdioMode ?? (transport == "stdio" ? "shim" : "") }
    public var commandPreview: String {
        ([command].compactMap { $0 } + (args ?? [])).joined(separator: " ")
    }
    public let authTier: String
    public let account: String?
    public let enabled: Bool
    public let exposure: String?
    public var isGateway: Bool { exposure == "gateway" }
    public let brokerID: String?
    public let brokerAlive: Bool
    public let killed: Bool
    public let oauthStatus: String?

    enum CodingKeys: String, CodingKey {
        case name, transport, command, args, account, enabled, exposure, killed
        case stdioMode = "stdio_mode"
        case allowDaemonStdio = "allow_daemon_stdio"
        case authTier = "auth_tier"
        case brokerID = "broker_id"
        case brokerAlive = "broker_alive"
        case oauthStatus = "oauth_status"
    }
}

public struct OnboardPlan: Codable, Sendable {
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

public struct OnboardCandidate: Codable, Identifiable, Sendable {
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
    public let sources: [OnboardSource]

    enum CodingKeys: String, CodingKey {
        case id, name, transport, url, command, args, importable, sources
        case suggestedAuthTier = "suggested_auth_tier"
        case headerKeys = "header_keys"
        case envKeys = "env_keys"
        case hasInlineSecrets = "has_inline_secrets"
        case vaultImportable = "vault_importable"
        case alreadyInCatalog = "already_in_catalog"
        case skipReason = "skip_reason"
    }
}

public struct OnboardSource: Codable, Sendable {
    public let vendor: String
    public let configPath: String
    public let serverName: String

    enum CodingKeys: String, CodingKey {
        case vendor
        case configPath = "config_path"
        case serverName = "server_name"
    }
}

public struct OnboardProjectHint: Codable, Identifiable, Sendable {
    public var id: String { vendor + ":" + repoPath }
    public let repoPath: String
    public let vendor: String
    public let servers: [String]

    enum CodingKeys: String, CodingKey {
        case vendor, servers
        case repoPath = "repo_path"
    }
}

public struct OnboardApplyResult: Codable, Sendable {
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

public struct ScanReport: Codable, Sendable {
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

public struct DiscoveredConfig: Codable, Identifiable, Sendable {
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

    enum CodingKeys: String, CodingKey {
        case format, sha256, servers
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

public struct DiscoveredServer: Codable, Identifiable, Sendable {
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

public struct AuditReport: Codable, Sendable {
    public let timestamp: String
    public let repos: [RepoAudit]
    public let conflicts: [ShadowConflict]
    public let summary: AuditSummary
}

public struct AuditSummary: Codable, Sendable {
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

public struct RepoAudit: Codable, Identifiable, Sendable {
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
    public let conflicts: [ShadowConflict]
    public let worktreeOf: String?

    enum CodingKeys: String, CodingKey {
        case slug, explanation, conflicts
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

public struct ShadowConflict: Codable, Identifiable, Sendable {
    public var id: String { code + ":" + (server ?? "") + ":" + message }
    public let severity: String
    public let code: String
    public let vendor: String
    public let server: String?
    public let message: String
    public let remediation: String?
}

/// An effect beyond the adopted repo that the user must accept by name.
public struct AdoptRisk: Codable, Sendable {
    public let code: String
    public let message: String
}

public struct AdoptResult: Codable, Sendable {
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

    enum CodingKeys: String, CodingKey {
        case mode, slug, risks
        case repoPath = "repo_path"
        case planSHA256 = "plan_sha256"
        case backupID = "backup_id"
        case adoptedServers = "adopted_servers"
        case preservedDirect = "preserved_direct"
        case skippedSecretServers = "skipped_secret_servers"
        case prunedGlobal = "pruned_global"
    }
}

public struct RestoreResult: Codable, Sendable {
    public let backupID: String
    public let restoredItems: [String]
    public let removedPaths: [String]

    enum CodingKeys: String, CodingKey {
        case backupID = "backup_id"
        case restoredItems = "restored_items"
        case removedPaths = "removed_paths"
    }
}

public struct VerifyReport: Codable, Sendable {
    public let ok: Bool
    public let verdict: String
    public let repoSlug: String
    public let server: String
    public let expectedEndpoint: String
    public let liveProbe: MCPProbeResult?
    public let killTest: KillTestResult?
    public let failures: [String]
    public let warnings: [String]

    enum CodingKeys: String, CodingKey {
        case ok, verdict, server, failures, warnings
        case repoSlug = "repo_slug"
        case expectedEndpoint = "expected_endpoint"
        case liveProbe = "live_probe"
        case killTest = "kill_test"
    }
}

public struct MCPProbeResult: Codable, Sendable {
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

public struct KillTestResult: Codable, Sendable {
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

public struct DoctorReport: Codable, Sendable {
    public let ok: Bool
    public let checks: [DoctorCheck]
}

public struct DoctorCheck: Codable, Identifiable, Sendable {
    public var id: String { name + ":" + detail }
    public let name: String
    public let status: String
    public let detail: String
}

public struct ToggleResult: Codable, Sendable {
    public let repo: String
    public let server: String
    public let enabled: Bool
    public let exposure: String?
    public let appliesTo: String

    enum CodingKeys: String, CodingKey {
        case repo, server, enabled, exposure
        case appliesTo = "applies_to"
    }
}

public struct KillResult: Codable, Sendable {
    public let server: String
    public let killed: Bool
    public let transport: String
}

public struct SyncResult: Codable, Sendable {
    public let created: [String]
    public let skipped: [String]
    public let errors: [String]?
}

public struct ClearCacheResult: Codable, Sendable {
    public let cleared: Int
}

public struct MigrateHomeResult: Codable, Sendable {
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
