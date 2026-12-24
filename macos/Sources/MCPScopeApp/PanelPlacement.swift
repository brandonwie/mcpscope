import AppKit

/// Where the panel goes. Follows the menus of macOS: left edge on the icon, or right edge on the icon when that does not fit.
@MainActor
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

    /// The frame of the icon and its screen. With several displays each menu bar shows the icon, but AppKit
    /// knows one window for it, so a click in another menu bar is placed by the pointer.
    static func icon(of statusItem: NSStatusItem) -> (frame: NSRect, screen: NSScreen)? {
        guard let primary = NSScreen.screens.first else { return nil }
        let screen = statusItem.button?.window?.screen ?? primary
        var icon = statusItem.iconFrame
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
}

extension NSStatusItem {
    /// The place of the icon on the screen.
    var iconFrame: NSRect {
        guard let button, let window = button.window else { return .zero }
        return window.convertToScreen(button.convert(button.bounds, to: nil))
    }
}
