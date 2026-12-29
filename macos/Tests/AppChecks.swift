import AppKit
import MCPScopeCore
import MCPScopeUI

/// Checks the AppKit controllers with hidden windows and in-memory fixtures.
/// The background launch uses a hidden icon and a test service in its own empty state folder.
@main
@MainActor
struct AppChecks {
    static func main() async throws {
        // The first call decides the class of the one application object.
        guard let app = CheckApplication.shared as? CheckApplication else {
            throw CheckFailure(description: "another application object exists already")
        }
        app.setActivationPolicy(.accessory)

        let checks: [(name: String, run: @MainActor (CheckApplication) async throws -> Void)] = [
            ("the shapes of the menu bar icon", checkGlyphs),
            ("the place of a hidden icon", checkHiddenIcon),
            ("the names of the windows", checkSurfaceNames),
            ("the life of a window", checkWindowLife),
            ("the main and settings windows", checkWindows),
            ("quitting without a window", checkQuietExit),
            ("a missing command line tool", checkUnavailableBackend),
            ("the background of the panel", checkPanelSurface),
            ("the edited fields", checkEditedFields),
            ("the closing rules", checkClosingRules),
            ("the items of the main menu", checkMenuItems),
            ("the actions of the main menu", checkMenuActions),
            ("the menu behind a form", checkMenuBehindForm),
            ("Find", checkFind),
            ("Undo", checkUndo),
            ("the service of somebody else", checkForeignService),
            ("the app's own service", checkOwnedService),
        ]
        var failures = 0
        for check in checks {
            (app.fixedKeyWindow, app.fixedWindows) = (nil, nil)
            do {
                try await check.run(app)
                // AppKit keeps a zero-height status bar window even for a hidden icon.
                let visible = app.windows.filter { $0.isVisible && (!$0.frame.isEmpty || $0.surface != nil) }
                try expect(visible.isEmpty, "no visible windows, found \(visible.map { "\(type(of: $0)) \($0.frame)" })")
                print("AppChecks: ok: \(check.name)")
            } catch {
                failures += 1
                fputs("AppChecks: FAIL: \(check.name): \(error)\n", stderr)
            }
        }
        guard failures == 0 else { exit(1) }
        print("AppChecks: PASS (\(checks.count) checks)")
    }

    // MARK: - Icon

    static func checkGlyphs(_ app: CheckApplication) throws {
        // Points inside of the 18 by 18 image, from the upper left corner.
        let upperFirst = (x: 3, y: 5), lowerFirst = (x: 3, y: 11), upperLast = (x: 15, y: 6), lowerLast = (x: 15, y: 11)
        let betweenSwitches = (x: 12, y: 5), besideSlash = (x: 7, y: 8), lowerMiddle = (x: 9, y: 12), dot = (x: 15, y: 14)

        let running = try Pixels(StatusGlyph.running)
        try expect(running.isFilled(upperFirst) && !running.isFilled(lowerFirst), "the first switch of the running icon is up")
        try expect(!running.isFilled(upperLast) && running.isFilled(lowerLast), "the last switch of the running icon is down")
        try expect(!running.isFilled(betweenSwitches) && running.isFilled(besideSlash), "nothing crosses out the running icon")

        let needsUser = try Pixels(StatusGlyph.needsUser)
        try expect(needsUser.isFilled(upperFirst) && !needsUser.isFilled(lowerFirst), "the first switch stays when the user is needed")
        try expect(needsUser.isFilled(upperLast) && !needsUser.isFilled(lowerLast) && needsUser.isFilled(dot),
                   "an exclamation mark, with a gap above its dot")

        let stopped = try Pixels(StatusGlyph.stopped)
        try expect(stopped.isFilled(betweenSwitches) && !stopped.isFilled(besideSlash), "a slash with a gap beside it")
        try expect(stopped.isFilled(lowerMiddle) && !running.isFilled(lowerMiddle), "the switches of the stopped icon are solid")
    }

    static func checkHiddenIcon(_ app: CheckApplication) throws {
        let item = DetachedStatusItem.shared
        try expect(item.iconFrame == .zero, "an icon without a button has no frame")
        guard let home = NSScreen.screens.first else {
            return try expect(item.place == nil, "no place without a screen")
        }
        guard let icon = item.place?.icon else { throw CheckFailure(description: "a hidden icon has no place on the screen") }
        try expect(icon.size == NSSize(width: 32, height: 24), "a stand-in of 32 by 24 points, not \(icon.size)")
        // With more screens the pointer can move the stand-in to another menu bar.
        if NSScreen.screens.count == 1 {
            let corner = NSPoint(x: home.visibleFrame.maxX - 40, y: home.visibleFrame.maxY)
            try expect(icon.origin == corner, "the stand-in is at \(corner), not at \(icon.origin)")
        }
    }

