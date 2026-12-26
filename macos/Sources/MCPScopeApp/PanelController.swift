import AppKit
import MCPScopeUI
import os
import SwiftUI

/// A status item with a panel that behaves like a menu: it opens under the icon, takes the keyboard
/// without activating the app, and closes on every click outside.
@MainActor
final class PanelController: NSObject {
    let statusItem = NSStatusBar.system.statusItem(withLength: NSStatusItem.squareLength)
    /// Runs before the first frame of the panel.
    var onOpen: () -> Void = {}
    var onClose: () -> Void = {}
    /// Runs instead of opening while the app asks a question. The click on the icon has taken the keyboard from it.
    var onQuestion: (NSWindow) -> Void = { _ in }
    /// Makes the menu for a right click or Control-click on the icon. Without it these clicks open the panel too.
    var secondaryMenu: (() -> NSMenu)?

    private let log = Logger(subsystem: "dev.brandonwie.mcpscope", category: "panel")
    private let panel: KeyPanel
    private let width: CGFloat
    private let maxHeight: CGFloat
    private let host: PanelHost
    private var contentHeight: CGFloat = 0
    private var topLeft = NSPoint.zero
    private var editedFields: EditedFields?
    private lazy var rules = ClosingRules(panel: panel, statusItem: statusItem) { [weak self] in self?.close($0) }
    private var lastClose = (time: -TimeInterval.infinity, reason: ClosingRules.Reason.program)

    /// - Parameters:
    ///   - name: What VoiceOver says for the icon and the panel.
    ///   - autosaveName: Lets macOS remember the position of the icon.
    ///   - maxHeight: Above this height the content gets less space than it wants, so a `ScrollView` in it scrolls.
    ///   - content: A new view each time the panel opens.
    init(name: String, autosaveName: String, width: CGFloat, maxHeight: CGFloat, @ViewBuilder content: @escaping @MainActor () -> some View) {
        self.width = width
        self.maxHeight = maxHeight
        host = PanelHost(width: width, content: content)
        panel = KeyPanel(
            contentRect: NSRect(x: 0, y: 0, width: width, height: 100),
            styleMask: [.borderless, .nonactivatingPanel],
            backing: .buffered,
            defer: true
        )
        super.init()
        setUpPanel(name: name)
        setUpStatusItem(name: name, autosaveName: autosaveName)
    }

    // MARK: Opening and closing

    var isOpen: Bool { panel.isVisible }

    func open() {
        guard !isOpen, let (icon, screen) = statusItem.place else { return }
        if let question = NSApp.modalWindow {
            // The panel would not react to anything now.
            MenuBarSession.end(on: statusItem)
            return onQuestion(question)
        }
        editedFields = EditedFields()
        let place = PanelPlacement.place(under: icon, on: screen, width: width)
        topLeft = place.topLeft
        onOpen()
        // A fresh hosting view is sized and laid out before the panel appears, so the first frame already has
        // its final height and the search field is in the window when it becomes key.
        let mounted = host.mount(maxHeight: min(maxHeight, place.maxHeight)) { [weak self] in self?.contentHeightChanged($0) }
        if mounted.height > 0 { contentHeight = mounted.height }
        panel.contentView = PanelSurface(content: mounted.view)
        panel.setFrame(panelFrame, display: false)
        panel.contentView?.layoutSubtreeIfNeeded()
        panel.setFrame(panelFrame, display: true)
        panel.makeKeyAndOrderFront(nil)
        rules.start(under: icon)
        highlightIcon()
    }

    func close(_ reason: ClosingRules.Reason = .program) {
        guard isOpen else { return }
        lastClose = (ProcessInfo.processInfo.systemUptime, reason)
        log.debug("closed: \(reason.rawValue, privacy: .public)")
        rules.stop()
        panel.orderOut(nil)
        // Drop the SwiftUI view while closed so it stops observing changes and posting VoiceOver announcements.
        panel.contentView = NSView()
        contentHeight = 0
        editedFields?.resume()
        editedFields = nil
        statusItem.button?.highlight(false)
        MenuBarSession.end(on: statusItem)
        onClose()
    }

    // MARK: Set-up

    private func setUpPanel(name: String) {
        panel.title = name
        panel.surface = .panel
        panel.level = .popUpMenu
        panel.collectionBehavior = [.moveToActiveSpace, .fullScreenAuxiliary, .canJoinAllApplications, .transient, .ignoresCycle]
        panel.isOpaque = false
        panel.backgroundColor = .clear
        panel.hasShadow = true
        panel.hidesOnDeactivate = false
        panel.isMovable = false
        panel.canHide = false
        panel.isReleasedWhenClosed = false
        panel.isExcludedFromWindowsMenu = true
        panel.animationBehavior = .none
        panel.onCancel = { [weak self] in self?.close(.escape) }
    }

