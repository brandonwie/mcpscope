import AppKit

/// Brings normal windows of a menu bar app to the front with the keyboard focus. The app has a Dock icon
/// and an app menu while such a window exists, and goes back to the menu bar when the last one closes.
@MainActor
final class WindowActivator: NSObject {
    private let windows = NSHashTable<NSWindow>.weakObjects()
    /// Most recent first.
    private var otherApps: [NSRunningApplication] = []
    private var lastReopen = -TimeInterval.infinity

    /// Create it when the app starts: it remembers which app was in front, to give the focus back later.
    override init() {
        super.init()
        remember(NSWorkspace.shared.frontmostApplication)
        NSWorkspace.shared.notificationCenter.addObserver(self, selector: #selector(appActivated), name: NSWorkspace.didActivateApplicationNotification, object: nil)
        let center = NotificationCenter.default
        center.addObserver(self, selector: #selector(windowWillClose), name: NSWindow.willCloseNotification, object: nil)
        center.addObserver(self, selector: #selector(appHidden), name: NSApplication.didHideNotification, object: nil)
    }

    func present(_ window: NSWindow) {
        windows.add(window)
        let becomesRegular = NSApp.activationPolicy() != .regular
        if becomesRegular { NSApp.setActivationPolicy(.regular) }
        if window.isMiniaturized { window.deminiaturize(nil) }
        window.makeKeyAndOrderFront(nil)
        takeFocus(for: window)
        if becomesRegular {
            // An app that was active before it became regular (macOS opened a link or the app itself) shows its
            // menus, but they do not react to clicks until the menu bar is drawn again.
            NSMenu.setMenuBarVisible(false)
            NSMenu.setMenuBarVisible(true)
        }
    }

    /// True right after this object has opened the app again. Then no person has asked for a window.
    var hasReopenedApp: Bool { ProcessInfo.processInfo.systemUptime - lastReopen < 2 }

    /// Brings the app to the front with this window, which must be on the screen already or appear right after this.
    ///
    /// `NSApp.activate()` is only a request. macOS 27 refuses it after a click on the status item, after a key
    /// press in a panel, and a second after a click. Naming the app that is in front works in all these cases.
    /// `NSApp.isActive` is no help: it is true while a non-activating panel has the keyboard.
    func takeFocus(for window: NSWindow) {
        guard let front = NSWorkspace.shared.frontmostApplication, front != .current else { return NSApp.activate() }
        NSRunningApplication.current.activate(from: front, options: [])

        DispatchQueue.main.asyncAfter(deadline: .now() + 0.4) { [weak self, weak window] in
            guard let self, let window, window.isVisible, NSWorkspace.shared.frontmostApplication == front else { return }
            // Refused. Opening the app again works like a double-click in Finder. macOS then also calls
            // applicationShouldHandleReopen, which may present the window again: that must not start another round.
            let time = ProcessInfo.processInfo.systemUptime
            guard time - self.lastReopen > 5 else { return }
            self.lastReopen = time
            let configuration = NSWorkspace.OpenConfiguration()
            configuration.activates = true
            NSWorkspace.shared.openApplication(at: Bundle.main.bundleURL, configuration: configuration)
        }
    }

    /// Shows a question that needs no window of the app, for example before quitting from the panel.
    func ask(_ alert: NSAlert) -> NSApplication.ModalResponse {
        // A log out must not wait for the answer.
        alert.window.preventsApplicationTerminationWhenModal = false
        takeFocus(for: alert.window)
        let answer = alert.runModal()
        if !hasWindow { giveFocusBack() }
        return answer
    }

    var hasWindow: Bool {
        windows.allObjects.contains { $0.isVisible || $0.isMiniaturized }
    }

    @objc private func windowWillClose(_ notification: Notification) {
        guard let window = notification.object as? NSWindow, windows.contains(window) else { return }
        windows.remove(window)
        guard !hasWindow else { return }
        giveFocusBack()
        NSApp.setActivationPolicy(.accessory)
    }

    /// An app that came to the front with a link or by opening it again stays in front after ⌘H, and the keyboard
    /// works nowhere.
    @objc private func appHidden() {
        giveFocusBack()
    }

    /// Left alone, macOS sometimes picks another app than the one the user came from, or none.
    private func giveFocusBack() {
        guard NSWorkspace.shared.frontmostApplication == .current else { return }
        // Asked again here: some menu bar tools are regular apps only while they are in use.
        let next = otherApps.first { !$0.isTerminated && $0.activationPolicy == .regular }
        next?.activate(from: .current, options: [])
    }

    @objc private func appActivated(_ notification: Notification) {
        remember(notification.userInfo?[NSWorkspace.applicationUserInfoKey] as? NSRunningApplication)
    }

    private func remember(_ app: NSRunningApplication?) {
        // Background helpers come to the front for a moment too. Only apps with a Dock icon count.
        guard let app, app != .current, app.activationPolicy == .regular else { return }
        otherApps.removeAll { $0 == app || $0.isTerminated }
        otherApps.insert(app, at: 0)
    }
}