    // MARK: - Windows

    static func checkSurfaceNames(_ app: CheckApplication) throws {
        let window = makeWindow()
        try expect(window.surface == nil, "a window without a name is no surface")
        window.surface = .settings
        try expect(window.identifier?.rawValue == "settings" && window.surface == .settings, "the name of the settings window")
        window.identifier = NSUserInterfaceItemIdentifier("about")
        try expect(window.surface == nil, "a window of macOS is no surface")
        window.surface = .panel
        window.surface = nil
        try expect(window.identifier == nil, "a surface can lose its name")
    }

    static func checkWindowLife(_ app: CheckApplication) throws {
        let host = RecordingHost(), store = makeStore(host)
        var made = 0
        let controller = WindowController(.window, store: store) {
            made += 1
            return makeWindow()
        }
        try expect(controller.window == nil && made == 0, "no window before the first opening")

        let first = controller.open()
        try expect(controller.open() === first && made == 1, "a second opening gives the same window")
        try expect(first.delegate === controller && first.surface == .window, "the controller owns its window")
        try expect(!first.isReleasedWhenClosed && !first.isRestorable && first.tabbingMode == .disallowed, "the settings of the window")
        store.askToSignOut(of: "linear")
        try expect(store.confirmation != nil && host.calls.isEmpty, "the store asks in the window that is open already")

        let sheet = makeWindow(), place = NSRect(x: 10, y: 20, width: 300, height: 0)
        sheet.preventsApplicationTerminationWhenModal = true
        try expect(controller.window(first, willPositionSheet: sheet, using: place) == place, "a sheet stays where macOS puts it")
        try expect(!sheet.preventsApplicationTerminationWhenModal, "a log out does not wait for a sheet")

        first.close()
        try expect(controller.window == nil, "the controller lets go of a closed window")
        try expect(store.confirmation == nil, "a question goes with its window")
        store.askToSignOut(of: "linear")
        try expect(host.calls == ["openWindow"], "a question after that opens the window, not \(host.calls)")

        let second = controller.open()
        try expect(second !== first && made == 2, "the next opening makes a new window")
        second.close()
    }

    static func checkWindows(_ app: CheckApplication) throws {
        let store = makeStore(RecordingHost())
        defer { store.stop() }
        let main = NSWindow.main(store: store), settings = NSWindow.settings(store: store, loginItem: MemoryLoginItem())
        defer {
            // Each controller closes its own window in the app.
            for window in [main, settings] {
                window.isReleasedWhenClosed = false
                window.setFrameAutosaveName("")
                window.close()
            }
        }
        // SwiftUI can already have replaced the initial app title with the navigation title.
        try expect(["MCPScope", store.section.title].contains(main.title) && settings.title == "MCPScope Settings",
                   "main and settings titles, got \(main.title) and \(settings.title)")
        try expect(main.frameAutosaveName == "MCPScopeMain" && settings.frameAutosaveName == "MCPScopeSettings",
                   "the two windows remember different positions")
        try expect(main.styleMask.contains([.miniaturizable, .resizable]) && main.collectionBehavior.contains(.fullScreenPrimary),
                   "the main window can be resized, minimized and used full screen")
        try expect(!settings.styleMask.contains(.resizable) && !settings.collectionBehavior.contains(.fullScreenPrimary),
                   "settings use the size of the form")
        for window in [main, settings] {
            try expect(window.contentViewController != nil && !window.frame.isEmpty && !window.isVisible,
                       "a hidden window with content before its first presentation")
        }
    }

    static func checkQuietExit(_ app: CheckApplication) async throws {
        let delegate = AppDelegate()
        try expect(delegate.applicationSupportsSecureRestorableState(app), "only secure restoration is supported")
        try expect(!delegate.hasOpenSheet && !LoginItem.startsAppNow, "there is no sheet or login event")
        let choice = await delegate.chooseFolder(title: "Test", message: "Test")
        try expect(choice == nil, "no folder picker before opening a window")
        delegate.application(app, open: [])
        try expect(delegate.applicationShouldTerminate(app) == .terminateNow, "an idle app can quit immediately")
        delegate.applicationWillTerminate(Notification(name: NSApplication.willTerminateNotification, object: app))
    }

