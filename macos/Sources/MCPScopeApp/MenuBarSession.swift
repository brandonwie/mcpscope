import AppKit

/// macOS 27 runs a "session" for status items that show their own window (`NSStatusItemExpandedInterfaceDelegate`):
/// it draws the highlight behind the icon, keeps the menu bar on screen over a full-screen app, and ends on Escape.
/// `NSStatusBarButton.highlight` draws nothing there. The calls go by name because older SDKs do not declare the API.
@MainActor
enum MenuBarSession {
    static func isAvailable(on item: NSStatusItem) -> Bool {
        item.responds(to: NSSelectorFromString("setExpandedInterfaceDelegate:"))
    }

    static func setDelegate(_ delegate: NSObject, on item: NSStatusItem) {
        guard isAvailable(on: item) else { return }
        item.setValue(delegate, forKey: "expandedInterfaceDelegate")
    }

    static func isRunning(on item: NSStatusItem) -> Bool {
        session(of: item) != nil
    }

    static func end(on item: NSStatusItem) {
        _ = session(of: item)?.perform(NSSelectorFromString("cancel"))
    }

    private static func session(of item: NSStatusItem) -> NSObject? {
        guard isAvailable(on: item) else { return nil }
        return item.value(forKey: "expandedInterfaceSession") as? NSObject
    }
}
