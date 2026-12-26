import AppKit
import Foundation
import MCPScopeCore
import MCPScopeUI
import Observation
import SwiftUI

// What the app shell decides without a view: the menu bar icon with its words, the place of the panel, what Undo
// takes back, and what may change the page behind an open form.
@MainActor
extension MCPScopeSmoke {
    static func checkMenuBarIcon() async throws {
        let cli = FakeBackend()
        let store = AppStore(backend: cli, preferences: AppPreferences(defaults: MemoryDefaults()))
        func expectIcon(_ shape: MenuBarState.Shape, _ lines: [String], _ what: String) throws {
            let state = store.menuBarState
            try expect(state.shape == shape && state.lines == lines, "\(what), not \(state)")
        }

        try expectIcon(.running, ["MCPScope: reading the state…"], "no alarm before the first status")
        await store.refresh().value
        try expectIcon(.needsUser, ["MCPScope: 1 problem", "Sign in to linear"], "one problem in words")

        (cli.signedOut, cli.paused) = ([], ["notion"])
        await store.refresh().value
        try expectIcon(.running, ["MCPScope: everything works"], "the plain icon when the user has paused a server")
        cli.paused = ["linear", "notion"]
        await store.refresh().value
        try expectIcon(.running, ["MCPScope: linear is paused", "notion is paused"], "no word that everything works while nothing does")

        func item(_ severity: String, _ title: String, _ more: [String: String] = [:]) -> [String: Any] {
            ["code": "x", "severity": severity, "title": title].merging(more) { $1 }
        }
        let codex = item("info", "Codex does not use the servers of web-app", ["code": "codex_not_trusted", "repo": "web-app"])
        (cli.paused, cli.attention) = ([], [codex])
        await store.refresh().value
        try expectIcon(.running, ["MCPScope: everything works except for 1 thing", "Codex does not use the servers of web-app"], "the same exception as in the panel")
        cli.attention = [item("warning", "Run `mcpscope trust` in web-app", ["repo": "web-app"]), codex]
        await store.refresh().value
        try expectIcon(.needsUser, ["MCPScope: 1 problem", "Run “mcpscope trust” in web-app"], "a command as people write it, and no note among the problems")
        cli.attention = nil

        cli.signedOut = ["a", "b", "c", "d", "e", "f"]
        await store.refresh().value
        try expectIcon(.needsUser, ["MCPScope: 6 problems", "Sign in to a", "Sign in to b", "Sign in to c", "Sign in to d", "and 2 more"],
                       "a tooltip that does not grow with the problems")

        cli.isRunning = false
        await store.refresh().value
        try expectIcon(.stopped, ["MCPScope: the service is not running"], "the stopped service")
        let missing = item("warning", "The folder of docs-site is missing", ["code": "repo_missing", "repo": "docs-site", "action": "remove_repo"])
        for (service, line, shape) in [
            (item("critical", "The MCPScope service does not answer", ["code": "service_offline", "action": "restart_service"]), "the service does not answer", .stopped),
            (item("critical", "The key store is damaged", ["code": "key_store_damaged"]), "the key store is damaged", .stopped),
            // The system does not let MCPScope ask it. It may well run.
            (item("warning", "The MCPScope service cannot be asked from here", ["code": "service_offline"]), "the service cannot be asked from here", .needsUser),
        ] as [([String: Any], String, MenuBarState.Shape)] {
            cli.attention = [service, missing]
            await store.refresh().value
            try expectIcon(shape, ["MCPScope: \(line)", "docs-site is missing"], "the words of the panel, and the other problem")
        }
        cli.attention = nil

        cli.isRunning = true
        cli.failures["status"] = "broken"
        await store.refresh().value
        try expectIcon(.needsUser, ["MCPScope cannot read its state"], "an older state that nobody can trust")

        let broken = FakeBackend()
        broken.failures["status"] = "broken"
        let other = AppStore(backend: broken, preferences: AppPreferences(defaults: MemoryDefaults()))
        await other.refresh().value
        try expect(other.menuBarState == store.menuBarState, "no answer at all, not \(other.menuBarState)")

        (broken.failures, broken.on, broken.signedOut) = ([:], [:], [])
        await other.refresh().value
        try expect(other.menuBarState.lines == ["MCPScope: no repository yet"], "a new user: \(other.menuBarState)")
    }

