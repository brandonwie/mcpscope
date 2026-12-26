import AppKit
import SwiftUI

/// Creates a fresh hosting view each time the panel opens, measures its initial height synchronously, and lets the
/// panel drop the view on close so a closed panel stops observing changes and posting VoiceOver announcements.
@MainActor
package final class PanelHost {
    private let makeMounted: @MainActor (CGFloat, @escaping (CGFloat) -> Void) -> (view: NSView, height: CGFloat)

    package init<Content: View>(width: CGFloat, @ViewBuilder content: @escaping @MainActor () -> Content) {
        makeMounted = { limit, onHeight in
            var measured: CGFloat = 0
            let root = PanelContent(content: content(), width: width, maxHeight: limit) { height in
                measured = height.rounded(.up)
                onHeight(height)
            }
            let hosting = NSHostingView(rootView: root)
            // Measure while NSHostingView's default sizingOptions are active, then clear them so AppKit never
            // fights manual panel resizing.
            let initial = hosting.fittingSize.height.rounded(.up)
            hosting.sizingOptions = []
            let height = initial > 0 ? initial : measured
            hosting.frame = NSRect(x: 0, y: 0, width: width, height: height > 0 ? height : limit)
            hosting.layoutSubtreeIfNeeded()
            return (hosting, measured > 0 ? measured : height)
        }
    }

    /// Mounts a new SwiftUI tree, computes its initial height synchronously, and lays it out at that size so the
    /// panel opens at its final height with its AppKit subviews (such as the search field) already present.
    package func mount(maxHeight: CGFloat, onHeight: @escaping (CGFloat) -> Void) -> (view: NSView, height: CGFloat) {
        makeMounted(maxHeight, onHeight)
    }
}

/// The content of the panel, as tall as it wants to be up to a limit. It reports its height to the window.
private struct PanelContent<Content: View>: View {
    let content: Content
    let width: CGFloat
    let maxHeight: CGFloat
    let onHeight: (CGFloat) -> Void

    var body: some View {
        IdealHeight(limit: maxHeight) { content.environment(\.panelMaxHeight, maxHeight) }
            .frame(width: width)
            .onGeometryChange(for: CGFloat.self, of: { $0.size.height }, action: onHeight)
            // The window grows and shrinks over the content, which stays at the top.
            .frame(maxHeight: .infinity, alignment: .top)
    }
}

/// Gives the content the height it wants, but never more than the limit.
private struct IdealHeight: Layout {
    let limit: CGFloat

    func sizeThatFits(proposal: ProposedViewSize, subviews: Subviews, cache: inout ()) -> CGSize {
        guard let content = subviews.first else { return .zero }
        let ideal = content.sizeThatFits(ProposedViewSize(width: proposal.width, height: nil))
        return CGSize(width: ideal.width, height: min(ideal.height, limit))
    }

    func placeSubviews(in bounds: CGRect, proposal: ProposedViewSize, subviews: Subviews, cache: inout ()) {
        subviews.first?.place(at: bounds.origin, proposal: ProposedViewSize(bounds.size))
    }
}