    /// When the executable is missing, reading and changing settings must report the
    /// original cause. An empty successful result would look like a fresh installation.
    static func checkUnavailableBackend(_ app: CheckApplication) async throws {
        let backend: any Backend = UnavailableBackend(CLIRunnerError.binaryNotFound)
        var stream = backend.events().makeAsyncIterator()
        try expect(await stream.next() == .unsupported, "unsupported events when the tool is missing")
        try expect(await stream.next() == nil, "the event stream ends without retrying")
        func refuses<T>(_ operation: () async throws -> T, line: UInt = #line) async throws {
            do {
                _ = try await operation()
                throw CheckFailure(description: "line \(line): expected an unavailable command")
            } catch CLIRunnerError.binaryNotFound {}
        }
        try await refuses { try await backend.status() }
        try await refuses { try await backend.doctor() }
        try await refuses { try await backend.syncBroker() }
        try await refuses { try await backend.toggle(repo: "web", server: "notes", enabled: true, exposure: "gateway", approveStdio: false) }
        try await refuses { try await backend.verify(repo: "web", server: "notes", killTest: true) }
        try await refuses { try await backend.loginBroker(server: "notes") }
        try await refuses { try await backend.logoutBroker(server: "notes") }
        try await refuses { try await backend.setTier2Cache(enabled: true) }
        try await refuses { try await backend.renderAll() }
        try await refuses { try await backend.render(repo: "web") }
        try await refuses { try await backend.restore(backupID: "example") }
        try await refuses { try await backend.deleteBackups(ids: ["example"], accepting: [:]) }
        try await refuses { try await backend.takeOff(server: "notes", repo: "web") }
        try await refuses { try await backend.removeRepo(slug: "web", clean: true) }
        try await refuses { try await backend.removeServer(name: "notes") }
        try await refuses { try await backend.setAgents(repo: "web", agents: ["codex"]) }
        try await refuses { try await backend.disallow(server: "notes") }
        try await refuses { try await backend.removeKeys(of: "notes") }
        try await refuses { try await backend.migrateHome(dryRun: true) }
        try await refuses { try await backend.installCLILink() }
        try await refuses { try await backend.uninstallCLILink() }
        try await refuses { try await backend.installService() }
        try await refuses { try await backend.restartService() }
        try await refuses { try await backend.uninstallService() }
    }

    static func checkPanelSurface(_ app: CheckApplication) throws {
        let content = NSView(), surface = PanelSurface(content: content), window = makeWindow()
        window.contentView = surface
        for size in [NSSize(width: 320, height: 200), NSSize(width: 320, height: 460)] {
            window.setContentSize(size)
            surface.layoutSubtreeIfNeeded()
            try expect(content.isDescendant(of: surface), "the content is in the panel")
            let frame = content.convert(content.bounds, to: surface)
            try expect(frame == NSRect(origin: .zero, size: size), "the content fills \(size), not \(frame)")
        }
    }

    // MARK: - Keyboard focus

    static func checkEditedFields(_ app: CheckApplication) throws {
        let window = makeWindow(), edited = NSTextField(string: "alpha beta"), other = NSTextField(string: "gamma")
        window.contentView?.addSubview(edited)
        window.contentView?.addSubview(other)
        app.fixedWindows = [window]
        let selection = NSRange(location: 6, length: 4)
        try expect(window.makeFirstResponder(edited), "the field takes the keyboard")
        edited.currentEditor()?.selectedRange = selection

        let fields = EditedFields()
        window.makeFirstResponder(nil)
        try expect(edited.currentEditor() == nil, "the field has lost the editor")
        fields.resume()
        try expect(edited.currentEditor()?.selectedRange == selection, "the field has its editor and its selection again")

        window.makeFirstResponder(other)
        fields.resume()
        try expect(other.currentEditor() != nil && edited.currentEditor() == nil, "a field that the user has moved to keeps the keyboard")
    }

