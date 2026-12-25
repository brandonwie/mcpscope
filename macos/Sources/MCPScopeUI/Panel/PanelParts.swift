import SwiftUI

extension Theme {
    /// The height of a row with one line in the panel.
    static let panelRow: CGFloat = 30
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

/// A row that does something on a click. It lights up under the pointer, like an item in a menu.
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

/// The light behind a row that the arrow keys have reached, or that the pointer is over. It is grey, because
/// blue means "on" and "press me".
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
                RoundedRectangle(cornerRadius: 6)
                    .fill(.primary.opacity(strength))
                    // More light would make the text harder to read. So with more contrast the row gets a line.
                    .strokeBorder(.primary.opacity(isLit && contrast == .increased ? 0.7 : 0), lineWidth: 1)
                    .padding(.horizontal, 6)
            }
            .onHover { isPointerOver = followsPointer && $0 }
    }

    private var isLit: Bool { strength > 0 }
    private var strength: Double {
        guard isEnabled else { return 0 }
        return isHighlighted ? 0.12 : isPointerOver ? 0.07 : 0
    }
}

/// The keys of a shortcut at the right end of a row.
struct ShortcutHint: View {
    let keys: String

    init(_ keys: String) { self.keys = keys }

    var body: some View {
        Text(keys).font(.system(size: 13)).foregroundStyle(.detail).accessibilityHidden(true)
    }
}
