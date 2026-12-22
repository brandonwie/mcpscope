import Foundation

public enum CLIRunnerError: LocalizedError {
    case binaryNotFound
    case executionFailed(code: Int32, stderr: String)
    case decodeFailed(String)

    public var errorDescription: String? {
        switch self {
        case .binaryNotFound:
            return "Could not find the `mcpscope` helper binary. Build with scripts/build-app.sh or set MCPSCOPE_BIN."
        case let .executionFailed(code, stderr):
            let trimmed = stderr.trimmingCharacters(in: .whitespacesAndNewlines)
            return trimmed.isEmpty ? "mcpscope exited with code \(code)" : trimmed
        case let .decodeFailed(msg):
            return "Failed to decode mcpscope output: \(msg)"
        }
    }
}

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
        public let installed: Bool
        public let conflict: Bool
        public let inShellPath: Bool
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

        var conflict = false
        if fm.fileExists(atPath: defaultLink) {
            if let dest = try? fm.destinationOfSymbolicLink(atPath: defaultLink) {
                conflict = !dest.contains("mcpscope")
            } else {
                conflict = true
            }
        } else if let dest = try? fm.destinationOfSymbolicLink(atPath: defaultLink) {
            // Broken symlink: only treat as conflict if unrelated to mcpscope.
            conflict = !dest.contains("mcpscope")
        }

        return CLILinkStatus(
            linkPath: defaultLink,
            targetPath: binaryURL.path,
            installed: false,
            conflict: conflict,
            inShellPath: isDirectoryInUserPath("\(home)/.local/bin", home: home, pathEnv: pathEnv)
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

    private func manifestArgs() -> [String] {
        guard let mp = manifestPath, !mp.isEmpty else { return [] }
        return ["--manifest", mp]
    }

    public func runRaw(_ args: [String], allowNonZeroWithStdout: Bool = false) async throws -> Data {
        let bin = self.binaryURL
        return try await Task.detached(priority: .userInitiated) {
            let process = Process()
            process.executableURL = bin
            process.arguments = args

            let stdoutPipe = Pipe()
            let stderrPipe = Pipe()
            process.standardOutput = stdoutPipe
            process.standardError = stderrPipe

            try process.run()
            let outData = stdoutPipe.fileHandleForReading.readDataToEndOfFile()
            let errData = stderrPipe.fileHandleForReading.readDataToEndOfFile()
            process.waitUntilExit()

            if process.terminationStatus != 0 {
                if allowNonZeroWithStdout && !outData.isEmpty {
                    return outData
                }
                let errText = String(data: errData, encoding: .utf8) ?? ""
                throw CLIRunnerError.executionFailed(code: process.terminationStatus, stderr: errText)
            }
            return outData
        }.value
    }

    public func runJSON<T: Decodable>(_ args: [String], allowNonZeroWithStdout: Bool = false) async throws -> T {
        let data = try await runRaw(args, allowNonZeroWithStdout: allowNonZeroWithStdout)
        do {
            return try JSONDecoder().decode(T.self, from: data)
        } catch {
            throw CLIRunnerError.decodeFailed(error.localizedDescription)
        }
    }

    public func status() async throws -> StatusSnapshot {
        try await runJSON(["status", "--json"] + manifestArgs())
    }

    public func onboardPlan() async throws -> OnboardPlan {
        try await runJSON(["onboard", "--json"] + manifestArgs())
    }

    public func onboardApply(planSHA: String, servers: [String], vaultHeaders: Bool, pruneGlobal: Bool) async throws -> OnboardApplyResult {
        var args = ["onboard", "--apply", "--plan-sha", planSHA, "--json"]
        if !servers.isEmpty {
            args += ["--servers", servers.joined(separator: ",")]
        }
        if vaultHeaders { args.append("--vault-headers") }
        if pruneGlobal { args.append("--prune-global") }
        return try await runJSON(args + manifestArgs())
    }

    public func serviceStatus() async throws -> ServiceStatus {
        try await runJSON(["service", "status", "--json"])
    }

    public func installService() async throws -> ServiceStatus {
        try await runJSON(["service", "install", "--json"])
    }

    public func uninstallService() async throws -> ServiceStatus {
        try await runJSON(["service", "uninstall", "--json"])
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
        return try await runJSON(args + manifestArgs())
    }

    public func setKill(server: String, killed: Bool) async throws -> KillResult {
        try await runJSON(["kill", server, killed ? "on" : "off", "--json"] + manifestArgs())
    }

    public func syncBroker() async throws -> SyncResult {
        try await runJSON(["broker", "sync", "--json"] + manifestArgs())
    }

    public func loginBroker(server: String) async throws {
        _ = try await runRaw(["broker", "login", server, "--json"] + manifestArgs())
    }

    public func logoutBroker(server: String) async throws {
        _ = try await runRaw(["broker", "logout", server, "--json"] + manifestArgs())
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

    public func renderAll() async throws {
        _ = try await runRaw(["render", "--json"] + manifestArgs(), allowNonZeroWithStdout: false)
    }

    public func migrateHome(dryRun: Bool = false) async throws -> MigrateHomeResult {
        var args = ["migrate-home", "--json"]
        if dryRun {
            args.append("--dry-run")
        }
        return try await runJSON(args + manifestArgs())
    }

    public func scan(rootPath: String, depth: Int = 4) async throws -> ScanReport {
        try await runJSON(["scan", "--depth", String(depth), "--json", rootPath])
    }

    public func audit(repoPath: String? = nil) async throws -> AuditReport {
        var args = ["audit", "--json"] + manifestArgs()
        if let rp = repoPath, !rp.isEmpty {
            args += ["--repo", rp]
        }
        return try await runJSON(args, allowNonZeroWithStdout: true)
    }

    public func adopt(
        repoPath: String,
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
        return try await runJSON(args)
    }

    public func restore(backupID: String) async throws -> RestoreResult {
        var args = ["restore", backupID, "--json"]
        if let stateDir = ProcessInfo.processInfo.environment["MCPSCOPE_STATE_DIR"], !stateDir.isEmpty {
            args += ["--state-dir", stateDir]
        }
        return try await runJSON(args)
    }

    public func verify(repo: String, server: String, killTest: Bool = false) async throws -> VerifyReport {
        var args = ["verify", repo, server, "--json"] + manifestArgs()
        if killTest {
            args.append("--kill-test")
        }
        return try await runJSON(args, allowNonZeroWithStdout: true)
    }

    public func removeRepo(slug: String, clean: Bool) async throws {
        var args = ["remove-repo", slug, "--json"] + manifestArgs()
        if clean {
            args.append("--clean")
        }
        _ = try await runRaw(args)
    }

    public func doctor() async throws -> DoctorReport {
        try await runJSON(["doctor", "--json"] + manifestArgs(), allowNonZeroWithStdout: true)
    }
}
