import Foundation

public enum CLIRunnerError: LocalizedError {
    case binaryNotFound
    case executionFailed(code: Int32, stderr: String)
    case decodeFailed(String)
    case timedOut(command: String, seconds: Int)

    public var errorDescription: String? {
        switch self {
        case .binaryNotFound:
            return "MCPScope cannot find its command line tool. Install MCPScope again, or set MCPSCOPE_BIN when you build it yourself."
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
    public func runRaw(_ args: [String], input: String? = nil, timeout: Duration = .seconds(30), grace: Duration = .seconds(2),
                       allowNonZeroWithStdout: Bool = false) async throws -> Data {
        let exit = try await run(args, input: input, timeout: timeout, grace: grace)
        guard exit.status == 0 || (allowNonZeroWithStdout && !exit.stdout.isEmpty) else { throw failure(exit) }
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

    public func runJSON<T: Decodable>(_ args: [String], timeout: Duration = .seconds(30),
                                      allowNonZeroWithStdout: Bool = false) async throws -> T {
        try decode(await runRaw(args, timeout: timeout, allowNonZeroWithStdout: allowNonZeroWithStdout))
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
    @discardableResult
    func change(_ args: [String], input: String? = nil, allowNonZeroWithStdout: Bool = false) async throws -> Data {
        try await Task {
            try await runRaw(args, input: input, timeout: Self.longLimit, grace: Self.timeToEndWell, allowNonZeroWithStdout: allowNonZeroWithStdout)
        }.value
    }

    /// With damaged settings the command fails, but it still prints a state that says so.
    public func status() async throws -> StatusSnapshot {
        try await runJSON(["status", "--json"] + manifestArgs(), allowNonZeroWithStdout: true)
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
        _ = try? await runRaw(["init", "--empty"] + manifestArgs())
    }

    public func toggle(repo: String, server: String, enabled: Bool, exposure: String? = nil,
                       approveStdio: Bool = false) async throws -> ToggleResult {
        var args = ["toggle", repo, server, enabled ? "on" : "off", "--json"]
        if let exposure, !exposure.isEmpty {
            args += ["--exposure", exposure]
        }
        if approveStdio {
            args.append("--approve-stdio")
        }
        return try decode(await change(args + manifestArgs()))
    }

    public func setKill(server: String, killed: Bool) async throws -> KillResult {
        try decode(await change(["kill", server, killed ? "on" : "off", "--json"] + manifestArgs()))
    }

    public func syncBroker() async throws -> SyncResult {
        try await runJSON(["broker", "sync", "--json"] + manifestArgs())
    }

    /// Starts a sign-in. `server` is a broker ID. The daemon finishes it when the browser comes back.
    @discardableResult
    public func loginBroker(server: String) async throws -> LoginStart {
        try await runJSON(["broker", "login", server, "--json"] + manifestArgs())
    }

    public func logoutBroker(server: String) async throws {
        try await change(["broker", "logout", server, "--json"] + manifestArgs())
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
        let args = ["render", "--json"] + manifestArgs()
        let exit = try await Task { try await run(args, timeout: Self.longLimit, grace: Self.timeToEndWell) }.value
        guard exit.status == 0 || !exit.stdout.isEmpty else { throw failure(exit) }
        var report: ConfigFilesReport = try decode(exit.stdout)
        // The report has the files that it leaves alone, so only another error is news.
        if exit.status != 0, let error = failure(exit).errorDescription, !error.hasPrefix("MCPScope may not change") { report.problem = error }
        return report
    }

    public func render(repo: String) async throws -> ConfigFilesReport {
        try decode(await change(["render", "--repo", repo, "--json"] + manifestArgs()))
    }

    public func migrateHome(dryRun: Bool = false) async throws -> MigrateHomeResult {
        var args = ["migrate-home", "--json"]
        if dryRun {
            args.append("--dry-run")
        }
        return try decode(await change(args + manifestArgs()))
    }

    public func scan(rootPath: String, depth: Int = 4) async throws -> ScanReport {
        try await runJSON(["scan", "--depth", String(depth), "--json", rootPath], timeout: Self.longLimit)
    }

    public func audit(repoPath: String? = nil) async throws -> AuditReport {
        var args = ["audit", "--json"] + manifestArgs()
        if let rp = repoPath, !rp.isEmpty {
            args += ["--repo", rp]
        }
        return try await runJSON(args, timeout: Self.longLimit, allowNonZeroWithStdout: true)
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
        var args = ["adopt", repoPath, "--json"] + manifestArgs()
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
        // Like `change(_:)`, a cancelled caller does not stop it.
        let exit = try await Task { [args] in try await run(args, timeout: Self.longLimit, grace: Self.timeToEndWell) }.value
        guard exit.status != 0 else { return try decode(exit.stdout) }
        // The command still prints which files are in the way, and what helps.
        let error = failure(exit), result: AdoptResult? = try? decode(exit.stdout)
        if let folder = result?.usePath, !folder.isEmpty { throw WrongFolder(folderToUse: folder, message: error.localizedDescription) }
        guard let files = result?.blockedFiles, !files.isEmpty else { throw error }
        throw BlockedFiles(files, message: error.localizedDescription)
    }

    public func restore(backupID: String) async throws -> RestoreResult {
        var args = ["restore", backupID, "--json"]
        if let stateDir = ProcessInfo.processInfo.environment["MCPSCOPE_STATE_DIR"], !stateDir.isEmpty {
            args += ["--state-dir", stateDir]
        }
        return try decode(await change(args))
    }

    /// Newest first.
    public func backups() async throws -> [BackupRecord] {
        try await runJSON(["backups", "--json"])
    }

    public func verify(repo: String, server: String, killTest: Bool = false) async throws -> VerifyReport {
        var args = ["verify", repo, server, "--json"] + manifestArgs()
        if killTest {
            args.append("--kill-test")
        }
        // The kill test turns the server off for a moment, so it counts as a change: a stopped CLI
        // could not turn the server on again.
        guard killTest else { return try await runJSON(args, timeout: Self.longLimit, allowNonZeroWithStdout: true) }
        return try decode(await change(args, allowNonZeroWithStdout: true))
    }

    @discardableResult
    public func removeRepo(slug: String, clean: Bool) async throws -> RemoveRepoResult {
        var args = ["remove-repo", slug, "--json"] + manifestArgs()
        if clean {
            args.append("--clean")
        }
        return try decode(await change(args))
    }

    public func doctor() async throws -> DoctorReport {
        try await runJSON(["doctor", "--json"] + manifestArgs(), timeout: Self.longLimit, allowNonZeroWithStdout: true)
    }

    /// The last requests that the daemon remembers, oldest first.
    public func activity() async throws -> [ActivityEvent] {
        try await runJSON(["broker", "activity", "--json"] + manifestArgs())
    }

    public func version() async throws -> VersionInfo {
        try await runJSON(["version", "--json"] + manifestArgs())
    }
}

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
