import SwiftUI

/// The measures that the panel and the windows share.
enum Theme {
    /// Symbols and chevrons share one gutter, so that every name starts at the same edge.
    static let gutter: CGFloat = 24
    static let gap: CGFloat = 8

    static let panelWidth: CGFloat = 360
    static let panelMaxHeight: CGFloat = 640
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
    // Made of `Color.primary`, because that turns white in a selected row, and a colour of AppKit does not.
    func resolve(in environment: EnvironmentValues) -> Color {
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

extension Color {
    /// For a place that needs a colour and not a style. It is strong enough in both modes.
    static var detail: Color { .primary.opacity(0.9) }
}