    static func checkClosingRules(_ app: CheckApplication) async throws {
        let panel = NSPanel(contentRect: NSRect(x: 0, y: 0, width: 100, height: 100), styleMask: [.borderless, .nonactivatingPanel],
                            backing: .buffered, defer: true)
        panel.isReleasedWhenClosed = false
        var reasons: [ClosingRules.Reason] = []
        let rules = ClosingRules(panel: panel, statusItem: DetachedStatusItem.shared) { reasons.append($0) }
        // Far from the pointer, so that no change looks like a part of the click on the icon.
        rules.start(under: NSRect(x: -100_000, y: -100_000, width: 24, height: 24))
        defer { rules.stop() }
        let center = NotificationCenter.default, workspace = NSWorkspace.shared.notificationCenter
        func activate(_ app: NSRunningApplication?) {
            workspace.post(name: NSWorkspace.didActivateApplicationNotification, object: NSWorkspace.shared,
                           userInfo: app.map { [NSWorkspace.applicationUserInfoKey: $0] })
        }

        activate(.current)
        center.post(name: NSApplication.didChangeScreenParametersNotification, object: app)
        try expect(reasons.isEmpty, "this app and the same screens close nothing, not \(reasons)")
        activate(nil)
        workspace.post(name: NSWorkspace.activeSpaceDidChangeNotification, object: NSWorkspace.shared)
        try expect(reasons == [.appSwitch, .spaceChange], "another app and another space close the panel, not \(reasons)")

        reasons = []
        let popover = makeWindow(), document = makeWindow()
        popover.level = .popUpMenu
        app.fixedKeyWindow = popover
        center.post(name: NSWindow.didResignKeyNotification, object: panel)
        await nextTurn()
        try expect(reasons.isEmpty, "a popover above the panel may take the keyboard")
        app.fixedKeyWindow = document
        center.post(name: NSWindow.didResignKeyNotification, object: panel)
        await nextTurn()
        try expect(reasons == [.focusLost], "a normal window that takes the keyboard closes the panel, not \(reasons)")

        reasons = []
        center.post(name: NSWindow.didResignKeyNotification, object: panel)
        rules.stop()
        workspace.post(name: NSWorkspace.activeSpaceDidChangeNotification, object: NSWorkspace.shared)
        await nextTurn()
        try expect(reasons.isEmpty, "nothing closes a panel that is closed already, not \(reasons)")
    }

    // MARK: - Main menu

    static func checkMenuItems(_ app: CheckApplication) throws {
        let menu = MenuFixture()
        let bar = app.mainMenu?.items.compactMap(\.submenu) ?? []
        try expect(bar.map(\.title) == ["MCPScope", "File", "Edit", "View", "Window", "Help"], "the menus in the order of macOS")
        try expect(app.windowsMenu === bar[4] && app.helpMenu === bar[5], "macOS knows the Window and the Help menu")

        let keys = [
            "Settings…": ",", "Quit MCPScope": "q", "Connect Repository…": "o", "Undo": "z", "Find": "f",
            "Overview": "1", "Global": "2", "Servers": "3", "Activity": "4", "Repositories": "5", "Connect": "6", "Health": "7", "Backups": "8",
            "Refresh": "r", "MCPScope": "0", "MCPScope Help": "?", "Report an Issue": "",
        ]
        let own = menu.ownItems
        try expect(own.count == keys.count, "\(keys.count) items of the app, not \(own.count)")
        for item in own {
            try expect(keys[item.title] == item.keyEquivalent && item.keyEquivalentModifierMask == .command, "the shortcut of \(item.title)")
            try expect(item.action.map { menu.main.responds(to: $0) } == true, "an action for \(item.title)")
        }
    }

    static func checkMenuActions(_ app: CheckApplication) throws {
        let menu = MenuFixture(), host = menu.host, store = menu.store
        for (title, call) in [("Settings…", "openSettings"), ("MCPScope", "openWindow"), ("Quit MCPScope", "quit"),
                              ("MCPScope Help", "https://github.com/brandonwie/mcpscope#readme"),
                              ("Report an Issue", "https://github.com/brandonwie/mcpscope/issues/new")] {
            host.calls = []
            try menu.choose(title)
            try expect(host.calls == [call], "\(title) asks for \(call), not for \(host.calls)")
        }

        host.calls = []
        let health = try menu.item("Health"), overview = try menu.item("Overview")
        try expect(menu.main.validateMenuItem(overview) && overview.state == .on, "a check mark at the section of the window")
        try menu.choose("Health")
        try expect(store.section == .health && host.calls == ["openWindow"], "the View menu opens a section")
        try expect(menu.main.validateMenuItem(health) && health.state == .on, "the check mark at the new section")
        try expect(menu.main.validateMenuItem(overview) && overview.state == .off, "no check mark at the old section")

        host.hasOpenSheet = true
        try menu.choose("Overview")
        try expect(store.section == .health && host.calls == ["openWindow", "openWindow"], "an open form keeps its section and comes to the front")
        host.hasOpenSheet = false
        try menu.choose("Connect Repository…")
        try expect(store.route == .connect, "Connect Repository goes to Connect")

        try expect(!store.isPending(.global(.refresh)), "no refresh before the user asks for it")
        try menu.choose("Refresh")
        try expect(store.isPending(.global(.refresh)), "Refresh reads the state again")
    }

