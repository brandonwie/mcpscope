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
    /// When the panel opened, and under which icon.
    private var opening = (time: -TimeInterval.infinity, icon: NSRect.zero)

    init(panel: NSPanel, statusItem: NSStatusItem, close: @escaping (Reason) -> Void) {
        self.panel = panel
        self.statusItem = statusItem
        self.close = close
    }

    func start(under icon: NSRect) {
        opening = (ProcessInfo.processInfo.systemUptime, icon)
        let buttons: NSEvent.EventTypeMask = [.leftMouseDown, .rightMouseDown, .otherMouseDown]
        // Sees clicks in other apps and in the menu bar. Needs no permission, unlike a monitor for keys.
        let clicks = NSEvent.addGlobalMonitorForEvents(matching: buttons) { [weak self] _ in
            MainActor.assumeIsolated { self?.mouseDownElsewhere() }
        }
        // Sees clicks in this app. Many of them move no focus, such as a right click or a click on a window button.
        // They still do their work: they pass through.
        let ownClicks = NSEvent.addLocalMonitorForEvents(matching: buttons) { [weak self] event in
            MainActor.assumeIsolated { self?.mouseDown(in: event.window) }
            return event
        }
        // The content comes first: Escape may clear a search or close a popover. macOS 27 would end its session
        // before the content sees the key, so the window gets it directly.
        let escape = NSEvent.addLocalMonitorForEvents(matching: .keyDown) { event in
            guard event.keyCode == 53, let window = event.window else { return event }
            window.sendEvent(event)
            return nil
        }
        monitors = [clicks, ownClicks, escape].compactMap { $0 }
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
        guard statusItem.iconFrame.contains(NSEvent.mouseLocation) else { return close(.clickOutside) }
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

    /// A click in the app's own menu bar has no window. Only older systems tell this app about it.
    private func mouseDown(in window: NSWindow?) {
        if window.map(belongsToPanel) != true { close(.clickOutside) }
    }

    /// With two screens, the click on the icon can also change the screen where the user works. macOS then brings the app there to the
    /// front, and this app can hear of it when the panel is open already. That is no reason to close.
    private var isSameClick: Bool {
        guard NSScreen.screens.count > 1, ProcessInfo.processInfo.systemUptime - opening.time < 0.6 else { return false }
        return opening.icon.insetBy(dx: -8, dy: -10).contains(NSEvent.mouseLocation)
    }

    @objc private func focusMoved() {
        // The new key window is known only after this notification.
        DispatchQueue.main.async { [weak self] in
            guard let self, !self.monitors.isEmpty, NSApp.keyWindow.map(self.belongsToPanel) != true else { return }
            if self.isSameClick { return self.panel.makeKey() }
            self.close(.focusLost)
        }
    }

    /// The panel, and what opens above it: a popover, AutoFill suggestions. Older systems also give the icon a window
    /// of this app. All these are above the level of normal windows.
    private func belongsToPanel(_ window: NSWindow) -> Bool {
        window.level > .normal
    }

    @objc private func menuEnded() {
        // A menu inside the panel swallows the click that dismisses it, so no other rule sees that click.
        let pointer = NSEvent.mouseLocation
        // Over the icon, macOS 15 and 26 end the menu when the mouse button goes up, not down.
        let sinceClick = min(
            CGEventSource.secondsSinceLastEventType(.combinedSessionState, eventType: .leftMouseUp),
            CGEventSource.secondsSinceLastEventType(.combinedSessionState, eventType: .rightMouseUp)
        )
        let icon = statusItem.iconFrame
        let onIcon = (!icon.isEmpty && icon.insetBy(dx: -2, dy: -4).contains(pointer))
            || (!opening.icon.isEmpty && opening.icon.insetBy(dx: -2, dy: -4).contains(pointer))
        if onIcon, NSEvent.pressedMouseButtons != 0 || sinceClick < 0.3 { return close(.icon) }
        guard NSEvent.pressedMouseButtons != 0, !panel.frame.contains(pointer) else { return }
        close(.clickOutside)
    }

    @objc private func appActivated(_ notification: Notification) {
        let app = notification.userInfo?[NSWorkspace.applicationUserInfoKey] as? NSRunningApplication
        guard app != .current else { return }
        // The other app has taken the keyboard.
        if isSameClick { return panel.makeKey() }
        close(.appSwitch)
    }

    @objc private func spaceChanged() {
        close(.spaceChange)
    }

    @objc private func screensChanged() {
        // Also posted when only the menu bar or the Dock hides or shows, which is no reason to close.
        if NSScreen.screens.map(\.frame) != screens { close(.screenChange) }
    }
}
