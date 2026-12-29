import AppKit
import SwiftUI

/// The measures, colours and surface styles shared across the panel and windows.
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
    static let overviewEdge: CGFloat = 24
    /// A form does not grow wider than this, so that a name and its switch stay together.
    static let formWidth: CGFloat = 760

    static let cardRadius: CGFloat = 12
    static let controlRadius: CGFloat = 8
    static let railRowHeight: CGFloat = 36
    static let minHitHeight: CGFloat = 32
    static let sectionSpacing: CGFloat = 20

    /// MCPScope's crafted emerald-teal accent for controls, switches, focus rings and prominent buttons.
    /// Maintains >= 4.8:1 contrast against white button labels in normal mode and >= 7:1 in Increased Contrast.
    static let brand = Color(nsColor: NSColor(name: nil) { appearance in
        switch appearance.bestMatch(from: [.aqua, .darkAqua, .accessibilityHighContrastAqua, .accessibilityHighContrastDarkAqua]) {
        case .accessibilityHighContrastAqua:
            return NSColor(srgbRed: 0.024, green: 0.369, blue: 0.314, alpha: 1) // #065E50
        case .accessibilityHighContrastDarkAqua:
            return NSColor(srgbRed: 0.047, green: 0.455, blue: 0.388, alpha: 1) // #0C7463
        case .darkAqua:
            return NSColor(srgbRed: 0.055, green: 0.506, blue: 0.431, alpha: 1) // #0E816E
        default:
            return NSColor(srgbRed: 0.039, green: 0.478, blue: 0.408, alpha: 1) // #0A7A68
        }
    })
}

extension Font {
    static let panelHeadline = Font.system(size: 15, weight: .semibold)
    /// The name of a repository in the panel.
    static let panelTitle = Font.system(size: 14, weight: .semibold)
    /// The name of a server in the panel.
    static let panelBody = Font.system(size: 14)
    static let heroHeadline = Font.system(size: 22, weight: .bold)
    static let pageHeadline = Font.system(size: 20, weight: .semibold)
    static let sectionTitle = Font.system(size: 15, weight: .semibold)
    static let cardTitle = Font.system(size: 14, weight: .semibold)
    static let metricValue = Font.system(size: 15, weight: .semibold)
    static let navGroup = Font.system(size: 11.5, weight: .semibold)
    static let navItem = Font.system(size: 13.5, weight: .medium)
    /// Explanations and other text of the second level. Nothing is smaller than 11 points.
    static let detail = Font.system(size: 12)
}

/// The colour of second-level text. Strong enough for comfortable reading across light, dark, and
/// Increased Contrast modes, over cards, materials, and selected rows.
struct DetailStyle: ShapeStyle {
    func resolve(in environment: EnvironmentValues) -> Color {
        // On a solid accent-coloured selection the words need the full strength of the title.
        if environment.backgroundProminence == .increased { return .white }
        if environment.colorSchemeContrast == .increased {
            return environment.colorScheme == .dark ? .white : .primary
        }
        guard environment.colorScheme == .dark else { return .primary.opacity(0.80) }
        return environment.isOverLight ? .white : .primary.opacity(0.90)
    }
}

/// Accessible emerald-teal ink for icons and interactive labels on neutral surfaces.
struct BrandInkStyle: ShapeStyle {
    func resolve(in environment: EnvironmentValues) -> Color {
        if environment.backgroundProminence == .increased { return .white }
        let high = environment.colorSchemeContrast == .increased
        if environment.colorScheme == .dark {
            return high
                ? Color(red: 0.49, green: 0.96, blue: 0.82)
                : Color(red: 0.30, green: 0.88, blue: 0.71)
        }
        return high
            ? Color(red: 0.02, green: 0.31, blue: 0.26)
            : Color(red: 0.03, green: 0.42, blue: 0.36)
    }
}

/// Soft emerald-teal surface tint for active pills, badges, and selected rail rows.
struct BrandWashStyle: ShapeStyle {
    func resolve(in environment: EnvironmentValues) -> Color {
        let high = environment.colorSchemeContrast == .increased
        if environment.colorScheme == .dark {
            return Color(red: 0.24, green: 0.84, blue: 0.67).opacity(high ? 0.26 : 0.16)
        }
        return Color(red: 0.04, green: 0.49, blue: 0.42).opacity(high ? 0.20 : 0.12)
    }
}

/// Subtle tinted canvas behind elevated cards on landing and overview pages.
struct AppCanvasStyle: ShapeStyle {
    func resolve(in environment: EnvironmentValues) -> Color {
        if environment.colorSchemeContrast == .increased {
            return Color(nsColor: .windowBackgroundColor)
        }
        return environment.colorScheme == .dark
            ? Color(red: 0.09, green: 0.105, blue: 0.102)
            : Color(red: 0.955, green: 0.968, blue: 0.965)
    }
}

