import Foundation

public enum CLIRunnerError: LocalizedError {
    case binaryNotFound
    case executionFailed(code: Int32, stderr: String)
    case decodeFailed(String)
    case timedOut(command: String, seconds: Int)

    public var errorDescription: String? {
        switch self {
        case .binaryNotFound:
            return "MCPScope cannot find its command line tool. Install MCPScope again, or set MCPSCOPE_BIN when you build it yourself. Then quit and reopen MCPScope."
        case let .executionFailed(code, stderr):
            let trimmed = stderr.trimmingCharacters(in: .whitespacesAndNewlines)
            return trimmed.isEmpty ? "The command line tool of MCPScope ended with code \(code)." : trimmed.inWordsOfApp
        case let .decodeFailed(msg):
            return "MCPScope does not understand the answer of its command line tool: \(msg)"
        case let .timedOut(command, seconds):
            return "The command mcpscope \(command) did not finish within \(seconds) seconds, so MCPScope stopped it."
        }
    }
}

/// Runs the `mcpscope` command line tool and decodes its JSON. This is the app's only way to
/// read or change anything, so the app and the CLI always agree.
///
/// A name, a path, an address or any other word that a person or a file has chosen stands behind `--`, after all flags.
/// Anywhere else, a header with the name `-h` would ask for the help of the command, which ends well and changes nothing.
public struct CLIRunner: Sendable {
    public let binaryURL: URL
    public let manifestPath: String?

    public init(binaryURL: URL? = nil, manifestPath: String? = nil) throws {
        if let explicit = binaryURL {
            self.binaryURL = explicit
        } else if let found = Self.locateBinary() {
            self.binaryURL = found
        } else {
            throw CLIRunnerError.binaryNotFound
        }
        self.manifestPath = manifestPath ?? ProcessInfo.processInfo.environment["MCPSCOPE_MANIFEST"]
    }

    public static func locateBinary() -> URL? {
        let fm = FileManager.default
        if let envBin = ProcessInfo.processInfo.environment["MCPSCOPE_BIN"],
           !envBin.isEmpty,
           fm.isExecutableFile(atPath: envBin) {
            return URL(fileURLWithPath: envBin)
        }
        let bundled = Bundle.main.bundleURL
            .appendingPathComponent("Contents/Helpers/mcpscope")
        if fm.isExecutableFile(atPath: bundled.path) {
            return bundled
        }
        let home = fm.homeDirectoryForCurrentUser.path
        let candidates = [
            "/opt/homebrew/bin/mcpscope",
            "/usr/local/bin/mcpscope",
            "\(home)/.local/bin/mcpscope",
            "\(home)/go/bin/mcpscope",
        ]
        for path in candidates where fm.isExecutableFile(atPath: path) {
            return URL(fileURLWithPath: path)
        }
        return nil
    }

    public struct CLILinkStatus: Sendable, Equatable {
        public let linkPath: String
        public let targetPath: String
        public var installed: Bool
        public let conflict: Bool
        public let inShellPath: Bool
        /// Another copy of MCPScope that the command starts now. Installing replaces the link to it.
        public let otherCopy: String?

        public init(linkPath: String, targetPath: String, installed: Bool, conflict: Bool, inShellPath: Bool,
                    otherCopy: String? = nil) {
            self.linkPath = linkPath
            self.targetPath = targetPath
            self.installed = installed
            self.conflict = conflict
            self.inShellPath = inShellPath
            self.otherCopy = otherCopy
        }
    }

    public static func cliLinkStatus(for binaryURL: URL, homeDir: String? = nil, pathEnv: String? = nil) -> CLILinkStatus {
        let fm = FileManager.default
        let home = homeDir ?? fm.homeDirectoryForCurrentUser.path
        let resolvedTarget = binaryURL.resolvingSymlinksInPath().path
        let defaultLink = "\(home)/.local/bin/mcpscope"
        let probeLinks = [defaultLink, "/opt/homebrew/bin/mcpscope", "/usr/local/bin/mcpscope"]

        for candidate in probeLinks {
            if let dest = try? fm.destinationOfSymbolicLink(atPath: candidate) {
                let resolved = URL(fileURLWithPath: dest, relativeTo: URL(fileURLWithPath: candidate).deletingLastPathComponent())
                    .standardizedFileURL.resolvingSymlinksInPath().path
                if resolved == resolvedTarget {
                    return CLILinkStatus(
                        linkPath: candidate,
                        targetPath: binaryURL.path,
                        installed: true,
                        conflict: false,
                        inShellPath: isDirectoryInUserPath(URL(fileURLWithPath: candidate).deletingLastPathComponent().path, home: home, pathEnv: pathEnv)
                    )
                }
            }
        }

        // A file and a link to another program stay. A link to another copy of MCPScope can be replaced.
        let dest = try? fm.destinationOfSymbolicLink(atPath: defaultLink)
        let isCopy = dest?.contains("mcpscope") == true
        let leadsSomewhere = fm.fileExists(atPath: defaultLink)
        return CLILinkStatus(
            linkPath: defaultLink,
            targetPath: binaryURL.path,
            installed: false,
            conflict: dest == nil ? leadsSomewhere : !isCopy,
            inShellPath: isDirectoryInUserPath("\(home)/.local/bin", home: home, pathEnv: pathEnv),
            otherCopy: isCopy && leadsSomewhere ? dest : nil
        )
    }

