import AppKit
import MCPScopeUI
import SwiftUI

/// A window with one SwiftUI view. The view lives only while the window is open. So each opening loads fresh
/// data, and a closed window costs nothing.
@MainActor
final class WindowController: NSObject, NSWindowDelegate {
    private let surface: Surface
    private let store: AppStore
    private let make: () -> NSWindow
    private(set) var window: NSWindow?

    init(_ surface: Surface, store: AppStore, make: @escaping () -> NSWindow) {
        self.surface = surface
        self.store = store
        self.make = make
    }

    /// The open window, or a new one that does not show yet.
    func open() -> NSWindow {
        if let window { return window }
        let window = make()
        window.delegate = self
        window.surface = surface
        window.isReleasedWhenClosed = false
        window.isRestorable = false
        window.tabbingMode = .disallowed
        self.window = window
        store.surfaceAppeared(surface)
        return window
    }

    /// A question or a form is open in the window. A log out must not wait for it.
    func window(_ window: NSWindow, willPositionSheet sheet: NSWindow, using rect: NSRect) -> NSRect {
        sheet.preventsApplicationTerminationWhenModal = false
        return rect
    }

    func windowWillClose(_ notification: Notification) {
        store.surfaceDisappeared(surface)
        // The next window saves its place under the same name.
        window?.setFrameAutosaveName("")
        window = nil
    }
}

extension NSWindow {
    /// What the store calls this window. Nil for a form, a question and the windows of macOS, such as the one about this app.
    var surface: Surface? {
        get { identifier.flatMap { Surface(rawValue: $0.rawValue) } }
        set { identifier = newValue.map { NSUserInterfaceItemIdentifier($0.rawValue) } }
    }

    static func main(store: AppStore) -> NSWindow {
        // The hosting controller replaces the smallest size of the window with the one of its view, so the view
        // has to say it: 900 by 560, without the 52 points of the title bar. Above that, the user decides how
        // large the window is, and not the page in it.
        let hosting = NSHostingController(rootView: MainWindowView(store: store).frame(minWidth: 900, minHeight: 560 - 52))
        hosting.sizingOptions = .minSize
        hosting.sceneBridgingOptions = [.toolbars, .title]
        let window = NSWindow.titled([.miniaturizable, .resizable, .fullSizeContentView], "MCPScope")
        window.toolbarStyle = .unified
        window.collectionBehavior = [.moveToActiveSpace, .fullScreenPrimary]
        // The style comes first: only then the hosting controller gives the window a toolbar.
        window.contentViewController = hosting
        window.setContentSize(NSSize(width: 1180, height: 760))
        window.restorePlace("MCPScopeMain")
        return window
    }

    static func settings(store: AppStore, loginItem: any LoginItemManaging) -> NSWindow {
        let hosting = NSHostingController(rootView: SettingsView(store: store, loginItem: loginItem))
        let window = NSWindow.titled([], "MCPScope Settings")
        window.collectionBehavior = .moveToActiveSpace
        window.contentViewController = hosting
        // Without its real size, the window would not open in the middle.
        window.setContentSize(hosting.view.fittingSize)
        window.restorePlace("MCPScopeSettings")
        return window
    }

    private static func titled(_ style: StyleMask, _ title: String) -> NSWindow {
        let window = NSWindow(contentRect: .zero, styleMask: style.union([.titled, .closable]), backing: .buffered, defer: true)
        window.title = title
        return window
    }

    /// The window opens where it was, the first time in the middle of the screen.
    private func restorePlace(_ name: String) {
        if !setFrameUsingName(name) { center() }
        // A screen can be narrower or shorter than the window, or a saved place can lie outside it.
        if let visible = (screen ?? .main)?.visibleFrame {
            let fitted = WindowPlacement.fit(frame, in: visible)
            if fitted != frame { setFrame(fitted, display: false) }
        }
        setFrameAutosaveName(name)
    }
}