    static func checkPanelPlacement() throws {
        typealias Screen = PanelPlacement.Screen
        let main = Screen(frame: NSRect(x: 0, y: 0, width: 3840, height: 2160), visible: NSRect(x: 0, y: 0, width: 3840, height: 2130))
        func icon(_ x: CGFloat) -> NSRect { NSRect(x: x, y: 2130, width: 32, height: 27) }
        func expectPlace(_ icon: NSRect, _ screen: Screen, _ topLeft: NSPoint, _ maxHeight: CGFloat, _ what: String) throws {
            let place = PanelPlacement.place(under: icon, on: screen, width: 360)
            try expect(place.topLeft == topLeft && place.maxHeight == maxHeight, "\(what), not \(place)")
        }
        try expectPlace(icon(2303), main, NSPoint(x: 2303, y: 2124), 2116, "the left edge on the icon")
        try expectPlace(icon(3473), main, NSPoint(x: 3473 + 32 - 360, y: 2124), 2116, "the right edge on the icon when the left does not fit")
        try expectPlace(icon(3830), main, NSPoint(x: 3840 - 8 - 360, y: 2124), 2116, "a margin beside an icon at the end of the menu bar")
        let hidden = Screen(frame: main.frame, visible: main.frame)
        try expectPlace(icon(2303), hidden, NSPoint(x: 2303, y: 2124), 2116, "the same place when the menu bar hides by itself")
        let small = Screen(frame: NSRect(x: 0, y: 0, width: 360, height: 600), visible: NSRect(x: 0, y: 80, width: 360, height: 495))
        try expectPlace(NSRect(x: 100, y: 575, width: 32, height: 24), small, NSPoint(x: 8, y: 569), 481, "no more height than above the Dock")

        // A second display at the left, with a higher menu bar. AppKit knows only the icon on the main one.
        let left = Screen(frame: NSRect(x: -1512, y: 1000, width: 1512, height: 982), visible: NSRect(x: -1512, y: 1000, width: 1512, height: 944))
        func expectIcon(_ pointer: NSPoint, _ x: CGFloat, _ y: CGFloat, _ screen: Screen, _ what: String, left: Screen = left) throws {
            let found = PanelPlacement.icon(icon(2303), home: main, screens: [main, left], pointer: pointer)
            try expect(found.icon == NSRect(x: x, y: y, width: 32, height: 27) && found.screen == screen, "\(what), not \(found)")
        }
        try expectIcon(NSPoint(x: 2310, y: 2140), 2303, 2130, main, "the known icon after a click on it")
        try expectIcon(NSPoint(x: -500, y: 1982), -516, 1944, left, "the icon of the other display at the upper edge of the screen")
        try expectIcon(NSPoint(x: -500, y: 1945), -516, 1944, left, "the icon of the other display at the lower edge of the menu bar")
        try expectIcon(NSPoint(x: -500, y: 1500), 2303, 2130, main, "the known icon when the pointer is not in a menu bar")
        let bare = Screen(frame: left.frame, visible: left.frame)
        try expectIcon(NSPoint(x: -500, y: 1960), -516, 1952, bare, "the icon of a display whose menu bar hides by itself", left: bare)
        // While the icon moves to another screen on macOS 15, window.screen can already name the new screen while iconFrame is still on the old one.
        let moving = PanelPlacement.icon(icon(2303), home: left, screens: [main, left], pointer: NSPoint(x: -500, y: 1960))
        try expect(moving.icon == NSRect(x: -516, y: 1944, width: 32, height: 27) && moving.screen == left,
                   "the icon of the other display when window.screen names it early, not \(moving)")

        let smallVisible = NSRect(x: 0, y: 57, width: 1024, height: 686)
        try expect(WindowPlacement.fit(NSRect(x: -78, y: 4, width: 1180, height: 760), in: smallVisible) == smallVisible,
                   "a window wider and taller than a small screen fits inside its visible area")
        let wideVisible = NSRect(x: 0, y: 73, width: 1920, height: 982)
        let normal = NSRect(x: 370, y: 160, width: 1180, height: 760)
        try expect(WindowPlacement.fit(normal, in: wideVisible) == normal, "a window that already fits does not move")
        try expect(WindowPlacement.fit(NSRect(x: 730, y: 290, width: 1000, height: 700), in: smallVisible) == NSRect(x: 24, y: 57, width: 1000, height: 686),
                   "a saved window from a larger screen is pulled back inside the smaller one")
        try expect(WindowPlacement.fit(NSRect(x: -200, y: 100, width: 600, height: 400), in: smallVisible) == NSRect(x: 0, y: 100, width: 600, height: 400),
                   "a saved window off the left edge moves back on screen")
    }