    static func checkMenuBehindForm(_ app: CheckApplication) throws {
        let menu = MenuFixture(), window = makeWindow(.window)
        let changing = try [menu.item("Servers"), menu.item("Connect Repository…")], settings = try menu.item("Settings…")
        app.fixedKeyWindow = window
        try expect(changing.allSatisfy(menu.main.validateMenuItem), "the page can change in a normal window")
        window.actsAsSheet = true
        try expect(!changing.contains(where: menu.main.validateMenuItem), "the page behind a form cannot change")
        try expect(menu.main.validateMenuItem(settings), "the settings open also while a form is open")
    }

    static func checkFind(_ app: CheckApplication) throws {
        let menu = MenuFixture(), window = makeWindow(.window), find = try menu.item("Find")
        try expect(!menu.main.validateMenuItem(find), "no Find without a window")
        app.fixedKeyWindow = window
        try expect(!menu.main.validateMenuItem(find), "no Find on a page without a search field")

        let group = NSView(frame: NSRect(x: 0, y: 0, width: 300, height: 100))
        let search = NSSearchField(frame: NSRect(x: 0, y: 0, width: 200, height: 24))
        group.addSubview(search)
        window.contentView?.addSubview(group)
        try expect(menu.main.validateMenuItem(find), "Find sees a search field deep in the page")
        try expect(search.currentEditor() == nil, "the search field does not have the keyboard yet")
        try menu.choose("Find")
        try expect(search.currentEditor() != nil, "Find gives the keyboard to the search field")
    }

    static func checkUndo(_ app: CheckApplication) async throws {
        let menu = MenuFixture(), store = menu.store, undo = try menu.item("Undo")
        let window = makeWindow(.window), text = UndoableText(), settings = makeWindow(.settings)
        func isPossible() -> Bool { menu.main.validateMenuItem(undo) }
        func typed() { NotificationCenter.default.post(name: NSText.didChangeNotification, object: text) }

        window.contentView?.addSubview(text)
        try expect(window.makeFirstResponder(text), "the text takes the keyboard")
        app.fixedKeyWindow = window
        try expect(!isPossible() && undo.title == "Undo", "nothing to undo in a new text")

        text.writeUndoably("alpha")
        typed()
        try expect(isPossible() && undo.title == text.manager.undoMenuItemTitle, "the text says what Undo does, not \(undo.title)")

        await store.setPaused(true, server: "linear").value
        try expect(isPossible() && undo.title == "Undo Last Switch", "a switch after the typing comes first, not \(undo.title)")
        try expect(undo.toolTip == "linear is paused everywhere", "the menu names the switch, not \(undo.toolTip ?? "nothing")")
        app.fixedKeyWindow = settings
        try expect(!isPossible() && undo.title == "Undo" && undo.toolTip == nil, "the settings do not show the switches")

        app.fixedKeyWindow = window
        typed()
        try expect(isPossible() && undo.title == text.manager.undoMenuItemTitle, "typing after the switch comes first, not \(undo.title)")
        try menu.choose(undo)
        try expect(text.string.isEmpty && store.lastSwitch != nil, "Undo takes back the typing and leaves the switch")

        try expect(isPossible() && undo.title == "Undo Last Switch", "then the switch is the next")
        try menu.choose(undo)
        try expect(store.lastSwitch == nil && !isPossible(), "nobody undoes an undo")
    }

    // MARK: - Service

    /// Nothing here starts a process: a service answers at the socket whenever the manager looks for one to start.
    static func checkForeignService(_ app: CheckApplication) async throws {
        let folder = FileManager.default.temporaryDirectory.appendingPathComponent("ac-\(UUID().uuidString.prefix(8))")
        try FileManager.default.createDirectory(at: folder.appendingPathComponent("run"), withIntermediateDirectories: true)
        defer { try? FileManager.default.removeItem(at: folder) }
        let variable = "MCPSCOPE_STATE_DIR", before = ProcessInfo.processInfo.environment[variable]
        defer { if let before { setenv(variable, before, 1) } else { unsetenv(variable) } }

        // Only the path counts here. Nothing looks into the folder.
        setenv(variable, FileManager.default.homeDirectoryForCurrentUser.path + "/.mcpscope/./", 1)
        try expect(BundledDaemonManager().supportsLaunchAgent, "another spelling of the usual folder is the usual folder")
        setenv(variable, folder.path, 1)
        let manager = BundledDaemonManager(), path = folder.appendingPathComponent("run/mcpscope.sock").path
        try expect(!manager.supportsLaunchAgent, "no LaunchAgent for a folder of its own")
        try await manager.stopForHandoff()

        let socket = try listen(at: path)
        defer { close(socket) }
        // Before the socket closes. Otherwise the manager would start a service of its own.
        defer { manager.stopIfOwned() }
        await manager.ensureRunning()
        try expect(!manager.ownsService && manager.whyItEnded == nil, "the app does not own a service that ran before")
        do {
            try await manager.stopForHandoff()
        } catch CLIRunnerError.executionFailed(_, let message) {
            let name = (path as NSString).abbreviatingWithTildeInPath
            return try expect(message.contains(name), "the error names \(name), not only: \(message)")
        }
        throw CheckFailure(description: "expected: the app does not take the place of the service of somebody else")
    }

