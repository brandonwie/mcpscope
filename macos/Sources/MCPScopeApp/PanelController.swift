import AppKit
import os
import SwiftUI

/// A status item with a panel that behaves like a menu: it opens under the icon, takes the keyboard
/// without activating the app, and closes on every click outside.
@MainActor
final class PanelController: NSObject {
    enum CloseReason: String {
        case icon, escape, clickOutside, focusLost, appSwitch, spaceChange, screenChange, menuBar, program
    }

    /// The content may animate its own height changes with this, to move in step with the window.
    static let resizeAnimation = Animation.timingCurve(0.42, 0, 0.58, 1, duration: resizeDuration)
    private static let resizeDuration = 0.2

    let statusItem = NSStatusBar.system.statusItem(withLength: NSStatusItem.squareLength)
    private(set) var isOpen = false
    /// Runs before the first frame of the panel.
    var onOpen: () -> Void = {}
    var onClose: () -> Void = {}
    /// A click on the icon with the right button, or with the Control key.
    var onSecondaryClick: () -> Void = {}

    private let log = Logger(subsystem: "dev.brandonwie.mcpscope", category: "panel")
    private let panel: KeyPanel
    private let width: CGFloat
    private let maxHeight: CGFloat
    private var contentView = NSView()
    private var contentHeight: CGFloat = 0
    private var topLeft = NSPoint.zero
    private let visit = PanelVisit()
    private var clickMonitor: Any?
    private var screenFrames: [NSRect] = []

    /// - Parameters:
    ///   - name: What VoiceOver says for the icon and the panel.
    ///   - autosaveName: Lets macOS remember the position of the icon.
    ///   - maxHeight: Above this height the content gets less space than it wants, so a `ScrollView` in it scrolls.
    ///   - content: A new view each time the panel opens.
    init(name: String, autosaveName: String, width: CGFloat, maxHeight: CGFloat, @ViewBuilder content: () -> some View) {
        self.width = width
        self.maxHeight = maxHeight
        panel = KeyPanel(
            contentRect: NSRect(x: 0, y: 0, width: width, height: 100),
            styleMask: [.borderless, .nonactivatingPanel],
            backing: .buffered,
            defer: true
        )
        super.init()
        setUpPanel(name: name, content: content())
        setUpStatusItem(name: name, autosaveName: autosaveName)
    }

    // MARK: Opening and closing

    func toggle() {
        isOpen ? close(.icon) : open()
    }

    func open() {
        guard !isOpen, let place = iconPlace() else { return }
        topLeft = PanelPlacement.topLeft(icon: place.icon, visible: place.screen.visibleFrame, width: width)
        visit.maxHeight = min(maxHeight, topLeft.y - place.screen.visibleFrame.minY - PanelPlacement.margin)
        visit.number += 1
        onOpen()
        // The new view is laid out now, so the first frame has the right height.
        contentView.layoutSubtreeIfNeeded()
        panel.setFrame(panelFrame, display: true)
        panel.makeKeyAndOrderFront(nil)
        startWatching()
        highlightIcon()
        isOpen = true
    }

    func close(_ reason: CloseReason = .program) {
        guard isOpen else { return }
        isOpen = false
        log.debug("closed: \(reason.rawValue, privacy: .public)")
        stopWatching()
        panel.orderOut(nil)
        statusItem.button?.highlight(false)
        SystemSession.end(on: statusItem)
        onClose()
    }

    // MARK: Set-up

    private func setUpPanel(name: String, content: some View) {
        panel.title = name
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

        let root = PanelRoot(content: content, width: width, visit: visit) { [weak self] in self?.contentHeightChanged($0) }
        let hosting = NSHostingView(rootView: root)
        hosting.sizingOptions = []
        contentView = hosting
        panel.contentView = PanelSurface(content: hosting)
    }

