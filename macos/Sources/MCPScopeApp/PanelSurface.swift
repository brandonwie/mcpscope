import AppKit

/// The rounded, translucent background of the panel.
final class PanelSurface: NSView {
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