/// Elevated surface for cards and grouped panels.
struct CardFillStyle: ShapeStyle {
    func resolve(in environment: EnvironmentValues) -> Color {
        if environment.colorSchemeContrast == .increased {
            return environment.colorScheme == .dark
                ? Color(red: 0.14, green: 0.155, blue: 0.15)
                : Color.white
        }
        return environment.colorScheme == .dark
            ? Color(red: 0.135, green: 0.155, blue: 0.152)
            : Color.white
    }
}

/// Tactile hover surface for clickable cards and controls.
struct CardHoverStyle: ShapeStyle {
    func resolve(in environment: EnvironmentValues) -> Color {
        if environment.colorSchemeContrast == .increased {
            return environment.colorScheme == .dark
                ? Color(red: 0.20, green: 0.23, blue: 0.22)
                : Color(red: 0.91, green: 0.95, blue: 0.94)
        }
        return environment.colorScheme == .dark
            ? Color(red: 0.165, green: 0.195, blue: 0.190)
            : Color(red: 0.945, green: 0.978, blue: 0.970)
    }
}

/// Hairline border for cards and controls, strengthened when Increase Contrast is enabled.
struct CardBorderStyle: ShapeStyle {
    func resolve(in environment: EnvironmentValues) -> Color {
        Self.color(colorScheme: environment.colorScheme, contrast: environment.colorSchemeContrast)
    }

    static func color(colorScheme: ColorScheme, contrast: ColorSchemeContrast) -> Color {
        let high = contrast == .increased
        if colorScheme == .dark {
            return Color.white.opacity(high ? 0.50 : 0.11)
        }
        return Color(red: 0.04, green: 0.18, blue: 0.16).opacity(high ? 0.45 : 0.10)
    }
}

/// Ground behind the grouped navigation rail.
struct RailBackgroundStyle: ShapeStyle {
    func resolve(in environment: EnvironmentValues) -> Color {
        if environment.colorSchemeContrast == .increased {
            return environment.colorScheme == .dark
                ? Color(red: 0.08, green: 0.09, blue: 0.09)
                : Color(red: 0.94, green: 0.955, blue: 0.95)
        }
        return environment.colorScheme == .dark
            ? Color(red: 0.105, green: 0.122, blue: 0.120)
            : Color(red: 0.930, green: 0.952, blue: 0.948)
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

extension ShapeStyle where Self == BrandInkStyle {
    static var brandInk: BrandInkStyle { BrandInkStyle() }
}

extension ShapeStyle where Self == BrandWashStyle {
    static var brandWash: BrandWashStyle { BrandWashStyle() }
}

extension ShapeStyle where Self == AppCanvasStyle {
    static var appCanvas: AppCanvasStyle { AppCanvasStyle() }
}

extension ShapeStyle where Self == CardFillStyle {
    static var cardFill: CardFillStyle { CardFillStyle() }
}

extension ShapeStyle where Self == CardHoverStyle {
    static var cardHoverFill: CardHoverStyle { CardHoverStyle() }
}

extension ShapeStyle where Self == CardBorderStyle {
    static var cardBorder: CardBorderStyle { CardBorderStyle() }
}

extension ShapeStyle where Self == RailBackgroundStyle {
    static var railBackground: RailBackgroundStyle { RailBackgroundStyle() }
}

/// Elevated rounded card container with light/dark/increased-contrast borders and optional status tinting.
struct CardContainer: ViewModifier {
    var radius: CGFloat = Theme.cardRadius
    var tint: StateGlyph? = nil
    var isHovered: Bool = false

    @Environment(\.colorScheme) private var colorScheme
    @Environment(\.colorSchemeContrast) private var contrast

    func body(content: Content) -> some View {
        let shape = RoundedRectangle(cornerRadius: radius, style: .continuous)
        content
            .background {
                ZStack {
                    shape.fill(isHovered ? AnyShapeStyle(.cardHoverFill) : AnyShapeStyle(.cardFill))
                    if let tint {
                        shape.fill(tint.surface(colorScheme: colorScheme, contrast: contrast))
                    }
                    shape.strokeBorder(borderColor, lineWidth: contrast == .increased ? 1.5 : 1)
                }
            }
            .shadow(
                color: colorScheme == .dark || contrast == .increased
                    ? .clear
                    : Color(red: 0.03, green: 0.14, blue: 0.12).opacity(isHovered ? 0.09 : 0.05),
                radius: isHovered ? 6 : 3,
                y: isHovered ? 2 : 1
            )
    }

    private var borderColor: Color {
        if let tint {
            return tint.border(colorScheme: colorScheme, contrast: contrast)
        }
        if isHovered {
            return contrast == .increased
                ? Theme.brand
                : Theme.brand.opacity(colorScheme == .dark ? 0.55 : 0.38)
        }
        return CardBorderStyle.color(colorScheme: colorScheme, contrast: contrast)
    }
}

extension View {
    func cardContainer(radius: CGFloat = Theme.cardRadius, tint: StateGlyph? = nil, isHovered: Bool = false) -> some View {
        modifier(CardContainer(radius: radius, tint: tint, isHovered: isHovered))
    }
}
