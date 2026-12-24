import AppKit

/// Watches for everything that closes a menu, and closes the panel then: a click outside of it, Escape, another
/// app, another space, another screen.
@MainActor
final class ClosingRules: NSObject {
    enum Reason: String {
        case icon, escape, clickOutside, focusLost, appSwitch, spaceChange, screenChange, menuBar, program
    }

    private let panel: NSPanel
    private let statusItem: NSStatusItem
    private let close: (Reason) -> Void
    private var monitors: [Any] = []
    private var screens: [NSRect] = []
    private var lateClose: Task<Void, Never>?

    init(panel: NSPanel, statusItem: NSStatusItem, close: @escaping (Reason) -> Void) {
        self.panel = panel
        self.statusItem = statusItem
        self.close = close
    }

    func start() {
        // Sees clicks in other apps and in the menu bar. Needs no permission, unlike a monitor for keys.
        let clicks = NSEvent.addGlobalMonitorForEvents(matching: [.leftMouseDown, .rightMouseDown, .otherMouseDown]) { [weak self] _ in
            MainActor.assumeIsolated { self?.mouseDownElsewhere() }
        }
        // The content comes first: Escape may clear a search, close a popover or cancel a word in an input method.
        // macOS 27 would end its session before the content sees the key, so the window gets it directly.
        let escape = NSEvent.addLocalMonitorForEvents(matching: .keyDown) { event in
            guard event.keyCode == 53, let window = event.window else { return event }
            window.sendEvent(event)
            return nil
        }
        monitors = [clicks, escape].compactMap { $0 }
        screens = NSScreen.screens.map(\.frame)
        let workspace = NSWorkspace.shared.notificationCenter
        workspace.addObserver(self, selector: #selector(spaceChanged), name: NSWorkspace.activeSpaceDidChangeNotification, object: nil)
        workspace.addObserver(self, selector: #selector(appActivated), name: NSWorkspace.didActivateApplicationNotification, object: nil)
        let center = NotificationCenter.default
        center.addObserver(self, selector: #selector(focusMoved), name: NSWindow.didResignKeyNotification, object: nil)
        center.addObserver(self, selector: #selector(menuEnded), name: NSMenu.didEndTrackingNotification, object: nil)
        center.addObserver(self, selector: #selector(screensChanged), name: NSApplication.didChangeScreenParametersNotification, object: nil)
    }

    func stop() {
        lateClose?.cancel()
        monitors.forEach(NSEvent.removeMonitor)
        monitors = []
        NSWorkspace.shared.notificationCenter.removeObserver(self)
        NotificationCenter.default.removeObserver(self)
    }

    private func mouseDownElsewhere() {
        guard isPointerOnIcon else { return close(.clickOutside) }
        // The icon's window belongs to another process, so its clicks arrive here too, before the button acts.
        // Closing now would let the button open the panel again. A running system session is the exception:
        // macOS reports nothing for the second click.
        if MenuBarSession.isRunning(on: statusItem) { return close(.icon) }
        // The button may never hear of the click, for example when a menu bar tool has put another icon in this place.
        lateClose = Task { [weak self] in
            try? await Task.sleep(for: .milliseconds(300))
            if !Task.isCancelled { self?.close(.icon) }
        }
    }

    @objc private func focusMoved() {
        // The new key window is known only after this notification.
        DispatchQueue.main.async { [weak self] in
            guard let self, !self.monitors.isEmpty else { return }
            // Windows above the normal level belong to the panel: an alert, a popover, AutoFill suggestions.
            if let key = NSApp.keyWindow, key.level > .normal { return }
            // A press on the icon closes the panel by itself. Closing here first would make it open again.
            if NSEvent.pressedMouseButtons != 0, self.isPointerOnIcon { return }
            self.close(.focusLost)
        }
    }

    @objc private func menuEnded() {
        // A menu inside the panel swallows the click that dismisses it, so no other rule sees that click.
        guard NSEvent.pressedMouseButtons != 0, !panel.frame.contains(NSEvent.mouseLocation) else { return }
        close(.clickOutside)
    }

    @objc private func appActivated(_ notification: Notification) {
        let app = notification.userInfo?[NSWorkspace.applicationUserInfoKey] as? NSRunningApplication
        if app != .current { close(.appSwitch) }
    }

    @objc private func spaceChanged() {
        close(.spaceChange)
    }

    @objc private func screensChanged() {
        // Also posted when only the menu bar or the Dock hides or shows, which is no reason to close.
        if NSScreen.screens.map(\.frame) != screens { close(.screenChange) }
    }

    private var isPointerOnIcon: Bool { statusItem.iconFrame.contains(NSEvent.mouseLocation) }
}
