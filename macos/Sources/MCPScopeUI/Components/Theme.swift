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

extension ShapeStyle where Self == Color {
    /// The colour of second-level text. The system's secondary colour is too weak for 12 points over the
    /// material of the panel.
    static var detail: Color { .primary.opacity(0.78) }
}