    /// Start a real child against an empty catalog and an ephemeral loopback port. Its identity
    /// distinguishes a repeated start from a restart. Never use an installed copy of the CLI.
    static func checkOwnedService(_ app: CheckApplication) async throws {
        let fm = FileManager.default, env = ProcessInfo.processInfo.environment
        let binary = URL(fileURLWithPath: CommandLine.arguments[0]).deletingLastPathComponent().appendingPathComponent("mcpscope")
        guard env["MCPSCOPE_TEST_CLI"] == binary.path, fm.isExecutableFile(atPath: binary.path),
              env["MCPSCOPE_BIN"] == "/usr/bin/false", let home = env["HOME"], home == env["CFFIXED_USER_HOME"],
              URL(fileURLWithPath: home).resolvingSymlinksInPath() == fm.homeDirectoryForCurrentUser.resolvingSymlinksInPath() else {
            throw CheckFailure(description: "expected the isolated home and the test CLI supplied by the coverage runner")
        }
        let state = URL(fileURLWithPath: home).appendingPathComponent("child")
        try fm.createDirectory(at: state, withIntermediateDirectories: false, attributes: [.posixPermissions: 0o700])
        let manifest = state.appendingPathComponent("manifest.json")
        let overrides = ["MCPSCOPE_BIN": binary.path, "MCPSCOPE_STATE_DIR": state.path,
                         "MCPSCOPE_HOME": state.path, "MCPSCOPE_MANIFEST": manifest.path]
        for (key, value) in overrides { setenv(key, value, 1) }
        defer {
            for key in overrides.keys {
                if let value = env[key] { setenv(key, value, 1) } else { unsetenv(key) }
            }
        }
        let manager = BundledDaemonManager(), runner = try CLIRunner(binaryURL: binary, manifestPath: manifest.path)
        defer { manager.stopIfOwned() }
        try expect(!manager.supportsLaunchAgent && CLIRunner.locateBinary()?.path == binary.path, "an isolated child process")
        try Data("{".utf8).write(to: manifest)
        await manager.ensureRunning()
        try expect(!manager.ownsService && manager.whyItEnded?.isEmpty == false, "a bad manifest explains why the child exited")
        let catalog = #"{"schema_version":1,"broker":{"base_url":"http://127.0.0.1:0"},"servers":{},"repos":{}}"#
        try Data(catalog.utf8).write(to: manifest)
        await manager.ensureRunning(afterUninstall: true)
        try expect(manager.ownsService && manager.whyItEnded == nil, "a successful retry clears the previous error")
        let first = try await runner.status()
        try expect(first.brokerReachable && first.instanceID?.isEmpty == false && first.catalog.isEmpty,
                   "the new service answers with an empty catalog")
        await manager.ensureRunning()
        let again = try await runner.status()
        try expect(again.instanceID == first.instanceID, "a second start leaves the same service running")
        try await checkBackgroundLaunch(app, runner: runner, instance: first.instanceID)
        let synced = try await runner.syncBroker()
        try expect(synced.created.isEmpty && synced.skipped.isEmpty && (synced.errors ?? []).isEmpty, "an empty sync")
        for enabled in [true, false] {
            let stats = try await runner.setTier2Cache(enabled: enabled)
            try expect(stats.tier2Enabled == enabled, "the service stores the requested cache mode")
        }
        let cleared = try await runner.clearCache()
        try expect(cleared.cleared == 0, "nothing to clear on an idle service")
        let warning = await manager.restartAfterMigration(using: runner)
        let restarted = try await runner.status()
        try expect(warning == nil && manager.ownsService && restarted.brokerReachable && restarted.instanceID != first.instanceID,
                   "migration starts a different service on the same socket")
        try await manager.stopForHandoff()
        let offline = try await runner.status()
        try expect(!manager.ownsService && !offline.brokerReachable, "a handoff releases the child's socket")
    }

