import AppKit
import Combine
import MCPScopeCore
import SwiftUI

/// Only a fallback started by this app is owned by the app.
@MainActor
final class BundledDaemonManager {
    private var child: Process?
    private let home = FileManager.default.homeDirectoryForCurrentUser.path
    private let env = ProcessInfo.processInfo.environment
    private var stateOverride: String? { env["MCPSCOPE_STATE_DIR"].flatMap { $0.isEmpty ? nil : $0 } }
    private var stateDir: String {
        stateOverride ?? env["MCPSCOPE_HOME"].flatMap { $0.isEmpty ? nil : $0 } ?? "\(home)/.mcpscope"
    }
    private var sockPath: String { "\(stateDir)/run/mcpscope.sock" }
    var supportsLaunchAgent: Bool { stateOverride == nil }
    private var hasLaunchAgent: Bool {
        supportsLaunchAgent && FileManager.default.fileExists(
            atPath: "\(home)/Library/LaunchAgents/dev.brandonwie.mcpscope.daemon.plist"
        )
    }

    func ensureRunning(afterUninstall: Bool = false) async {
        // launchctl can return before the outgoing service has released its socket.
        if afterUninstall {
            await waitForSocket(alive: false)
        }
        guard child?.isRunning != true, !isSocketAlive(path: sockPath) else { return }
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
        if let fh = FileHandle(forWritingAtPath: logPath) {
            fh.seekToEndOfFile()
            proc.standardOutput = fh
            proc.standardError = fh
        }
        do {
            try proc.run()
            self.child = proc
            await waitForSocket()
        } catch {
            fputs("MCPScopeApp: failed to start built-in daemon: \(error)\n", stderr)
        }
    }

    private func waitForSocket(alive: Bool = true) async {
        for _ in 0..<(alive ? 20 : 60) {
            if isSocketAlive(path: sockPath) == alive || (alive && child?.isRunning == false) { return }
            try? await Task.sleep(for: .milliseconds(100))
        }
    }

    func stopForHandoff() async throws {
        if let proc = child, proc.isRunning {
            proc.terminate()
            // Allow the daemon's five-second graceful shutdown to finish.
            for _ in 0..<60 {
                if !proc.isRunning { break }
                try await Task.sleep(for: .milliseconds(100))
            }
            guard !proc.isRunning else {
                throw CLIRunnerError.executionFailed(code: 1, stderr: "App-managed daemon is still stopping. Try again.")
            }
            child = nil
            await waitForSocket(alive: false)
            return
        }
        child = nil
        if !hasLaunchAgent && isSocketAlive(path: sockPath) {
            throw CLIRunnerError.executionFailed(
                code: 1,
                stderr: "An external mcpscope daemon is already running on \(sockPath). Stop it first before enabling the LaunchAgent."
            )
        }
    }

    func restartAfterMigration(using runner: CLIRunner) async -> String? {
        do {
            if let proc = child, proc.isRunning {
                try await stopForHandoff()
            }
            if hasLaunchAgent {
                let st = try await runner.installService()
                if !st.socketAlive {
                    await waitForSocket(alive: true)
                }
            }
        } catch {
            return "Migrated ~/.mcpscope, but could not restart the daemon: \(error.localizedDescription)"
        }
        let legacySock = "\(home)/.local/state/mcpscope/mcpscope.sock"
        if !hasLaunchAgent && legacySock != sockPath && isSocketAlive(path: legacySock) && !isSocketAlive(path: sockPath) {
            return "An external legacy v0.2 daemon is still running on ~/.local/state/mcpscope/mcpscope.sock — stop it and relaunch MCPScope to bind the migrated ~/.mcpscope vault."
        }
        await ensureRunning()
        if !isSocketAlive(path: sockPath) {
            return "Migrated ~/.mcpscope, but the daemon could not bind its socket (check if another process holds 127.0.0.1:8787)."
        }
        return nil
    }

    func stopIfOwned() {
        guard let proc = child, proc.isRunning else { return }
        proc.terminate()
        child = nil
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

@MainActor
final class StatusBarController: NSObject {
    private let model: MenuModel
    private let item = NSStatusBar.system.statusItem(withLength: NSStatusItem.variableLength)
    private let popover = NSPopover()
    private var updates: AnyCancellable?

    init(daemonManager: BundledDaemonManager) {
        model = MenuModel(daemonManager: daemonManager)
        super.init()
        item.autosaveName = "MCPScope"
        if let button = item.button {
            button.image = NSImage(
                systemSymbolName: "network.badge.shield.half.filled",
                accessibilityDescription: "MCPScope"
            )
            button.imagePosition = .imageLeading
            button.target = self
            button.action = #selector(togglePopover(_:))
        }

        let view = MenuView(model: model, onPickWorkspaceFolder: { [weak self] in
            self?.pickWorkspaceFolder()
        })
        let hosting = NSHostingController(rootView: view)
        hosting.sizingOptions = [.preferredContentSize]
        popover.contentViewController = hosting
        popover.behavior = .transient

        updateMenuBarTitle()
        updates = model.objectWillChange.sink { [weak self] _ in
            Task { @MainActor in self?.updateMenuBarTitle() }
        }
    }

    private func updateMenuBarTitle() {
        item.button?.title = model.menuBarBadge
    }

    @objc private func togglePopover(_ sender: NSStatusBarButton) {
        if popover.isShown {
            popover.performClose(sender)
        } else {
            showPopover()
            model.refresh(clearErrors: false)
        }
    }

    func openPopover() {
        showPopover()
        model.refresh(clearErrors: false)
    }

    private func showPopover() {
        guard let button = item.button else { return }
        NSApp.activate()
        popover.show(relativeTo: button.bounds, of: button, preferredEdge: .minY)
    }

    private func pickWorkspaceFolder() {
        let panel = NSOpenPanel()
        panel.title = "Choose Workspace Folder to Scan"
        panel.message = "Select a project or workspace folder (e.g. ~/dev). MCPScope never scans $HOME implicitly."
        panel.canChooseFiles = false
        panel.canChooseDirectories = true
        panel.allowsMultipleSelection = false
        panel.canCreateDirectories = false
        panel.level = .floating

        NSApp.activate()
        let response = panel.runModal()
        if response == .OK, let url = panel.url {
            model.scanFolder(url: url)
        }
        showPopover()
    }
}

@MainActor
final class AppDelegate: NSObject, NSApplicationDelegate {
    private let daemonManager = BundledDaemonManager()
    private var controller: StatusBarController?

    func applicationDidFinishLaunching(_ notification: Notification) {
        Task {
            await daemonManager.ensureRunning()
            controller = StatusBarController(daemonManager: daemonManager)
        }
    }

    func applicationShouldHandleReopen(_ sender: NSApplication, hasVisibleWindows flag: Bool) -> Bool {
        controller?.openPopover()
        return true
    }

    func applicationWillTerminate(_ notification: Notification) {
        daemonManager.stopIfOwned()
    }
}

MainActor.assumeIsolated {
    let app = NSApplication.shared
    app.setActivationPolicy(.accessory)
    let delegate = AppDelegate()
    app.delegate = delegate
    app.run()
}