    static func checkPanelHost() async throws {
        func hasTextField(_ view: NSView) -> Bool {
            view is NSTextField || view.subviews.contains(where: hasTextField)
        }

        let probe = PanelHostProbe()
        let probeHost = PanelHost(width: Theme.panelWidth) { PanelHostProbeView(probe: probe) }
        probe.height = 200
        try expect(probe.reads == 0, "a panel that has never opened must not read state")

        weak var releasedProbe: NSView?
        try autoreleasepool {
            let mounted = probeHost.mount(maxHeight: 640) { _ in }
            releasedProbe = mounted.view
            try expect(mounted.height == 200, "the first opening must measure its height synchronously, not \(mounted.height)")
            try expect(mounted.view.frame.height == 200, "the hosted view must be laid out at its measured height")
            try expect(probe.reads > 0, "an open panel must render its content")
        }
        try expect(releasedProbe == nil, "dropping a closed panel view must release its hosting view")
        let readsAfterClose = probe.reads
        probe.height = 320
        try expect(probe.reads == readsAfterClose, "a closed panel must stop observing changes")

        try autoreleasepool {
            let capped = probeHost.mount(maxHeight: 240) { _ in }
            try expect(capped.height == 240, "the panel height must stay within maxHeight, not \(capped.height)")
        }

        let store = AppStore(backend: FakeBackend(), preferences: AppPreferences(defaults: MemoryDefaults()))
        await store.refresh().value
        let realHost = PanelHost(width: Theme.panelWidth) { PanelRootView(store: store) }
        weak var releasedPanel: NSView?
        for round in 1...2 {
            try autoreleasepool {
                let mounted = realHost.mount(maxHeight: Theme.panelMaxHeight) { _ in }
                if round == 1 { releasedPanel = mounted.view }
                try expect(mounted.height > 200 && mounted.height <= Theme.panelMaxHeight,
                           "opening \(round) of PanelRootView must measure synchronously, not \(mounted.height)")
                try expect(hasTextField(mounted.view),
                           "opening \(round) of PanelRootView must mount its search field before the panel becomes key")
            }
            if round == 1 {
                try expect(releasedPanel == nil, "closing PanelRootView must release its hosting view")
            }
        }
    }

