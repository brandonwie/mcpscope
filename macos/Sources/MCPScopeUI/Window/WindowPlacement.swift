import Foundation

/// Keeps a window inside the visible part of its screen when it opens.
package enum WindowPlacement {
    package static func fit(_ frame: NSRect, in visible: NSRect) -> NSRect {
        guard visible.width > 0, visible.height > 0 else { return frame }
        var result = frame
        result.size.width = min(result.width, visible.width)
        result.size.height = min(result.height, visible.height)
        result.origin.x = min(max(result.minX, visible.minX), visible.maxX - result.width)
        result.origin.y = min(max(result.minY, visible.minY), visible.maxY - result.height)
        return result
    }
}
