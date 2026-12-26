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
    /// The app waits for its last changes, and then all of them are written.
    private var isQuitting = false, isReadyToQuit = false
    /// When the user began to log out or to shut the Mac down.
    private var sessionEnd: Date?

    // MARK: - Start

    private var earlierCopy: NSRunningApplication?
    private var firstLink: URL?

    func applicationWillFinishLaunching(_ notification: Notification) {
        // A copy with its own state folder can run alongside the regular one.
        if service.supportsLaunchAgent, let id = Bundle.main.bundleIdentifier {
            let current = NSRunningApplication.current.launch
            earlierCopy = NSRunningApplication.runningApplications(withBundleIdentifier: id)
                .filter { !$0.isTerminated && $0.launch.precedes(current) }
                .min { $0.launch.precedes($1.launch) }
        }
        if earlierCopy == nil { installMenus() }
    }

    private func installMenus() {
        menu.install()
        // The icon is there at once. It does not wait for the service.
        _ = statusItem
    }

    func application(_ application: NSApplication, open links: [URL]) {
        if earlierCopy != nil { firstLink = links.first }
        else if let link = links.first { store.open(link) }
    }

    func applicationDidFinishLaunching(_ notification: Notification) {
        let background = LoginItem.startsAppNow || CommandLine.arguments.contains("--background")
        if let other = earlierCopy {
            if !other.isTerminated {
                if let request = other.launch.request(link: firstLink, background: background) {
                    do { _ = try request.sendEvent(options: [.noReply, .neverInteract], timeout: 1) }
                    catch { other.activate(from: .current, options: []) }
                }
                NSApp.terminate(nil)
                return
            }
            // The other copy quit between the two launch events.
            earlierCopy = nil
            installMenus()
            if let firstLink { store.open(firstLink) }
        }
        store.start()
        guard !background, !activator.hasWindow else { return }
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
        if earlierCopy == nil, !activator.hasReopenedApp { openWindow() }
        return false
    }

    func applicationSupportsSecureRestorableState(_ app: NSApplication) -> Bool { true }

    // MARK: - End

    /// The app first writes what the user has seen on the screen. The Dock sends its Quit in the same way as the installer, but there
    /// a person has chosen it, who can also say what happens to the service.
    func applicationShouldTerminate(_ sender: NSApplication) -> NSApplication.TerminateReply {
        if earlierCopy != nil || isReadyToQuit { return .terminateNow }
        if isEndOfSession { return endWithSession() }
        if service.ownsService, quitSender == "com.apple.dock" {
            quit()
        } else if store.isChanging {
            quitAfterChanges()
        } else {
            return .terminateNow
        }
        return .terminateCancel
    }

    /// Nobody wants to wait for this app at a logout or a shutdown, and a Cancel would stop that. So the changes get five seconds,
    /// and the next start tells what is missing.
    private func endWithSession() -> NSApplication.TerminateReply {
        guard store.isChanging, sessionEnd == nil else { return .terminateNow }
        let start = Date()
        sessionEnd = start
        // macOS waits for the answer in a run loop of its own. This timer runs in it no matter what the main actor does.
        RunLoop.main.add(Timer(timeInterval: 0.05, repeats: true) { [store] timer in
            MainActor.assumeIsolated {
                guard !store.isChanging || start.timeIntervalSinceNow < -5 else { return }
                timer.invalidate()
                NSApp.reply(toApplicationShouldTerminate: true)
            }
        }, forMode: .common)
        return .terminateLater
    }

    /// The question of another program to quit. Nil for the Quit of this app.
    private var quitEvent: NSAppleEventDescriptor? {
        let event = NSAppleEventManager.shared().currentAppleEvent
        return event?.eventID == AEEventID(kAEQuitApplication) ? event : nil
    }

    private var quitSender: String? {
        let sender = quitEvent?.attributeDescriptor(forKeyword: AEKeyword(keySenderPIDAttr))?.int32Value
        return sender.flatMap { NSRunningApplication(processIdentifier: $0)?.bundleIdentifier }
    }

    /// Log out, restart and shut down. Only for these the event has a reason, and they come from the login window.
    private var isEndOfSession: Bool {
        let reason = AEKeyword(kAEQuitReason)
        return quitEvent?.attributeDescriptor(forKeyword: reason) != nil || quitEvent?.paramDescriptor(forKeyword: reason) != nil
            || quitSender == "com.apple.loginwindow"
    }

    func applicationWillTerminate(_ notification: Notification) {
        guard earlierCopy == nil else { return }
        store.stop(sessionEnded: sessionEnd)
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
        guard service.ownsService else { return quitAfterChanges() }
        // The question comes after the current event. It would block the main actor from inside of a task.
        RunLoop.main.perform(inModes: [.common]) { [self] in MainActor.assumeIsolated { askToQuit() } }
    }

    private func askToQuit() {
        guard NSApp.modalWindow == nil, !isQuitting else { return }
        let question = store.quitQuestion, alert = NSAlert()
        var answers: [(title: String, action: () -> Void)] = [("Quit", quitAfterChanges), ("Cancel", {})]
        if question.offersToKeepService { answers.insert(("Keep Service Running and Quit", keepServiceAndQuit), at: 0) }
        alert.messageText = question.title
        alert.informativeText = question.text
        // The first button gets the Return key, unless it is a destructive one.
        for answer in answers { alert.addButton(withTitle: answer.title).hasDestructiveAction = question.isDestructive && answer.title == "Quit" }
        let button = activator.ask(alert).rawValue - NSApplication.ModalResponse.alertFirstButtonReturn.rawValue
        if answers.indices.contains(button) { answers[button].action() }
    }

    /// The app stays when the service does not answer without it.
    private func keepServiceAndQuit() {
        store.setKeepsRunning(true)
        quitAfterChanges()
    }

    private func quitAfterChanges() {
        guard !isQuitting else { return }
        isQuitting = true
        Task {
            isReadyToQuit = await store.finishChanges()
            if isReadyToQuit { NSApp.terminate(nil) }
            // The app is still here, so the user has to do something first.
            (isQuitting, isReadyToQuit) = (false, false)
        }
    }
}


private extension NSRunningApplication {
    var launch: AppLaunch { AppLaunch(pid: processIdentifier, date: launchDate) }
}
