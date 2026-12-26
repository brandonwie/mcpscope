import AppKit
import MCPScopeUI

extension NSStatusItem {
    /// The frame of the icon on the screen.
    var iconFrame: NSRect {
        guard let button, let window = button.window else { return .zero }
        return window.convertToScreen(button.convert(button.bounds, to: nil))
    }

    /// The icon that the panel opens under, and its screen.
    var place: (icon: NSRect, screen: PanelPlacement.Screen)? {
        guard let home = button?.window?.screen ?? NSScreen.screens.first else { return nil }
        var icon = iconFrame
        if icon.height < 1 {
            // The icon has no place in the menu bar (hidden by the user or by a tool), but the panel can still be opened.
            icon = NSRect(x: home.visibleFrame.maxX - 40, y: home.visibleFrame.maxY, width: 32, height: 24)
        }
        return PanelPlacement.icon(icon, home: .init(home), screens: NSScreen.screens.map(PanelPlacement.Screen.init), pointer: NSEvent.mouseLocation)
    }
}

private extension PanelPlacement.Screen {
    init(_ screen: NSScreen) { self.init(frame: screen.frame, visible: screen.visibleFrame) }
}
