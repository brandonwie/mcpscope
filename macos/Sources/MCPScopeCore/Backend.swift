import Foundation

public typealias CLILinkStatus = CLIRunner.CLILinkStatus

/// Everything the app asks of MCPScope.
///
/// `CLIRunner` answers with the command line tool. Tests, previews and snapshots answer from
/// memory: conform to `PartialBackend` and write only the commands they use.
public protocol Backend: Sendable {
    // MARK: State

    func status() async throws -> StatusSnapshot
    /// Creates an empty manifest when there is none.
    func ensureInitialized() async throws
    /// Reports changes until the reader stops. `unsupported` ends the stream.
    func events() -> AsyncStream<StreamEvent>
    /// The last requests, oldest first.
    func activity() async throws -> [ActivityEvent]
    func version() async throws -> VersionInfo
    func doctor() async throws -> DoctorReport
    /// Which config files are out of date, and which ones MCPScope may not write.
    func checkConfigFiles() async throws -> ConfigFilesReport
    /// Makes the service read its list of servers again.
    func syncBroker() async throws -> SyncResult
    /// The saved backups, newest first.
    func backups() async throws -> [BackupRecord]

    // MARK: Servers

    func toggle(repo: String, server: String, enabled: Bool, exposure: String?, approveStdio: Bool) async throws -> ToggleResult
    func setDefault(server: String, enabled: Bool) async throws -> ToggleResult
    func inheritServer(repo: String, server: String) async throws -> ToggleResult
    func setKill(server: String, killed: Bool) async throws -> KillResult
    /// `server` is the name in the catalog, as in every command. The tool also knows the broker ID, but it looks for a name
    /// first, and the ID of one server can be the name of another.
    func loginBroker(server: String) async throws -> LoginStart
    func logoutBroker(server: String) async throws
    func verify(repo: String, server: String, killTest: Bool) async throws -> VerifyReport
    func clearCache(server: String?) async throws -> ClearCacheResult
    func setTier2Cache(enabled: Bool) async throws -> CacheStats

    // MARK: Repositories

    func scan(rootPath: String, depth: Int) async throws -> ScanReport
    func audit(repoPath: String?) async throws -> AuditReport
    /// `agents` are IDs from `Agent.connectable`. An empty list leaves the choice to the CLI.
    func adopt(repoPath: String, agents: [String], fromConfig: String?, planSHA: String?, claudeLocalFallback: Bool,
               takeoverForeign: Bool, pruneGlobal: Bool, shadowOnly: Bool, confirm: [String],
               dryRun: Bool) async throws -> AdoptResult
    func removeRepo(slug: String, clean: Bool) async throws -> RemoveRepoResult
    /// Writes the config files of all repos and their worktrees again. The report names each file that MCPScope has
    /// written, and each one that it has left alone.
    func renderAll() async throws -> ConfigFilesReport
    /// Writes the config files of one repo and its worktrees again.
    func render(repo: String) async throws -> ConfigFilesReport
    /// Lets Codex use all settings in this folder of a connected repo. Until it trusts the folder, it ignores them.
    func trustCodex(repoPath: String) async throws -> TrustResult
    func restore(backupID: String) async throws -> RestoreResult

    // MARK: Managing

    func addServer(_ server: NewServer) async throws
    func removeServer(name: String) async throws -> RemoveServerResult
    /// Turns the server off in the repo and takes it off the repo's list.
    func takeOff(server: String, repo: String) async throws -> ToggleResult
    func setAgents(repo: String, agents: [String]) async throws -> AgentsResult
    /// Takes back the permission to run the command of a local server.
    func disallow(server: String) async throws -> DisallowResult
    /// Saves a key for this header in the vault. It may take the place of a sign-in only when the user has agreed to that.
    func storeKey(server: String, header: String, key: String, replacesSignIn: Bool) async throws
    /// Deletes the keys of a server. A sign-in that a key has replaced comes back.
    func removeKeys(of server: String) async throws
    func deleteBackups(ids: [String], accepting: [String: [String]]) async throws -> DeleteBackupsResult

    // MARK: Import and setup

    func onboardPlan() async throws -> OnboardPlan
    func onboardApply(planSHA: String, servers: [String], vaultHeaders: Bool, pruneGlobal: Bool) async throws -> OnboardApplyResult
    func migrateHome(dryRun: Bool) async throws -> MigrateHomeResult
    func serviceStatus() async throws -> ServiceStatus
    func installService() async throws -> ServiceStatus
    func uninstallService() async throws -> ServiceStatus
    func restartService() async throws -> ServiceStatus
    func cliLinkStatus() async -> CLILinkStatus
    func installCLILink() async throws
    func uninstallCLILink() async throws
}