    private func setUpStatusItem(name: String, autosaveName: String) {
        statusItem.autosaveName = autosaveName
        guard let button = statusItem.button else { return }
        button.imagePosition = .imageOnly
        button.setAccessibilityLabel(name)
        button.target = self
        button.action = #selector(iconPressed)
        // With a system session macOS 27 reports clicks through the session, and the action only fires for
        // VoiceOver. Older systems open on mouse-down, like every menu.
        button.sendAction(on: [.leftMouseDown, .rightMouseDown])
        SystemSession.setDelegate(self, on: statusItem)
    }

    // MARK: The icon

    @objc private func iconPressed() {
        let buttons = NSEvent.pressedMouseButtons
        // VoiceOver also presses the icon while the Control key is down, but without a mouse button.
        guard buttons & 2 != 0 || (buttons & 1 != 0 && NSEvent.modifierFlags.contains(.control)) else { return toggle() }
        close(.icon)
        onSecondaryClick()
    }

    /// The icon's frame and its screen. With several displays each menu bar shows the icon, but AppKit
    /// knows one window for it, so a click in another menu bar is placed by the pointer.
    private func iconPlace() -> (icon: NSRect, screen: NSScreen)? {
        guard let primary = NSScreen.screens.first else { return nil }
        let screen = statusItem.button?.window?.screen ?? primary
        var icon = iconFrame
        if icon.height < 1 {
            // The icon has no place in the menu bar (hidden by the user or by a tool), but the panel can still be opened.
            icon = NSRect(x: screen.visibleFrame.maxX - 40, y: screen.visibleFrame.maxY, width: 32, height: 24)
        }
        let pointer = NSEvent.mouseLocation
        if let clicked = NSScreen.screens.first(where: { NSMouseInRect(pointer, $0.frame, false) }), clicked != screen,
           pointer.y > clicked.frame.maxY - NSStatusBar.system.thickness - 6 {
            icon.origin = NSPoint(x: pointer.x - icon.width / 2, y: clicked.frame.maxY - (screen.frame.maxY - icon.minY))
            return (icon, clicked)
        }
        return (icon, screen)
    }

