import SwiftUI

/// The measures that the panel and the windows share.
package enum Theme {
    /// Symbols and chevrons share one gutter, so that every name starts at the same edge.
    static let gutter: CGFloat = 24
    static let gap: CGFloat = 8

    package static let panelWidth: CGFloat = 360
    package static let panelMaxHeight: CGFloat = 640
    static let panelEdge: CGFloat = 14
    /// Where a name starts in the panel.
    static let panelText = panelEdge + gutter + gap

    static let pageEdge: CGFloat = 20
    /// A form does not grow wider than this, so that a name and its switch stay together.
    static let formWidth: CGFloat = 760
}

extension Font {
    static let panelHeadline = Font.system(size: 15, weight: .semibold)
    /// The name of a repository in the panel.
    static let panelTitle = Font.system(size: 14, weight: .semibold)
    /// The name of a server in the panel.
    static let panelBody = Font.system(size: 14)
    static let pageHeadline = Font.system(size: 20, weight: .semibold)
    /// Explanations and other text of the second level. Nothing is smaller than 11 points.
    static let detail = Font.system(size: 12)
}

/// The colour of second-level text. The system's secondary colour is too weak for 12 points over the material of
/// the panel. In dark mode this material is a middle grey, so the text needs more strength there.
struct DetailStyle: ShapeStyle {
    func resolve(in environment: EnvironmentValues) -> Color {
        // On the blue of a selected row the words need the full strength of the title.
        if environment.backgroundProminence == .increased { return .white }
        guard environment.colorScheme == .dark else { return .primary.opacity(0.78) }
        return environment.isOverLight ? .white : .primary.opacity(0.9)
    }
}

private struct OverLight: EnvironmentKey {
    static let defaultValue = false
}

extension EnvironmentValues {
    /// The text stands in a row that has a light behind it. In dark mode only white is strong enough there.
    var isOverLight: Bool {
        get { self[OverLight.self] }
        set { self[OverLight.self] = newValue }
    }
}

extension ShapeStyle where Self == DetailStyle {
    static var detail: DetailStyle { DetailStyle() }
}
