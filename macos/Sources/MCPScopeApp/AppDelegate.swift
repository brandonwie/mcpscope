import AppKit
import MCPScopeCore
import MCPScopeUI

/// Creates the parts of the app and connects them. There is one store, and the panel and the windows show it.
@MainActor
final class AppDelegate: NSObject, NSApplicationDelegate {
    private let service = BundledDaemonManager()
    private let activator = WindowActivator()
    private let loginItem = LoginItem()
    private lazy var store = AppStore(daemon: service, host: self)
    private lazy var menu = MainMenu(store: store, host: self)
    private lazy var statusItem = StatusItemController(store: store, host: self, activator: activator)
    private lazy var mainWindow = WindowController(.window, store: store) { [unowned self] in .main(store: store) }
    private lazy var settingsWindow = WindowController(.settings, store: store) { [unowned self] in
        .settings(store: store, loginItem: loginItem)
    }

    // MARK: - Start

    func applicationWillFinishLaunching(_ notification: Notification) {
        menu.install()
        // The icon is there at once. It does not wait for the service.
        _ = statusItem
    }

    func application(_ application: NSApplication, open links: [URL]) {
        if let link = links.first { store.open(link) }
    }

    func applicationDidFinishLaunching(_ notification: Notification) {
        store.start()
        // At login and for the installer the icon is enough. A link that starts the app comes before this
        // moment, and has opened a window already.
        guard !LoginItem.startsAppNow, !CommandLine.arguments.contains("--background"), !activator.hasWindow else { return }
        Task { await openFirstWindow() }
    }

    /// Waits a moment for the state, so that the window opens with its content. A new user starts at Connect.
    private func openFirstWindow() async {
        let place = store.route, limit = ContinuousClock.now + .milliseconds(400)
        while store.snapshot == nil, store.loadError == nil, ContinuousClock.now < limit {
            try? await Task.sleep(for: .milliseconds(20))
        }
        startAtConnect(from: place)
        // A link or a click in the panel can have opened a window meanwhile, and that one stays in front.
        if !activator.hasWindow { openWindow() }
        guard store.snapshot == nil else { return }
        await store.start().value
        startAtConnect(from: place)
    }

    private func startAtConnect(from place: Route) {
        if store.isFirstStart, store.route == place, !hasOpenSheet { store.route = .connect }
    }

    func applicationShouldHandleReopen(_ sender: NSApplication, hasVisibleWindows: Bool) -> Bool {
        if !activator.hasReopenedApp { openWindow() }
        return false
    }

    func applicationSupportsSecureRestorableState(_ app: NSApplication) -> Bool { true }

    // MARK: - End

    /// Log out, shut down and the installer end the app at once. The Dock sends its Quit in the same way, but
    /// there a person has chosen it.
    func applicationShouldTerminate(_ sender: NSApplication) -> NSApplication.TerminateReply {
        guard service.ownsService, isQuitFromDock else { return .terminateNow }
        quit()
        return .terminateCancel
    }

    private var isQuitFromDock: Bool {
        guard let event = NSAppleEventManager.shared().currentAppleEvent, event.eventID == AEEventID(kAEQuitApplication),
              let sender = event.attributeDescriptor(forKeyword: AEKeyword(keySenderPIDAttr))?.int32Value else { return false }
        return NSRunningApplication(processIdentifier: sender)?.bundleIdentifier == "com.apple.dock"
    }

    func applicationWillTerminate(_ notification: Notification) {
        store.stop()
        service.stopIfOwned()
    }
}

// MARK: - What the store and the views ask for

extension AppDelegate: AppHost {
    func openWindow() {
        closePanel()
        activator.present(mainWindow.open())
    }

    var hasOpenSheet: Bool { mainWindow.window?.attachedSheet != nil }

    func openSettings() {
        closePanel()
        activator.present(settingsWindow.open())
    }

    func closePanel() {
        statusItem.closePanel()
    }

    func open(_ page: URL) {
        NSWorkspace.shared.open(page)
    }

    func chooseFolder(title: String, message: String) async -> URL? {
        guard let window = mainWindow.window, !hasOpenSheet else { return nil }
        let chooser = NSOpenPanel()
        chooser.title = title
        chooser.message = message
        chooser.prompt = "Choose"
        chooser.canChooseFiles = false
        chooser.canChooseDirectories = true
        return await chooser.beginSheetModal(for: window) == .OK ? chooser.url : nil
    }

    /// Asks once when the service would stop with the app.
    func quit() {
        closePanel()
        guard service.ownsService else { return NSApp.terminate(nil) }
        // The question comes after the current event. It would block the main actor from inside of a task.
        RunLoop.main.perform(inModes: [.common]) { [self] in MainActor.assumeIsolated { askToQuit() } }
    }

    private func askToQuit() {
        guard NSApp.modalWindow == nil else { return }
        let question = store.quitQuestion, alert = NSAlert()
        var answers: [(title: String, action: () -> Void)] = [("Quit", { NSApp.terminate(nil) }), ("Cancel", {})]
        if question.offersToKeepService { answers.insert(("Keep Service Running and Quit", keepServiceAndQuit), at: 0) }
        alert.messageText = question.title
        alert.informativeText = question.text
        // The first button gets the Return key, unless it is a destructive one.
        for answer in answers { alert.addButton(withTitle: answer.title).hasDestructiveAction = question.isDestructive && answer.title == "Quit" }
        let button = activator.ask(alert).rawValue - NSApplication.ModalResponse.alertFirstButtonReturn.rawValue
        if answers.indices.contains(button) { answers[button].action() }
    }

    private func keepServiceAndQuit() {
        Task {
            await store.setKeepsRunning(true).value
            // The window says why it did not work.
            if store.keepsRunning { NSApp.terminate(nil) } else { openWindow() }
        }
    }
}
