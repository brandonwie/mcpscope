import AppKit

/// Where the panel opens: under the icon, like the menus of macOS. All values are in the coordinates of AppKit,
/// with the origin at the lower left corner of the main screen.
package enum PanelPlacement {
    package struct Screen: Equatable {
        package let frame: NSRect
        /// Without the menu bar and the Dock.
        package let visible: NSRect

        package init(frame: NSRect, visible: NSRect) {
            self.frame = frame
            self.visible = visible
        }
    }

    private static let gap: CGFloat = 6
    private static let margin: CGFloat = 8

    /// The upper left corner of the panel, and how high it may be there.
    package static func place(under icon: NSRect, on screen: Screen, width: CGFloat) -> (topLeft: NSPoint, maxHeight: CGFloat) {
        let visible = screen.visible
        // The left edge is on the icon, or the right edge when that does not fit.
        var x = icon.minX
        if x + width > visible.maxX - margin { x = icon.maxX - width }
        x = max(min(x, visible.maxX - margin - width), visible.minX + margin)
        // With a hidden menu bar the visible part reaches the top of the screen, but the icon still tells where the bar ends.
        let top = (min(visible.maxY, icon.minY) - gap).rounded()
        return (NSPoint(x: x.rounded(), y: top), top - visible.minY - margin)
    }

    /// The icon that the user has clicked, and its screen. Each menu bar shows the icon, but AppKit knows the place
    /// of only one of them, on the screen `home`. The pointer tells where the others are.
    package static func icon(_ icon: NSRect, home: Screen, screens: [Screen], pointer: NSPoint) -> (icon: NSRect, screen: Screen) {
        // While the icon goes to another screen, its window names one screen and still has its place on the other.
        let home = screens.first { $0.frame.intersects(icon) } ?? home
        guard let screen = screens.first(where: { NSMouseInRect(pointer, $0.frame, false) }), screen != home else { return (icon, home) }
        let isBarHidden = screen.visible.maxY == screen.frame.maxY
        let barEnd = isBarHidden ? screen.frame.maxY - (home.frame.maxY - icon.minY) : screen.visible.maxY
        guard pointer.y >= barEnd else { return (icon, home) }
        return (NSRect(x: pointer.x - icon.width / 2, y: barEnd, width: icon.width, height: icon.height), screen)
    }
}