    public static func installCLILink(binaryURL: URL, at linkPath: String) throws {
        let fm = FileManager.default
        let dir = URL(fileURLWithPath: linkPath).deletingLastPathComponent().path
        try fm.createDirectory(atPath: dir, withIntermediateDirectories: true)

        if let existingDest = try? fm.destinationOfSymbolicLink(atPath: linkPath) {
            guard existingDest.contains("mcpscope") else {
                throw CLIRunnerError.executionFailed(code: 1, stderr: "Refusing to overwrite unrelated symlink at \(linkPath) -> \(existingDest)")
            }
            try fm.removeItem(atPath: linkPath)
        } else if fm.fileExists(atPath: linkPath) {
            throw CLIRunnerError.executionFailed(code: 1, stderr: "Refusing to overwrite existing file at \(linkPath)")
        }

        try fm.createSymbolicLink(atPath: linkPath, withDestinationPath: binaryURL.path)
    }

    public static func uninstallCLILink(binaryURL: URL, at linkPath: String) throws {
        let fm = FileManager.default
        guard let existingDest = try? fm.destinationOfSymbolicLink(atPath: linkPath) else {
            return
        }
        let resolved = URL(fileURLWithPath: existingDest, relativeTo: URL(fileURLWithPath: linkPath).deletingLastPathComponent())
            .standardizedFileURL.resolvingSymlinksInPath().path
        guard resolved == binaryURL.resolvingSymlinksInPath().path || existingDest.contains("mcpscope") else {
            throw CLIRunnerError.executionFailed(code: 1, stderr: "Refusing to remove unrelated symlink at \(linkPath)")
        }
        try fm.removeItem(atPath: linkPath)
    }

    private static func isDirectoryInUserPath(_ dir: String, home: String, pathEnv: String?) -> Bool {
        let envPath = pathEnv ?? ProcessInfo.processInfo.environment["PATH"] ?? ""
        let cleanDir = URL(fileURLWithPath: dir).standardizedFileURL.path
        let entries = envPath.split(separator: ":").map { URL(fileURLWithPath: String($0)).standardizedFileURL.path }
        if entries.contains(cleanDir) {
            return true
        }
        // GUI-launched macOS apps inherit launchd's minimal PATH, so check common shell rc files too.
        if cleanDir == "\(home)/.local/bin" {
            for rc in [".zshrc", ".zprofile", ".bashrc", ".bash_profile"] {
                if let text = try? String(contentsOfFile: "\(home)/\(rc)", encoding: .utf8),
                   text.contains(".local/bin") {
                    return true
                }
            }
        }
        return false
    }

    func manifestArgs() -> [String] {
        guard let mp = manifestPath, !mp.isEmpty else { return [] }
        return ["--manifest", mp]
    }

    /// The time limit of a command that looks through many folders or changes files. A command
    /// that only reads the state gets the default of `runRaw`.
    static let longLimit: Duration = .seconds(120)
    /// How long a command that changes something may still work after its limit. The test of a pause must turn the server on
    /// again, and it tries that for ten seconds.
    static let timeToEndWell: Duration = .seconds(12)

    /// Runs a command to its end and returns its stdout. The command is stopped when `timeout`
    /// is over or when the calling task is cancelled. It then has the time of `grace` to put things in order.
    public func runRaw(_ args: [String], input: String? = nil, timeout: Duration = .seconds(30),
                       grace: Duration = .seconds(2)) async throws -> Data {
        let exit = try await run(args, input: input, timeout: timeout, grace: grace)
        guard exit.status == 0 else { throw failure(exit) }
        return exit.stdout
    }

    private func failure(_ exit: ChildProcess.Exit) -> CLIRunnerError {
        .executionFailed(code: exit.status, stderr: String(decoding: exit.stderr, as: UTF8.self))
    }

