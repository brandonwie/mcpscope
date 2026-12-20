import AppKit
import Combine
import MCPScopeCore
import SwiftUI

/// Manages the bundled standalone `mcpscope serve` daemon automatically when MCPScope.app runs.
final class BundledDaemonManager {
    private var child: Process?

    func ensureRunning() {
        guard child?.isRunning != true, let bin = CLIRunner.locateBinary() else { return }
        let fm = FileManager.default
        let env = ProcessInfo.processInfo.environment
        let home = fm.homeDirectoryForCurrentUser.path
        let mcpscopeHome = env["MCPSCOPE_HOME"].flatMap { $0.isEmpty ? nil : $0 } ?? "\(home)/.mcpscope"
        let stateOverride = env["MCPSCOPE_STATE_DIR"].flatMap { $0.isEmpty ? nil : $0 }
        let stateDir = stateOverride ?? mcpscopeHome
        let sockPath = "\(stateDir)/run/mcpscope.sock"

        // If an external or prior daemon already owns a live socket, leave it alone.
        if isSocketAlive(path: sockPath) {
            return
        }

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
            // Brief startup wait so the very first popover refresh sees Daemon Running (UDS).
            for _ in 0..<20 {
                if !proc.isRunning || isSocketAlive(path: sockPath) { break }
                Thread.sleep(forTimeInterval: 0.1)
            }
        } catch {
            fputs("MCPScopeApp: failed to start built-in daemon: \(error)\n", stderr)
        }
    }

    func restartAfterMigration() -> String? {
        if let proc = child, proc.isRunning {
            proc.terminate()
            for _ in 0..<20 {
                if !proc.isRunning { break }
                Thread.sleep(forTimeInterval: 0.1)
            }
            if proc.isRunning {
                proc.interrupt()
            }
            child = nil
        }
        let fm = FileManager.default
        let env = ProcessInfo.processInfo.environment
        let home = fm.homeDirectoryForCurrentUser.path
        let mcpscopeHome = env["MCPSCOPE_HOME"].flatMap { $0.isEmpty ? nil : $0 } ?? "\(home)/.mcpscope"
        let stateDir = env["MCPSCOPE_STATE_DIR"].flatMap { $0.isEmpty ? nil : $0 } ?? mcpscopeHome
        let newSock = "\(stateDir)/run/mcpscope.sock"
        let legacySock = "\(home)/.local/state/mcpscope/mcpscope.sock"
        if legacySock != newSock && isSocketAlive(path: legacySock) && !isSocketAlive(path: newSock) {
            return "An external legacy v0.2 daemon is still running on ~/.local/state/mcpscope/mcpscope.sock — stop it and relaunch MCPScope to bind the migrated ~/.mcpscope vault."
        }
        ensureRunning()
        if !isSocketAlive(path: newSock) {
            return "Migrated ~/.mcpscope, but the bundled daemon could not bind its socket (check if another process holds 127.0.0.1:8787)."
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
        model = MenuModel(onHomeMigrated: daemonManager.restartAfterMigration)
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
        daemonManager.ensureRunning()
        controller = StatusBarController(daemonManager: daemonManager)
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