    /// A second copy in background mode should install its menus, open no
    /// windows, and leave the service of the first copy alone when it quits.
    private static func checkBackgroundLaunch(_ app: CheckApplication, runner: CLIRunner, instance: String?) async throws {
        let defaults = UserDefaults.standard, domain = UserDefaults.argumentDomain
        let previous = defaults.volatileDomain(forName: domain)
        var options = previous
        options[AppPreferences.Key.showsMenuBarIcon] = false
        defaults.setVolatileDomain(options, forName: domain)
        defer { defaults.setVolatileDomain(previous, forName: domain) }
        try expect(CommandLine.arguments.contains("--background") && !AppPreferences().showsMenuBarIcon,
                   "the controller check must run in the background with its icon hidden")
        let before = app.mainMenu, delegate = AppDelegate()
        delegate.applicationWillFinishLaunching(Notification(name: NSApplication.willFinishLaunchingNotification, object: app))
        try expect(app.mainMenu !== before && app.mainMenu?.items.first?.submenu?.title == "MCPScope",
                   "a fresh app menu before the service answers")
        delegate.applicationDidFinishLaunching(Notification(name: NSApplication.didFinishLaunchingNotification, object: app))
        await nextTurn()
        let active = try await runner.status()
        try expect(active.brokerReachable && active.instanceID == instance, "the second copy uses the running service")
        try expect(!delegate.hasOpenSheet && !app.windows.contains { $0.surface != nil && $0.isVisible },
                   "a background launch has no visible surface")
        try expect(delegate.applicationShouldTerminate(app) == .terminateNow, "no changes to finish at a background launch")
        delegate.applicationWillTerminate(Notification(name: NSApplication.willTerminateNotification, object: app))
        let after = try await runner.status()
        try expect(after.brokerReachable && after.instanceID == instance, "quitting the second copy leaves the first service alone")
    }

    private static func listen(at path: String) throws -> Int32 {
        var address = sockaddr_un()
        address.sun_family = sa_family_t(AF_UNIX)
        let bytes = Array(path.utf8)
        try expect(bytes.count < MemoryLayout.size(ofValue: address.sun_path), "a path that is short enough for a socket: \(path)")
        withUnsafeMutableBytes(of: &address.sun_path) { $0.copyBytes(from: bytes) }
        let descriptor = socket(AF_UNIX, SOCK_STREAM, 0)
        let isBound = withUnsafePointer(to: &address) {
            $0.withMemoryRebound(to: sockaddr.self, capacity: 1) { bind(descriptor, $0, socklen_t(MemoryLayout<sockaddr_un>.size)) == 0 }
        }
        guard isBound, Darwin.listen(descriptor, 16) == 0 else {
            let reason = String(cString: strerror(errno))
            if descriptor >= 0 { close(descriptor) }
            throw CheckFailure(description: "no socket at \(path): \(reason)")
        }
        return descriptor
    }

    // MARK: - Support

    static func expect(_ isTrue: Bool, _ what: String, line: UInt = #line) throws {
        guard isTrue else { throw CheckFailure(description: "line \(line): expected: \(what)") }
    }

    /// Returns after the blocks that wait in the main queue now.
    static func nextTurn() async {
        await withCheckedContinuation { turn in DispatchQueue.main.async { turn.resume() } }
    }

    static func makeStore(_ host: RecordingHost) -> AppStore {
        AppStore(backend: MemoryBackend(), host: host, preferences: AppPreferences(defaults: MemoryDefaults()))
    }

    static func makeWindow(_ surface: Surface? = nil) -> FixtureWindow {
        let window = FixtureWindow(contentRect: NSRect(x: 0, y: 0, width: 400, height: 300), styleMask: [.titled, .closable],
                                   backing: .buffered, defer: true)
        window.isReleasedWhenClosed = false
        window.surface = surface
        return window
    }
}

struct CheckFailure: Error, CustomStringConvertible {
    let description: String
}

// MARK: - Fixtures

/// Says which window has the keyboard. The checks never take it from the user.
final class CheckApplication: NSApplication {
    var fixedKeyWindow: NSWindow?
    var fixedWindows: [NSWindow]?
    override var keyWindow: NSWindow? { fixedKeyWindow }
    override var windows: [NSWindow] { fixedWindows ?? super.windows }
}

final class FixtureWindow: NSWindow {
    var actsAsSheet = false
    override var isSheet: Bool { actsAsSheet }
}