    /// The same, also when the command fails.
    private func run(_ args: [String], input: String? = nil, timeout: Duration, grace: Duration) async throws -> ChildProcess.Exit {
        try Task.checkCancellation()
        let child = ChildProcess(binaryURL, args, text: input.map { Data($0.utf8) })
        try child.start()
        child.stop(after: timeout, isTimeout: true, grace: grace)
        let exit = await withTaskCancellationHandler {
            await child.wait()
        } onCancel: {
            child.stop(grace: grace)
        }
        try Task.checkCancellation()
        if exit.timedOut {
            let command = args.prefix { !$0.hasPrefix("-") }.prefix(2).joined(separator: " ")
            throw CLIRunnerError.timedOut(command: command, seconds: Int(timeout.seconds.rounded(.up)))
        }
        return exit
    }

    public func runJSON<T: Decodable>(_ args: [String], timeout: Duration = .seconds(30)) async throws -> T {
        try decode(await runRaw(args, timeout: timeout))
    }

    /// The same for a command that prints its report also when it ends with an error.
    func runReport<T: Report>(_ args: [String], timeout: Duration = .seconds(30)) async throws -> T {
        try report(await run(args, timeout: timeout, grace: .seconds(2)))
    }

    /// A report in which everything looks fine does not explain an error. Then only stderr has the reason.
    func report<T: Report>(_ exit: ChildProcess.Exit) throws -> T {
        guard exit.status != 0 else { return try decode(exit.stdout) }
        guard let report: T = try? decode(exit.stdout), report.namesProblem else { throw failure(exit) }
        return report
    }

    func decode<T: Decodable>(_ data: Data) throws -> T {
        do {
            return try JSONDecoder().decode(T.self, from: data)
        } catch {
            throw CLIRunnerError.decodeFailed((error as? DecodingError)?.fieldDescription ?? error.localizedDescription)
        }
    }

    /// Runs a command that changes something. A cancelled caller does not stop it, because a command
    /// that ends halfway can leave some files changed and others not. Only the time limit does.
    ///
    /// Always decode the answer: only that says that the command has done its work.
    func change(_ args: [String], input: String? = nil) async throws -> Data {
        let exit = try await runToEnd(args, input: input)
        guard exit.status == 0 else { throw failure(exit) }
        return exit.stdout
    }

    func runToEnd(_ args: [String], input: String? = nil) async throws -> ChildProcess.Exit {
        try await Task { try await run(args, input: input, timeout: Self.longLimit, grace: Self.timeToEndWell) }.value
    }

    /// With damaged settings the command fails, but it still prints a state that says so.
    public func status() async throws -> StatusSnapshot {
        var snapshot: StatusSnapshot = try await runReport(["status", "--json"] + manifestArgs())
        // A tool before 0.4 does not list what is wrong. Without this problem, the app would say that everything works.
        if snapshot.cliVersion == nil, !snapshot.brokerReachable, snapshot.attention.isEmpty {
            snapshot.attention = [AttentionItem(
                code: "service_offline", severity: .critical, title: "The MCPScope service is not running",
                detail: "Agents cannot use the servers that go through MCPScope until it runs.",
                action: .startService, command: "mcpscope service install"
            )]
        }
        return snapshot
    }

    public func onboardPlan() async throws -> OnboardPlan {
        try await runJSON(["onboard", "--json"] + manifestArgs(), timeout: Self.longLimit)
    }

    public func onboardApply(planSHA: String, servers: [String], vaultHeaders: Bool, pruneGlobal: Bool) async throws -> OnboardApplyResult {
        var args = ["onboard", "--apply", "--plan-sha", planSHA, "--json"]
        if !servers.isEmpty {
            args += ["--servers", servers.joined(separator: ",")]
        }
        if vaultHeaders { args.append("--vault-headers") }
        if pruneGlobal { args.append("--prune-global") }
        return try decode(await change(args + manifestArgs()))
    }

    public func serviceStatus() async throws -> ServiceStatus {
        try await runJSON(["service", "status", "--json"])
    }

    public func installService() async throws -> ServiceStatus {
        try decode(await change(["service", "install", "--json"]))
    }

    public func restartService() async throws -> ServiceStatus {
        try decode(await change(["service", "restart", "--json"]))
    }

    public func uninstallService() async throws -> ServiceStatus {
        try decode(await change(["service", "uninstall", "--json"]))
    }

    public func ensureInitialized() async throws {
        _ = try await runRaw(["init", "--empty"] + manifestArgs())
    }

