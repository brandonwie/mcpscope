import AppKit
import Combine
import MCPScopeCore
import SwiftUI

/// Manages the bundled standalone `mcpscope serve` daemon automatically when MCPScope.app runs.
final class BundledDaemonManager {
    private var child: Process?

    func ensureRunning() {
        guard let bin = CLIRunner.locateBinary() else { return }
        let home = FileManager.default.homeDirectoryForCurrentUser.path
        let stateDir = ProcessInfo.processInfo.environment["MCPSCOPE_STATE_DIR"]
            ?? "\(home)/.local/state/mcpscope"
        let sockPath = "\(stateDir)/mcpscope.sock"

        // If an external or prior daemon already owns a live socket, leave it alone.
        if isSocketAlive(path: sockPath) {
            return
        }

        let fm = FileManager.default
        try? fm.createDirectory(atPath: stateDir, withIntermediateDirectories: true)
        let logPath = "\(stateDir)/daemon.log"
        if !fm.fileExists(atPath: logPath) {
            fm.createFile(atPath: logPath, contents: nil)
        }

        let proc = Process()
        proc.executableURL = bin
        var args = ["serve", "--state-dir", stateDir]
        if let mp = ProcessInfo.processInfo.environment["MCPSCOPE_MANIFEST"], !mp.isEmpty {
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
                if isSocketAlive(path: sockPath) { break }
                Thread.sleep(forTimeInterval: 0.1)
            }
        } catch {
            fputs("MCPScopeApp: failed to start built-in daemon: \(error)\n", stderr)
        }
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
    private let model = MenuModel()
    private let item = NSStatusBar.system.statusItem(withLength: NSStatusItem.variableLength)
    private let popover = NSPopover()
    private var updates: AnyCancellable?

    override init() {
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
        controller = StatusBarController()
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