/// A status item that is in no menu bar. It lives until the end, because macOS has never set it up.
final class DetachedStatusItem: NSStatusItem {
    static let shared = DetachedStatusItem()
    override var button: NSStatusBarButton? { nil }
}

/// A text with an undo manager of its own, which needs no event loop to close its groups.
final class UndoableText: NSTextView {
    private(set) lazy var manager = UndoManager()
    override var undoManager: UndoManager? { manager }

    func writeUndoably(_ text: String) {
        string = text
        manager.groupsByEvent = false
        manager.beginUndoGrouping()
        manager.registerUndo(withTarget: self) { $0.string = "" }
        manager.setActionName("Typing")
        manager.endUndoGrouping()
    }
}

/// The black parts of an icon, one pixel for each point.
@MainActor
struct Pixels {
    private let bitmap: NSBitmapImageRep

    init(_ glyph: StatusGlyph) throws {
        let image = glyph.image
        try AppChecks.expect(image.isTemplate && image.size == NSSize(width: 18, height: 18), "a template image of 18 by 18 points")
        guard let bitmap = NSBitmapImageRep(bitmapDataPlanes: nil, pixelsWide: 18, pixelsHigh: 18, bitsPerSample: 8, samplesPerPixel: 4,
                                            hasAlpha: true, isPlanar: false, colorSpaceName: .deviceRGB, bytesPerRow: 0, bitsPerPixel: 0),
              let context = NSGraphicsContext(bitmapImageRep: bitmap) else {
            throw CheckFailure(description: "no bitmap to draw the icon in")
        }
        NSGraphicsContext.saveGraphicsState()
        defer { NSGraphicsContext.restoreGraphicsState() }
        NSGraphicsContext.current = context
        image.draw(in: NSRect(x: 0, y: 0, width: 18, height: 18))
        context.flushGraphics()
        self.bitmap = bitmap
    }

    func isFilled(_ point: (x: Int, y: Int)) -> Bool {
        (bitmap.colorAt(x: point.x, y: point.y)?.alphaComponent ?? 0) > 0.5
    }
}

/// The installed main menu with a store in memory. The menu items do not keep their target alive, so a check holds this.
@MainActor
final class MenuFixture {
    let host = RecordingHost()
    let store: AppStore
    let main: MainMenu

    init() {
        store = AppChecks.makeStore(host)
        main = MainMenu(store: store, host: host)
        main.install()
    }

    /// Without the items of macOS and those for the first responder.
    var ownItems: [NSMenuItem] {
        (NSApp.mainMenu?.items ?? []).compactMap(\.submenu).flatMap(\.items).filter { $0.target === main }
    }

    func item(_ title: String) throws -> NSMenuItem {
        guard let item = ownItems.first(where: { $0.title == title }) else {
            throw CheckFailure(description: "the main menu has no item \(title)")
        }
        return item
    }

    func choose(_ title: String) throws {
        try choose(item(title))
    }

    func choose(_ item: NSMenuItem) throws {
        guard let action = item.action, NSApp.sendAction(action, to: item.target, from: item) else {
            throw CheckFailure(description: "nothing reacts to the item \(item.title)")
        }
    }
}

@MainActor
final class RecordingHost: AppHost {
    var calls: [String] = []
    var hasOpenSheet = false

    func openWindow() { calls.append("openWindow") }
    func openSettings() { calls.append("openSettings") }
    func closePanel() { calls.append("closePanel") }
    func quit() { calls.append("quit") }
    func open(_ page: URL) { calls.append(page.absoluteString) }
    func chooseFolder(title: String, message: String) async -> URL? { nil }
}

@MainActor
final class MemoryLoginItem: LoginItemManaging {
    var isEnabled = false
    func setEnabled(_ on: Bool) throws { isEnabled = on }
}

/// Can only pause and resume a server. Every other command is unavailable.
struct MemoryBackend: PartialBackend {
    func setKill(server: String, killed: Bool) async throws -> KillResult {
        try JSONDecoder().decode(KillResult.self, from: Data(#"{"server": "\#(server)", "killed": \#(killed), "transport": "http"}"#.utf8))
    }
}

/// Settings that never reach the disk.
final class MemoryDefaults: UserDefaults {
    private var values: [String: Any] = [:]
    override func object(forKey key: String) -> Any? { values[key] }
    override func string(forKey key: String) -> String? { values[key] as? String }
    override func set(_ value: Any?, forKey key: String) { values[key] = value }
    override func set(_ value: Bool, forKey key: String) { values[key] = value }
}