/// A backend for tests, previews and snapshots. Each command that the conforming type does not
/// write throws `unavailable`, and the event stream reports `unsupported`.
///
/// `CLIRunner` conforms to `Backend` itself, so the compiler still finds a command that it lacks.
public protocol PartialBackend: Backend {
    var unavailable: any Error { get }
}

public struct CommandUnavailable: LocalizedError {
    public var errorDescription: String? { "This command is not available here." }
    public init() {}
}

/// Answers every command with the same error. The app uses it when it cannot find the CLI, so that
/// the window opens and says why nothing works.
public struct UnavailableBackend: PartialBackend {
    public let unavailable: any Error
    public init(_ error: any Error) { unavailable = error }
}

extension PartialBackend {
    public var unavailable: any Error { CommandUnavailable() }

    public func status() async throws -> StatusSnapshot { throw unavailable }
    public func ensureInitialized() async throws { throw unavailable }
    public func events() -> AsyncStream<StreamEvent> {
        AsyncStream { $0.yield(.unsupported); $0.finish() }
    }
    public func activity() async throws -> [ActivityEvent] { throw unavailable }
    public func version() async throws -> VersionInfo { throw unavailable }
    public func doctor() async throws -> DoctorReport { throw unavailable }
    public func checkConfigFiles() async throws -> ConfigFilesReport { throw unavailable }
    public func syncBroker() async throws -> SyncResult { throw unavailable }
    public func backups() async throws -> [BackupRecord] { throw unavailable }

    public func toggle(repo: String, server: String, enabled: Bool, exposure: String?,
                       approveStdio: Bool) async throws -> ToggleResult { throw unavailable }
    public func setDefault(server: String, enabled: Bool) async throws -> ToggleResult { throw unavailable }
    public func inheritServer(repo: String, server: String) async throws -> ToggleResult { throw unavailable }
    public func setKill(server: String, killed: Bool) async throws -> KillResult { throw unavailable }
    public func loginBroker(server: String) async throws -> LoginStart { throw unavailable }
    public func logoutBroker(server: String) async throws { throw unavailable }
    public func verify(repo: String, server: String, killTest: Bool) async throws -> VerifyReport { throw unavailable }
    public func clearCache(server: String?) async throws -> ClearCacheResult { throw unavailable }
    public func setTier2Cache(enabled: Bool) async throws -> CacheStats { throw unavailable }

    public func scan(rootPath: String, depth: Int) async throws -> ScanReport { throw unavailable }
    public func audit(repoPath: String?) async throws -> AuditReport { throw unavailable }
    public func adopt(repoPath: String, agents: [String], fromConfig: String?, planSHA: String?, claudeLocalFallback: Bool,
                      takeoverForeign: Bool, pruneGlobal: Bool, shadowOnly: Bool, confirm: [String],
                      dryRun: Bool) async throws -> AdoptResult { throw unavailable }
    public func removeRepo(slug: String, clean: Bool) async throws -> RemoveRepoResult { throw unavailable }
    public func renderAll() async throws -> ConfigFilesReport { throw unavailable }
    public func render(repo: String) async throws -> ConfigFilesReport { throw unavailable }
    public func trustCodex(repoPath: String) async throws -> TrustResult { throw unavailable }
    public func restore(backupID: String) async throws -> RestoreResult { throw unavailable }

    public func addServer(_ server: NewServer) async throws { throw unavailable }
    public func removeServer(name: String) async throws -> RemoveServerResult { throw unavailable }
    public func takeOff(server: String, repo: String) async throws -> ToggleResult { throw unavailable }
    public func setAgents(repo: String, agents: [String]) async throws -> AgentsResult { throw unavailable }
    public func disallow(server: String) async throws -> DisallowResult { throw unavailable }
    public func storeKey(server: String, header: String, key: String, replacesSignIn: Bool) async throws { throw unavailable }
    public func removeKeys(of server: String) async throws { throw unavailable }
    public func deleteBackups(ids: [String], accepting: [String: [String]]) async throws -> DeleteBackupsResult { throw unavailable }

    public func onboardPlan() async throws -> OnboardPlan { throw unavailable }
    public func onboardApply(planSHA: String, servers: [String], vaultHeaders: Bool,
                             pruneGlobal: Bool) async throws -> OnboardApplyResult { throw unavailable }
    public func migrateHome(dryRun: Bool) async throws -> MigrateHomeResult { throw unavailable }
    public func serviceStatus() async throws -> ServiceStatus { throw unavailable }
    public func installService() async throws -> ServiceStatus { throw unavailable }
    public func uninstallService() async throws -> ServiceStatus { throw unavailable }
    public func restartService() async throws -> ServiceStatus { throw unavailable }
    public func cliLinkStatus() async -> CLILinkStatus {
        CLILinkStatus(linkPath: "", targetPath: "", installed: false, conflict: false, inShellPath: false)
    }
    public func installCLILink() async throws { throw unavailable }
    public func uninstallCLILink() async throws { throw unavailable }
}
