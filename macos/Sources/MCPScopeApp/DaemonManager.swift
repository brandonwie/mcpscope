import Foundation
import MCPScopeCore
import MCPScopeUI

/// Runs the service as a child process of the app, unless launchd or somebody else runs one already.
/// The app stops only a service that it started itself.
@MainActor
final class BundledDaemonManager: DaemonManaging {
    private var child: Process?
    private var takeover: Task<Void, Never>?
    private let home = FileManager.default.homeDirectoryForCurrentUser.path
    private let env = ProcessInfo.processInfo.environment
    private var stateOverride: String? { env["MCPSCOPE_STATE_DIR"].flatMap { $0.isEmpty ? nil : $0 } }
    private var stateDir: String {
        stateOverride ?? env["MCPSCOPE_HOME"].flatMap { $0.isEmpty ? nil : $0 } ?? usualDir
    }
    private var usualDir: String { "\(home)/.mcpscope" }
    private var sockPath: String { "\(stateDir)/run/mcpscope.sock" }
    /// There is one LaunchAgent for each user, and it serves the usual folder, no matter how its path is written.
    var supportsLaunchAgent: Bool { Self.place(of: stateDir) == Self.place(of: usualDir) }
    private static func place(of folder: String) -> String {
        URL(fileURLWithPath: folder).resolvingSymlinksInPath().standardizedFileURL.path
    }
    private var hasLaunchAgent: Bool {
        supportsLaunchAgent && FileManager.default.fileExists(
            atPath: "\(home)/Library/LaunchAgents/dev.brandonwie.mcpscope.daemon.plist"
        )
    }

    /// The service stops together with the app.
    var ownsService: Bool { child?.isRunning == true }
    private(set) var whyItEnded: String?

    func ensureRunning(afterUninstall: Bool = false) async {
        whyItEnded = nil
        // launchctl can return before the outgoing service has released its socket.
        if afterUninstall {
            await waitForSocket(alive: false)
        }
        guard child?.isRunning != true else { return }
        guard !isSocketAlive(path: sockPath) else { return takeOverWhenItEnds() }
        // Give launchd time to bind. Never race it with a second server.
        if hasLaunchAgent {
            await waitForSocket()
            return
        }

        guard let bin = CLIRunner.locateBinary() else { return }
        let fm = FileManager.default
        do {
            let permissions: [FileAttributeKey: Any] = [.posixPermissions: 0o700]
            for path in ["\(stateDir)/run", "\(stateDir)/logs"] {
                try fm.createDirectory(atPath: path, withIntermediateDirectories: true, attributes: permissions)
                try fm.setAttributes(permissions, ofItemAtPath: path)
            }
        } catch {
            fputs("MCPScopeApp: failed to prepare daemon directories: \(error)\n", stderr)
            return
        }
        let logPath = "\(stateDir)/logs/daemon.log"
        if !fm.fileExists(atPath: logPath) {
            fm.createFile(atPath: logPath, contents: nil, attributes: [.posixPermissions: 0o600])
        }

        let proc = Process()
        proc.executableURL = bin
        var args = ["serve"]
        if let stateOverride {
            args += ["--state-dir", stateOverride]
        }
        if let mp = env["MCPSCOPE_MANIFEST"], !mp.isEmpty {
            args += ["--manifest", mp]
        }
        proc.arguments = args
        var start: UInt64 = 0
        if let fh = FileHandle(forWritingAtPath: logPath) {
            start = fh.seekToEndOfFile()
            proc.standardOutput = fh
            proc.standardError = fh
        }
        do {
            try proc.run()
            self.child = proc
            await waitForSocket()
            if !proc.isRunning { whyItEnded = ServiceLog.whyItEnded(text(of: logPath, from: start)) }
        } catch {
            fputs("MCPScopeApp: failed to start built-in daemon: \(error)\n", stderr)
        }
    }

    private func text(of path: String, from start: UInt64) -> String {
        guard let log = FileHandle(forReadingAtPath: path) else { return "" }
        defer { try? log.close() }
        try? log.seek(toOffset: start)
        return String(decoding: (try? log.readToEnd()) ?? Data(), as: UTF8.self)
    }

    private func waitForSocket(alive: Bool = true) async {
        for _ in 0..<(alive ? 20 : 60) {
            if isSocketAlive(path: sockPath) == alive || (alive && child?.isRunning == false) { return }
            try? await Task.sleep(for: .milliseconds(100))
        }
    }