    private var iconFrame: NSRect {
        guard let button = statusItem.button, let window = button.window else { return .zero }
        return window.convertToScreen(button.convert(button.bounds, to: nil))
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

    // MARK: Closing rules

    private func startWatching() {
        // Sees clicks in other apps and in the menu bar. Needs no permission, unlike a monitor for keys.
        clickMonitor = NSEvent.addGlobalMonitorForEvents(matching: [.leftMouseDown, .rightMouseDown, .otherMouseDown]) { [weak self] _ in
            MainActor.assumeIsolated { self?.mouseDownElsewhere() }
        }
        screenFrames = NSScreen.screens.map(\.frame)
        let workspace = NSWorkspace.shared.notificationCenter
        workspace.addObserver(self, selector: #selector(spaceChanged), name: NSWorkspace.activeSpaceDidChangeNotification, object: nil)
        workspace.addObserver(self, selector: #selector(appActivated), name: NSWorkspace.didActivateApplicationNotification, object: nil)
        let center = NotificationCenter.default
        center.addObserver(self, selector: #selector(focusMoved), name: NSWindow.didResignKeyNotification, object: nil)
        center.addObserver(self, selector: #selector(menuEnded), name: NSMenu.didEndTrackingNotification, object: nil)
        center.addObserver(self, selector: #selector(screensChanged), name: NSApplication.didChangeScreenParametersNotification, object: nil)
    }

    private func stopWatching() {
        if let clickMonitor { NSEvent.removeMonitor(clickMonitor) }
        clickMonitor = nil
        NSWorkspace.shared.notificationCenter.removeObserver(self)
        NotificationCenter.default.removeObserver(self)
    }

    private func mouseDownElsewhere() {
        guard iconFrame.contains(NSEvent.mouseLocation) else { return close(.clickOutside) }
        // The icon's window belongs to another process, so its clicks arrive here too, before the button acts.
        // Closing now would let the button open the panel again. A running system session is the exception:
        // macOS reports nothing for the second click.
        if SystemSession.isRunning(on: statusItem) { close(.icon) }
    }

    @objc private func focusMoved() {
        // The new key window is known only after this notification.
        DispatchQueue.main.async { [weak self] in
            guard let self, self.isOpen else { return }
            // Windows above the normal level belong to the panel: an alert, a popover, AutoFill suggestions.
            if let key = NSApp.keyWindow, key.level > .normal { return }
            // A press on the icon closes the panel by itself. Closing here first would make it open again.
            if NSEvent.pressedMouseButtons != 0, self.iconFrame.contains(NSEvent.mouseLocation) { return }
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
        if NSScreen.screens.map(\.frame) != screenFrames { close(.screenChange) }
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
            panel.setFrame(panelFrame, display: true)
            return
        }
        NSAnimationContext.runAnimationGroup { context in
            context.duration = Self.resizeDuration
            context.timingFunction = CAMediaTimingFunction(controlPoints: 0.42, 0, 0.58, 1)
            panel.animator().setFrame(panelFrame, display: true)
        }
    }

    // MARK: macOS 27 session, see SystemSession

    @objc(statusItem:didBeginExpandedInterfaceSession:)
    private func sessionBegan(_ item: NSStatusItem, session: NSObject) {
        // The panel may be open without a session, from code or VoiceOver. Then this click closes it.
        iconPressed()
    }

    @objc(statusItemDidEndExpandedInterfaceSession:animated:)
    private func sessionEnded(_ item: NSStatusItem, animated: Bool) {
        close(.menuBar)
    }
}

/// Where the panel goes. Follows the menus of macOS: left edge on the icon, or right edge on the icon when that does not fit.
enum PanelPlacement {
    static let gap: CGFloat = 6
    static let margin: CGFloat = 8

    static func topLeft(icon: NSRect, visible: NSRect, width: CGFloat) -> NSPoint {
        // With a hidden menu bar the visible frame reaches the top of the screen, but the icon still tells where the bar ends.
        let barBottom = min(visible.maxY, icon.minY)
        var x = icon.minX
        if x + width > visible.maxX - margin { x = icon.maxX - width }
        x = max(min(x, visible.maxX - margin - width), visible.minX + margin)
        return NSPoint(x: x.rounded(), y: (barBottom - gap).rounded())
    }
}

/// macOS 27 runs a "session" for status items that show their own window (`NSStatusItemExpandedInterfaceDelegate`):
/// it draws the highlight behind the icon, ends on Escape, and makes the icon work with keyboard navigation.
/// `NSStatusBarButton.highlight` draws nothing there. The calls go by name because older SDKs do not declare the API.
@MainActor
private enum SystemSession {
    static func setDelegate(_ delegate: NSObject, on item: NSStatusItem) {
        guard item.responds(to: NSSelectorFromString("setExpandedInterfaceDelegate:")) else { return }
        item.setValue(delegate, forKey: "expandedInterfaceDelegate")
    }

    static func isRunning(on item: NSStatusItem) -> Bool {
        session(of: item) != nil
    }

    static func end(on item: NSStatusItem) {
        _ = session(of: item)?.perform(NSSelectorFromString("cancel"))
    }

    private static func session(of item: NSStatusItem) -> NSObject? {
        guard item.responds(to: NSSelectorFromString("expandedInterfaceSession")) else { return nil }
        return item.value(forKey: "expandedInterfaceSession") as? NSObject
    }
}

private final class KeyPanel: NSPanel {
    var onCancel: () -> Void = {}

    override var canBecomeKey: Bool { true }
    override var canBecomeMain: Bool { false }

    /// Escape arrives here only when nothing inside wants it: not while a menu is open or an input method is composing.
    override func cancelOperation(_ sender: Any?) {
        onCancel()
    }
}

/// The rounded, translucent background of the panel.
private final class PanelSurface: NSView {
    init(content: NSView) {
        super.init(frame: .zero)
        #if compiler(>=6.2)
        if #available(macOS 26.0, *) {
            let glass = NSGlassEffectView()
            glass.cornerRadius = 16
            glass.contentView = content
            fill(with: glass)
            // The glass is rounded by itself, but the shadow of a key window ignores that and shows square corners.
            wantsLayer = true
            layer?.cornerRadius = 16
            layer?.masksToBounds = true
            return
        }
        #endif
        let effect = NSVisualEffectView()
        effect.material = .popover
        effect.state = .active
        effect.maskImage = Self.mask(radius: 10)
        fill(with: effect)
        fill(with: content)
        fill(with: Hairline(radius: 10))
    }

    @available(*, unavailable)
    required init?(coder: NSCoder) { fatalError("not used") }

    private func fill(with view: NSView) {
        view.frame = bounds
        view.autoresizingMask = [.width, .height]
        addSubview(view)
    }

    private static func mask(radius: CGFloat) -> NSImage {
        let side = radius * 2 + 1
        let image = NSImage(size: NSSize(width: side, height: side), flipped: false) { rect in
            NSBezierPath(roundedRect: rect, xRadius: radius, yRadius: radius).fill()
            return true
        }
        image.capInsets = NSEdgeInsets(top: radius, left: radius, bottom: radius, right: radius)
        image.resizingMode = .stretch
        return image
    }

    private final class Hairline: NSView {
        private let radius: CGFloat

        init(radius: CGFloat) {
            self.radius = radius
            super.init(frame: .zero)
        }

        @available(*, unavailable)
        required init?(coder: NSCoder) { fatalError("not used") }

        override func hitTest(_ point: NSPoint) -> NSView? { nil }

        override func draw(_ dirtyRect: NSRect) {
            let line = 1 / (window?.backingScaleFactor ?? 2)
            let path = NSBezierPath(roundedRect: bounds.insetBy(dx: line / 2, dy: line / 2), xRadius: radius, yRadius: radius)
            path.lineWidth = line
            NSColor.separatorColor.setStroke()
            path.stroke()
        }
    }
}

/// What is new each time the panel opens.
@MainActor
private final class PanelVisit: ObservableObject {
    @Published var number = 0
    @Published var maxHeight: CGFloat = .greatestFiniteMagnitude
}

private struct PanelRoot<Content: View>: View {
    let content: Content
    let width: CGFloat
    @ObservedObject var visit: PanelVisit
    let onHeight: (CGFloat) -> Void

    init(content: Content, width: CGFloat, visit: PanelVisit, onHeight: @escaping (CGFloat) -> Void) {
        self.content = content
        self.width = width
        self.visit = visit
        self.onHeight = onHeight
    }

    var body: some View {
        IdealHeight(limit: visit.maxHeight) { content.id(visit.number) }
            .frame(width: width)
            .onGeometryChange(for: CGFloat.self, of: { $0.size.height }, action: onHeight)
            // The window grows and shrinks over the content, which stays at the top.
            .frame(maxHeight: .infinity, alignment: .top)
    }
}

/// Gives the content the height it wants, but never more than the limit.
private struct IdealHeight: Layout {
    let limit: CGFloat

    func sizeThatFits(proposal: ProposedViewSize, subviews: Subviews, cache: inout ()) -> CGSize {
        guard let content = subviews.first else { return .zero }
        let ideal = content.sizeThatFits(ProposedViewSize(width: proposal.width, height: nil))
        return CGSize(width: ideal.width, height: min(ideal.height, limit))
    }

    func placeSubviews(in bounds: CGRect, proposal: ProposedViewSize, subviews: Subviews, cache: inout ()) {
        subviews.first?.place(at: bounds.origin, proposal: ProposedViewSize(bounds.size))
    }
}