    public func toggle(repo: String, server: String, enabled: Bool, exposure: String? = nil,
                       approveStdio: Bool = false) async throws -> ToggleResult {
        var args = ["toggle", "--json"] + manifestArgs()
        if let exposure, !exposure.isEmpty {
            args += ["--exposure", exposure]
        }
        if approveStdio {
            args.append("--approve-stdio")
        }
        return try report(await runToEnd(args + ["--", repo, server, enabled ? "on" : "off"]))
    }

    public func setDefault(server: String, enabled: Bool) async throws -> ToggleResult {
        try report(await runToEnd(["default", "--json"] + manifestArgs() + ["--", server, enabled ? "on" : "off"]))
    }

    public func inheritServer(repo: String, server: String) async throws -> ToggleResult {
        try report(await runToEnd(["toggle", "--json"] + manifestArgs() + ["--", repo, server, "inherit"]))
    }

    public func setKill(server: String, killed: Bool) async throws -> KillResult {
        try decode(await change(["kill", "--json"] + manifestArgs() + ["--", server, killed ? "on" : "off"]))
    }

    public func syncBroker() async throws -> SyncResult {
        try await runJSON(["broker", "sync", "--json"] + manifestArgs())
    }

    /// Starts a sign-in. The daemon finishes it when the browser comes back.
    @discardableResult
    public func loginBroker(server: String) async throws -> LoginStart {
        try await runJSON(["broker", "login", "--json"] + manifestArgs() + ["--", server])
    }

    public func logoutBroker(server: String) async throws {
        let result: LogoutResult = try decode(await change(["broker", "logout", "--json"] + manifestArgs() + ["--", server]))
        if !result.loggedOut { throw NoSignIn(server: server) }
    }

    private struct LogoutResult: Decodable {
        let loggedOut: Bool

        enum CodingKeys: String, CodingKey {
            case loggedOut = "logged_out"
        }
    }

    private struct NoSignIn: LocalizedError {
        let server: String
        var errorDescription: String? { "\(server) has no sign-in here." }
    }

    public func clearCache(server: String? = nil) async throws -> ClearCacheResult {
        var args = ["cache", "clear", "--json"] + manifestArgs()
        if let s = server, !s.isEmpty {
            args += ["--server", s]
        }
        return try await runJSON(args)
    }

    public func setTier2Cache(enabled: Bool) async throws -> CacheStats {
        try await runJSON(["cache", "mode", "--tier2", enabled ? "on" : "off", "--json"] + manifestArgs())
    }

    /// Ends with 1 when it has to leave a file alone, and still writes the others and prints the report. It also ends with 1 at
    /// the first file that it cannot write, and then the report has only what came before.
    @discardableResult
    public func renderAll() async throws -> ConfigFilesReport {
        try report(await runToEnd(["render", "--json"] + manifestArgs()))
    }

    /// Ends with 1 when it has to leave a file alone, and still writes the others and prints the report.
    @discardableResult
    public func render(repo: String) async throws -> ConfigFilesReport {
        try report(await runToEnd(["render", "--repo", repo, "--json"] + manifestArgs()))
    }

    public func migrateHome(dryRun: Bool = false) async throws -> MigrateHomeResult {
        var args = ["migrate-home", "--json"]
        if dryRun {
            args.append("--dry-run")
        }
        args += manifestArgs()
        return try decode(dryRun ? await runRaw(args, timeout: Self.longLimit) : await change(args))
    }

    public func scan(rootPath: String, depth: Int = 4) async throws -> ScanReport {
        try await runJSON(["scan", "--depth", String(depth), "--json", "--", rootPath], timeout: Self.longLimit)
    }

    public func audit(repoPath: String? = nil) async throws -> AuditReport {
        var args = ["audit", "--json"] + manifestArgs()
        if let rp = repoPath, !rp.isEmpty {
            args += ["--repo", rp]
        }
        return try await runReport(args, timeout: Self.longLimit)
    }

