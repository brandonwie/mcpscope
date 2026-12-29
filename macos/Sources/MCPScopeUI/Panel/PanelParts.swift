import SwiftUI

extension Theme {
    /// The height of a row with one line in the panel — generous enough for comfortable clicking.
    static let panelRow: CGFloat = 34
}

private struct PanelMaxHeight: EnvironmentKey {
    static let defaultValue = Theme.panelMaxHeight
}

extension EnvironmentValues {
    /// How tall the panel can be on its screen. Only the window of the panel knows that, and it sets this value when
    /// the screen has less room than `Theme.panelMaxHeight`.
    package var panelMaxHeight: CGFloat {
        get { self[PanelMaxHeight.self] }
        set { self[PanelMaxHeight.self] = newValue }
    }
}

/// The header, the list and the footer below each other, and at times the offer to undo at the end. Only the list
/// gets less room than it wants when the panel would be too tall, and then it scrolls.
struct PanelStack: Layout {
    let maxHeight: CGFloat

    func sizeThatFits(proposal: ProposedViewSize, subviews: Subviews, cache: inout ()) -> CGSize {
        CGSize(width: Theme.panelWidth, height: heights(of: subviews, limit: proposal.height).reduce(0, +))
    }

    func placeSubviews(in bounds: CGRect, proposal: ProposedViewSize, subviews: Subviews, cache: inout ()) {
        var top = bounds.minY
        for (part, height) in zip(subviews, heights(of: subviews, limit: bounds.height)) {
            part.place(at: CGPoint(x: bounds.minX, y: top), proposal: ProposedViewSize(width: Theme.panelWidth, height: height))
            top += height
        }
    }

    private func heights(of parts: Subviews, limit: CGFloat?) -> [CGFloat] {
        var heights = parts.map { $0.sizeThatFits(ProposedViewSize(width: Theme.panelWidth, height: nil)).height }
        let undo = heights.count > 3 ? heights[3] : 0
        // The offer to undo comes and goes. A tall panel always keeps room for it. Otherwise the list would get
        // shorter then, and the footer would jump away from under the pointer.
        let room = min(maxHeight - PanelUndo.height, (limit ?? .infinity) - undo)
        let excess = heights.prefix(3).reduce(0, +) - room
        if excess > 0, heights.indices.contains(1) { heights[1] = max(0, heights[1] - excess) }
        return heights
    }
}

/// A line between two parts of the panel. It does not touch the edges.
struct PanelDivider: View {
    var body: some View {
        Divider().padding(.horizontal, Theme.panelEdge)
    }
}

/// A row that does something on a click. It lights up clearly under the pointer or keyboard highlight.
struct PanelRowStyle: ButtonStyle {
    var isHighlighted = false

    func makeBody(configuration: Configuration) -> some View {
        configuration.label
            .padding(.horizontal, Theme.panelEdge)
            .frame(maxWidth: .infinity, alignment: .leading)
            .contentShape(Rectangle())
            .modifier(RowLight(isHighlighted: isHighlighted || configuration.isPressed, followsPointer: true))
    }
}

/// The highlight behind a row reached by the arrow keys or hovered by the pointer.
/// Keyboard selection uses a subtle brand-tinted pill and border; pointer hover uses a crisp neutral wash.
struct RowLight: ViewModifier {
    let isHighlighted: Bool
    var followsPointer = false
    @State private var isPointerOver = false
    @Environment(\.isEnabled) private var isEnabled
    @Environment(\.colorScheme) private var colorScheme
    @Environment(\.colorSchemeContrast) private var contrast

    func body(content: Content) -> some View {
        content
            // Second-level text gets its white from `DetailStyle`.
            .foregroundStyle(isLit && colorScheme == .dark ? AnyShapeStyle(.white) : AnyShapeStyle(.primary))
            .environment(\.isOverLight, isLit)
            .opacity(isEnabled ? 1 : 0.5)
            .background {
                RoundedRectangle(cornerRadius: 8, style: .continuous)
                    .fill(fillColor)
                    .strokeBorder(strokeColor, lineWidth: contrast == .increased ? 1.5 : 1)
                    .padding(.horizontal, 6)
            }
            .onHover { isPointerOver = followsPointer && $0 }
    }

    private var isLit: Bool { isEnabled && (isHighlighted || isPointerOver) }

    private var fillColor: Color {
        guard isEnabled else { return .clear }
        if isHighlighted {
            return colorScheme == .dark
                ? Color(red: 0.24, green: 0.84, blue: 0.67).opacity(contrast == .increased ? 0.28 : 0.18)
                : Color(red: 0.04, green: 0.49, blue: 0.42).opacity(contrast == .increased ? 0.20 : 0.13)
        }
        if isPointerOver {
            return .primary.opacity(colorScheme == .dark ? 0.10 : 0.07)
        }
        return .clear
    }

    private var strokeColor: Color {
        guard isEnabled else { return .clear }
        if isHighlighted {
            return contrast == .increased
                ? Theme.brand
                : Theme.brand.opacity(colorScheme == .dark ? 0.50 : 0.35)
        }
        if isPointerOver && contrast == .increased {
            return .primary.opacity(0.65)
        }
        return .clear
    }
}

/// The keys of a shortcut in a subtle, legible keycap pill at the right end of a row.
struct ShortcutHint: View {
    let keys: String
    @Environment(\.colorScheme) private var colorScheme
    @Environment(\.colorSchemeContrast) private var contrast

    init(_ keys: String) { self.keys = keys }

    var body: some View {
        Text(keys)
            .font(.system(size: 11.5, weight: .medium, design: .monospaced))
            .foregroundStyle(.detail)
            .padding(.horizontal, 6)
            .padding(.vertical, 2)
            .background {
                RoundedRectangle(cornerRadius: 5, style: .continuous)
                    .fill(.primary.opacity(colorScheme == .dark ? 0.09 : 0.06))
                    .strokeBorder(
                        .primary.opacity(contrast == .increased ? 0.45 : (colorScheme == .dark ? 0.14 : 0.10)),
                        lineWidth: 1
                    )
            }
            .accessibilityHidden(true)
    }
}