    static func checkUndoStep() async throws {
        let store = AppStore(backend: FakeBackend(), preferences: AppPreferences(defaults: MemoryDefaults()))
        await store.refresh().value
        try expect(store.undoStep(text: nil) == nil && store.undoStep(text: TypedText(date: .now, isEmpty: false)) == .typing,
                   "only typing to take back before the first switch")
        await store.setServer("notion", in: "web-app", on: false).value
        guard let date = store.lastSwitch?.date else { throw Failure(description: "expected a switch to take back") }
        let before = TypedText(date: date - 5, isEmpty: false), after = TypedText(date: date + 5, isEmpty: false)
        try expect(store.undoStep(text: nil) == .lastSwitch && store.undoStep(text: before) == .lastSwitch, "the switch after the typing")
        try expect(store.undoStep(text: after) == .typing, "the typing after the switch")
        try expect(store.undoStep(text: TypedText(date: date + 5, isEmpty: true)) == .lastSwitch, "the switch, not a search that is cleared")
        try expect(store.undoStep(text: before, showsSwitches: false) == .typing && store.undoStep(text: nil, showsSwitches: false) == nil,
                   "nothing that is behind a form")

        // The offer in the panel has the keys only while they do what it says.
        let panel = PanelModel(store: store)
        try expect(panel.undoesSwitch, "the switch in a panel that has just opened")
        panel.query = "fig"
        try expect(!panel.undoesSwitch, "the typing in the panel after the switch")
        panel.query = ""
        try expect(panel.undoesSwitch, "the switch after the search is cleared")
        panel.query = "fig"
        await store.setServer("linear", in: "web-app", on: false).value
        try expect(panel.undoesSwitch, "the switch that Return has turned")
        store.undoLastSwitch()
        try expect(!panel.undoesSwitch, "no second time")
    }

    static func checkOpenForm() async throws {
        let host = FakeHost(), cli = PageBackend()
        let store = AppStore(backend: cli, host: host, preferences: AppPreferences(defaults: MemoryDefaults()))
        // Health finds a server that nobody uses and that has no key, and an entry that someone has to look at.
        cli.state.signedOut.insert("sentry")
        cli.checks = [("broker.server.sentry", "warn", "missing a vaulted header secret", "The key of sentry is missing.", "")]
        cli.conflicts = [("web-app", "direct_url_bypassing_broker", "claude", "notion", "x")]
        await store.refresh().value
        await store.loadHealth().value
        await store.loadAudit().value
        func finding(_ button: String) throws -> HealthFinding { try value(of: store.healthSummary.findings.first { $0.button == button }) }
        let missingKey = try finding("Enter Key…"), oldEntry = try finding("Review…")
        store.surfaceAppeared(.window)
        store.surfaceAppeared(.panel)
        store.route = .servers("notion")
        let needsKey: AttentionItem = try decode(#"{"code": "key", "title": "", "server": "linear", "action": "set_header", "command": ""}"#)

        host.hasOpenSheet = true
        for (name, act) in [
            ("a link", { store.open(URL(string: "mcpscope://show/health")!) }), ("a page from the panel", { store.show(.repos("web-app")) }),
            ("a key for a server", { store.fix(needsKey) }), ("a key that Health misses", { store.repair(missingKey) }),
            ("a repository to review", { store.repair(oldEntry) }),
        ] as [(String, () -> Void)] {
            host.opened = []
            act()
            try expect(host.opened == ["window"] && store.route == .servers("notion") && store.confirmation == nil && store.keyRequest == nil
                && store.scannedFolder == nil, "\(name) that only brings the open form to the front")
        }
        // macOS shows it as soon as the form is closed.
        host.opened = []
        store.askToSignOut(of: "notion")
        try expect(host.opened == ["window"] && store.route == .servers("notion") && store.confirmation != nil, "a question that waits behind the open form")
        store.cancelConfirmation()

        host.hasOpenSheet = false
        store.fix(needsKey)
        try expect(store.route == .servers("linear") && store.keyRequest == "linear", "the form for the key when no other one is open")
        store.repair(missingKey)
        try expect(store.route == .servers("sentry") && store.keyRequest == "sentry", "the same form from Health")
        store.repair(oldEntry)
        try expect(store.route == .connect && store.scannedFolder?.path == "/tmp/web-app", "Connect with the folder of the repository")
        store.askToSignOut(of: "notion")
        try expect(store.route == .servers("notion") && store.confirmation != nil, "the question when no form is open")
    }
}

@MainActor @Observable
private final class PanelHostProbe {
    var height: CGFloat = 180
    @ObservationIgnored var reads = 0
}

private struct PanelHostProbeView: View {
    let probe: PanelHostProbe
    var body: some View {
        let _ = probe.reads += 1
        Color.clear.frame(height: probe.height)
    }
}
