import AppKit

/// The menu bar icon: three switches. It says with its shape alone whether something needs the user.
///
/// The shapes come from `icons/switch` of the design. They are drawn in code, on whole points, so that they
/// are sharp on every screen. All have the same width, so the icons beside them never move.
enum StatusGlyph {
    /// Two switches up, one down.
    case running
    /// The third switch is an exclamation mark.
    case needsUser
    /// The switches are crossed out.
    case stopped

    private static let size = NSSize(width: 18, height: 18)

    /// A template image: macOS gives it the colour that fits the menu bar.
    var image: NSImage {
        let shape = path
        let image = NSImage(size: Self.size, flipped: true) { _ in
            guard let context = NSGraphicsContext.current?.cgContext else { return false }
            context.addPath(shape)
            context.fillPath(using: .evenOdd)
            return true
        }
        image.isTemplate = true
        return image
    }

    /// The black part of the image. The origin is the upper left corner.
    private var path: CGPath {
        switch self {
        case .running:
            return Self.switches([.up, .up, .down])
        case .needsUser:
            let path = CGMutablePath()
            path.addPath(Self.switches([.up, .up]))
            path.addRoundedRect(in: CGRect(x: 14, y: 2, width: 3, height: 9), cornerWidth: 1.5, cornerHeight: 1.5)
            path.addEllipse(in: CGRect(x: 14, y: 13, width: 3, height: 3))
            return path
        case .stopped:
            let slash = CGMutablePath()
            slash.addLines(between: [CGPoint(x: 1.5, y: 16.5), CGPoint(x: 16.5, y: 1.5)])
            // The gap goes beyond the corners, so that its ends do not show.
            let gap = CGMutablePath()
            gap.addLines(between: [CGPoint(x: -4, y: 22), CGPoint(x: 22, y: -4)])
            return Self.switches([.solid, .solid, .solid])
                .subtracting(gap.copy(strokingWithWidth: 4, lineCap: .butt, lineJoin: .miter, miterLimit: 10))
                .union(slash.copy(strokingWithWidth: 1.5, lineCap: .round, lineJoin: .round, miterLimit: 10))
        }
    }

    private enum Position { case up, down, solid }

    /// Upright switches side by side. The even-odd rule cuts out the empty half of each.
    private static func switches(_ positions: [Position]) -> CGPath {
        let path = CGMutablePath()
        for (index, position) in positions.enumerated() {
            let left = CGFloat(1 + index * 6)
            path.addRoundedRect(in: CGRect(x: left, y: 3, width: 4, height: 12), cornerWidth: 1.25, cornerHeight: 1.25)
            guard position != .solid else { continue }
            let hole = CGRect(x: left + 1, y: position == .up ? 9 : 4, width: 2, height: 5)
            path.addRoundedRect(in: hole, cornerWidth: 0.4, cornerHeight: 0.4)
        }
        return path
    }
}
