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
    static func main(store: AppStore) -> NSWindow {
        let hosting = NSHostingController(rootView: MainWindowView(store: store))
        // The user decides how large the window is, not the page in it.
        hosting.sizingOptions = []
        hosting.sceneBridgingOptions = [.toolbars, .title]
        let window = NSWindow(contentViewController: hosting)
        window.styleMask = [.titled, .closable, .miniaturizable, .resizable, .fullSizeContentView]
        window.title = "MCPScope"
        window.toolbarStyle = .unified
        window.collectionBehavior = [.moveToActiveSpace, .fullScreenPrimary]
        window.contentMinSize = NSSize(width: 900, height: 560)
        window.setContentSize(NSSize(width: 1180, height: 760))
        window.restorePlace("MCPScopeMain")
        return window
    }

    static func settings(store: AppStore, loginItem: any LoginItemManaging) -> NSWindow {
        let hosting = NSHostingController(rootView: SettingsView(store: store, loginItem: loginItem))
        let window = NSWindow(contentViewController: hosting)
        window.styleMask = [.titled, .closable]
        window.title = "MCPScope Settings"
        window.collectionBehavior = .moveToActiveSpace
        window.restorePlace("MCPScopeSettings")
        return window
    }

    /// The window opens where it was, the first time in the middle of the screen.
    private func restorePlace(_ name: String) {
        if !setFrameUsingName(name) { center() }
        setFrameAutosaveName(name)
    }
}