    private func setUpStatusItem(name: String, autosaveName: String) {
        statusItem.autosaveName = autosaveName
        guard let button = statusItem.button else { return }
        button.imagePosition = .imageOnly
        button.setAccessibilityLabel(name)
        button.target = self
        button.action = #selector(iconPressed)
        // macOS 27 reports a left click through the session, see MenuBarSession. There the action fires only for a
        // right click and for VoiceOver. Older systems open on mouse-down, like every menu.
        button.sendAction(on: [.leftMouseDown, .rightMouseDown])
        MenuBarSession.setDelegate(self, on: statusItem)
    }

    // MARK: The icon

    @objc private func iconPressed() {
        if isOpen { return close(.icon) }
        guard !closedMomentsAgo else { return }
        let event = NSApp.currentEvent
        let isSecondary = event?.type == .rightMouseDown || (event?.type == .leftMouseDown && event?.modifierFlags.contains(.control) == true)
        if isSecondary, secondaryMenu != nil { showSecondaryMenu() } else { open() }
    }

    /// A press on the icon can close the panel through another rule before the icon reacts, for example because
    /// it takes the focus from the app. The same press must not open the panel again.
    private var closedMomentsAgo: Bool {
        ProcessInfo.processInfo.systemUptime - lastClose.time < 0.3
    }

    private func showSecondaryMenu() {
        // While the app asks a question, the menu would wait and open after the answer.
        guard NSApp.modalWindow == nil else { return }
        // After the current event: macOS 27 loses a later click when a menu tracks inside the button's action.
        RunLoop.main.perform(inModes: [.default]) { [weak self] in
            MainActor.assumeIsolated {
                guard let self, let menu = self.secondaryMenu?() else { return }
                if MenuBarSession.isAvailable(on: self.statusItem), let icon = self.statusItem.place?.icon {
                    // Lending the menu to the status item would also open the panel here. The offsets put it
                    // where macOS 27 puts the menu of a status item.
                    menu.popUp(positioning: nil, at: NSPoint(x: icon.minX - 5, y: icon.minY - 18), in: nil)
                } else {
                    self.statusItem.menu = menu
                    self.statusItem.button?.performClick(nil)
                    self.statusItem.menu = nil
                }
            }
        }
    }

    private func highlightIcon() {
        // The button drops its highlight when the mouse button goes up. Its tracking loop does not run
        // blocks for the default mode, so this one runs right after it.
        RunLoop.main.perform(inModes: [.default]) { [weak self] in
            MainActor.assumeIsolated {
                guard let self, self.isOpen else { return }
                self.statusItem.button?.highlight(true)
            }
        }
    }

    // MARK: Height

    private var panelFrame: NSRect {
        NSRect(x: topLeft.x, y: topLeft.y - contentHeight, width: width, height: contentHeight)
    }

    private func contentHeightChanged(_ height: CGFloat) {
        let height = height.rounded(.up)
        guard height > 0, height != contentHeight else { return }
        contentHeight = height
        guard isOpen else { return }
        if NSWorkspace.shared.accessibilityDisplayShouldReduceMotion {
            // SwiftUI reports the height in the middle of its layout. Resizing the window there breaks the glass layout on macOS 26 and 27.
            DispatchQueue.main.async { [weak self] in
                guard let self, self.isOpen else { return }
                self.panel.setFrame(self.panelFrame, display: true)
            }
            return
        }
        NSAnimationContext.runAnimationGroup { context in
            // The view of the panel moves its rows in the same way, `.easeInOut(duration: 0.2)`.
            context.duration = 0.2
            context.timingFunction = CAMediaTimingFunction(name: .easeInEaseOut)
            panel.animator().setFrame(panelFrame, display: true)
        }
    }

    // MARK: macOS 27 session, see MenuBarSession

    @objc(statusItem:didBeginExpandedInterfaceSession:)
    private func sessionBegan(_ item: NSStatusItem, session: NSObject) {
        if isOpen {
            // Opened by code or VoiceOver, so without a session. This click closes the panel.
            close(.icon)
        } else if closedMomentsAgo, lastClose.reason != .icon {
            // After `.icon` this would be a new click: macOS starts no session for the click that ends one.
            MenuBarSession.end(on: item)
        } else {
            open()
        }
    }

    @objc(statusItemDidEndExpandedInterfaceSession:animated:)
    private func sessionEnded(_ item: NSStatusItem, animated: Bool) {
        close(.menuBar)
    }
}

private final class KeyPanel: NSPanel {
    var onCancel: () -> Void = {}

    override var canBecomeKey: Bool { true }
    override var canBecomeMain: Bool { false }

    /// Escape arrives here only when the content has no use for it.
    override func cancelOperation(_ sender: Any?) {
        onCancel()
    }
}