    /// The app can have quit a moment ago. Its service needs up to six seconds to end, and it can answer until then. So this looks
    /// for some seconds whether the one that runs now stays. After it nobody else would start one.
    private func takeOverWhenItEnds() {
        guard !hasLaunchAgent else { return }
        takeover?.cancel()
        takeover = Task {
            // Not more often: a service that hangs has room for 128 connections, and each look takes one.
            for _ in 0..<32 {
                try? await Task.sleep(for: .milliseconds(250))
                guard !Task.isCancelled else { return }
                if !isSocketAlive(path: sockPath) { return await ensureRunning() }
            }
        }
    }

    func stopForHandoff() async throws {
        takeover?.cancel()
        if let proc = child, proc.isRunning {
            proc.terminate()
            // Allow the daemon's five-second graceful shutdown to finish. One that hangs never gets that far, and it would
            // keep its address: every other try would wait in vain too.
            for tenth in 0..<80 where proc.isRunning {
                if tenth == 60 { kill(proc.processIdentifier, SIGKILL) }
                try await Task.sleep(for: .milliseconds(100))
            }
            guard !proc.isRunning else {
                throw CLIRunnerError.executionFailed(code: 1, stderr: "The service is still stopping. Try again in a moment.")
            }
            child = nil
            await waitForSocket(alive: false)
            return
        }
        child = nil
        if !hasLaunchAgent && isSocketAlive(path: sockPath) {
            throw CLIRunnerError.executionFailed(
                code: 1,
                stderr: "Another MCPScope service, which this app did not start, runs at \((sockPath as NSString).abbreviatingWithTildeInPath). Stop it first."
            )
        }
    }

    func restartAfterMigration(using backend: any Backend) async -> String? {
        do {
            if let proc = child, proc.isRunning {
                try await stopForHandoff()
            }
            if hasLaunchAgent {
                let st = try await backend.installService()
                if !st.socketAlive {
                    await waitForSocket(alive: true)
                }
            }
        } catch {
            return "The service did not start again: \(error.localizedDescription)"
        }
        let legacySock = "\(home)/.local/state/mcpscope/mcpscope.sock"
        if !hasLaunchAgent && legacySock != sockPath && isSocketAlive(path: legacySock) && !isSocketAlive(path: sockPath) {
            return "A service of version 0.2 still runs at ~/.local/state/mcpscope/mcpscope.sock. Stop it, then open MCPScope again."
        }
        await ensureRunning()
        guard !isSocketAlive(path: sockPath) else { return nil }
        return ["The service did not start again.", whyItEnded].compactMap { $0 }.joined(separator: " ")
    }

    /// The app that quits waits for nothing. A small shell looks after the service: one that hangs would keep its address, and
    /// the app could not start its own the next time.
    func stopIfOwned() {
        takeover?.cancel()
        guard let proc = child, proc.isRunning else { return }
        proc.terminate()
        child = nil
        let pid = proc.processIdentifier, shell = Process()
        shell.executableURL = URL(fileURLWithPath: "/bin/sh")
        shell.arguments = ["-c", "for i in 1 2 3 4 5 6; do sleep 1; kill -0 \(pid) 2>/dev/null || exit 0; done; kill -9 \(pid)"]
        try? shell.run()
    }

    private func isSocketAlive(path: String) -> Bool {
        var addr = sockaddr_un()
        addr.sun_family = sa_family_t(AF_UNIX)
        let bytes = path.utf8CString
        guard bytes.count <= MemoryLayout.size(ofValue: addr.sun_path) else { return false }
        let fd = socket(AF_UNIX, SOCK_STREAM, 0)
        guard fd >= 0 else { return false }
        defer { close(fd) }
        withUnsafeMutablePointer(to: &addr.sun_path) { ptr in
            ptr.withMemoryRebound(to: CChar.self, capacity: bytes.count) { dst in
                for i in 0..<bytes.count { dst[i] = bytes[i] }
            }
        }
        let res = withUnsafePointer(to: &addr) { ptr in
            ptr.withMemoryRebound(to: sockaddr.self, capacity: 1) { sa in
                connect(fd, sa, socklen_t(MemoryLayout<sockaddr_un>.size))
            }
        }
        return res == 0
    }
}