    public func adopt(
        repoPath: String,
        agents: [String] = [],
        fromConfig: String? = nil,
        planSHA: String? = nil,
        claudeLocalFallback: Bool = false,
        takeoverForeign: Bool = false,
        pruneGlobal: Bool = false,
        shadowOnly: Bool = false,
        confirm: [String] = [],
        dryRun: Bool = false
    ) async throws -> AdoptResult {
        var args = ["adopt", "--json"] + manifestArgs()
        if !agents.isEmpty {
            args += ["--vendors", agents.joined(separator: ",")]
        }
        if let cfg = fromConfig, !cfg.isEmpty {
            args += ["--from-config", cfg]
        }
        if let sha = planSHA, !sha.isEmpty {
            args += ["--plan-sha", sha]
        }
        if claudeLocalFallback {
            args.append("--claude-local-fallback")
        }
        if takeoverForeign {
            args.append("--takeover-foreign")
        }
        if pruneGlobal {
            args.append("--prune-global")
        }
        if shadowOnly {
            args.append("--shadow")
        }
        if !confirm.isEmpty {
            args += ["--confirm", confirm.joined(separator: ",")]
        }
        if dryRun {
            args.append("--dry-run")
        }
        args += ["--", repoPath]
        // A dry run only reads, so nobody has to wait for that one after a cancel.
        let exit = dryRun ? try await run(args, timeout: Self.longLimit, grace: .seconds(2)) : try await runToEnd(args)
        guard exit.status != 0 else { return try decode(exit.stdout) }
        // The command still prints which files are in the way, and what helps.
        let error = failure(exit), result: AdoptResult? = try? decode(exit.stdout)
        // A linked worktree also reports its owner's folder when the only obstacle is a file.
        if let files = result?.blockedFiles, !files.isEmpty { throw BlockedFiles(files, message: error.localizedDescription) }
        if let folder = result?.usePath, !folder.isEmpty { throw WrongFolder(folderToUse: folder, message: error.localizedDescription) }
        throw error
    }

    public func restore(backupID: String) async throws -> RestoreResult {
        var args = ["restore", "--json"]
        if let stateDir = ProcessInfo.processInfo.environment["MCPSCOPE_STATE_DIR"], !stateDir.isEmpty {
            args += ["--state-dir", stateDir]
        }
        return try decode(await change(args + ["--", backupID]))
    }

    /// Newest first.
    public func backups() async throws -> [BackupRecord] {
        try await runJSON(["backups", "--json"])
    }

    public func verify(repo: String, server: String, killTest: Bool = false) async throws -> VerifyReport {
        let args = ["verify", "--json"] + manifestArgs() + (killTest ? ["--kill-test"] : []) + ["--", repo, server]
        // The kill test turns the server off for a moment, so it counts as a change: a stopped CLI
        // could not turn the server on again.
        guard killTest else { return try await runReport(args, timeout: Self.longLimit) }
        return try report(await runToEnd(args))
    }

    @discardableResult
    public func removeRepo(slug: String, clean: Bool) async throws -> RemoveRepoResult {
        try decode(await change(["remove-repo", "--json"] + manifestArgs() + (clean ? ["--clean"] : []) + ["--", slug]))
    }

    public func doctor() async throws -> DoctorReport {
        try await runReport(["doctor", "--json"] + manifestArgs(), timeout: Self.longLimit)
    }

    /// The last requests that the daemon remembers, oldest first.
    public func activity() async throws -> [ActivityEvent] {
        try await runJSON(["broker", "activity", "--json"] + manifestArgs())
    }

    public func version() async throws -> VersionInfo {
        try await runJSON(["version", "--json"] + manifestArgs())
    }
}

/// What a command prints also when it ends with an error, because it names the problem itself.
protocol Report: Decodable {
    /// False when everything in it looks fine.
    var namesProblem: Bool { get }
}

extension StatusSnapshot: Report { var namesProblem: Bool { !attention.isEmpty } }
extension DoctorReport: Report { var namesProblem: Bool { !ok } }
extension VerifyReport: Report { var namesProblem: Bool { !ok } }
extension AuditReport: Report { var namesProblem: Bool { summary.criticalCount + summary.warningCount > 0 } }
extension ToggleResult: Report { var namesProblem: Bool { outdated != nil || problem != nil } }
extension DisallowResult: Report { var namesProblem: Bool { stillRuns != nil || outdated != nil } }
extension ConfigFilesReport: Report { var namesProblem: Bool { error != nil || files.contains { $0.isLeftAlone || $0.state == .outOfDate } } }

extension CLIRunner: Backend {
    public func events() -> AsyncStream<StreamEvent> {
        var environment = ProcessInfo.processInfo.environment
        environment["MCPSCOPE_MANIFEST"] = manifestPath
        return EventStream(binaryURL: binaryURL, environment: environment).events()
    }

    public func cliLinkStatus() async -> CLILinkStatus {
        Self.cliLinkStatus(for: binaryURL)
    }

    public func installCLILink() async throws {
        try Self.installCLILink(binaryURL: binaryURL, at: Self.cliLinkStatus(for: binaryURL).linkPath)
    }

    public func uninstallCLILink() async throws {
        try Self.uninstallCLILink(binaryURL: binaryURL, at: Self.cliLinkStatus(for: binaryURL).linkPath)
    }
}
