import SwiftUI

/// What is new each time the panel opens.
@MainActor
final class PanelVisit: ObservableObject {
    /// The identity of the content.
    @Published var number = 0
    @Published var isOpen = false
    @Published var maxHeight: CGFloat = .greatestFiniteMagnitude
}

/// The content of the panel, as tall as it wants to be up to a limit. It reports its height to the window.
struct PanelContent<Content: View>: View {
    let content: Content
    let width: CGFloat
    @ObservedObject var visit: PanelVisit
    let onHeight: (CGFloat) -> Void

    var body: some View {
        // SwiftUI also goes on with the views of a closed window, and VoiceOver would say what changes in them.
        IdealHeight(limit: visit.maxHeight) {
            if visit.isOpen { content.environment(\.panelMaxHeight, visit.maxHeight).id(visit.number) }
        }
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
