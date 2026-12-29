import AppKit
import SwiftUI

/// A symbol for a state. Its shape and the word beside it carry the meaning. The colour only repeats it.
public enum StateGlyph: Hashable, Sendable {
    case fine
    /// The user chose this, so it is never an alarm.
    case paused
    /// Nothing is wrong. It is only good to know.
    case note
    /// Something needs the user, or a change has failed.
    case problem
    /// Nothing works.
    case critical
    /// Something runs now.
    case working

    var symbol: String {
        switch self {
        case .fine: return "checkmark.circle.fill"
        case .paused: return "pause.circle.fill"
        case .note: return "info.circle.fill"
        case .problem: return "exclamationmark.triangle.fill"
        case .critical: return "exclamationmark.octagon.fill"
        case .working: return "circle.dotted"
        }
    }

    var color: Color {
        switch self {
        case .fine: return Self.dynamic(
            light: (0.067, 0.502, 0.322),
            lightHigh: (0.039, 0.380, 0.239),
            dark: (0.220, 0.788, 0.522),
            darkHigh: (0.361, 0.878, 0.635)
        )
        case .paused, .note, .working: return Self.dynamic(
            light: (0.322, 0.376, 0.400),
            lightHigh: (0.212, 0.255, 0.275),
            dark: (0.604, 0.663, 0.690),
            darkHigh: (0.769, 0.820, 0.843)
        )
        case .problem: return Self.dynamic(
            light: (0.722, 0.365, 0.000),
            lightHigh: (0.561, 0.275, 0.000),
            dark: (0.961, 0.647, 0.212),
            darkHigh: (1.000, 0.753, 0.361)
        )
        case .critical: return Self.dynamic(
            light: (0.776, 0.157, 0.157),
            lightHigh: (0.600, 0.106, 0.106),
            dark: (0.949, 0.373, 0.361),
            darkHigh: (1.000, 0.502, 0.490)
        )
        }
    }

    /// Subtle surface wash for hero banners, status cards and badges.
    func surface(colorScheme: ColorScheme, contrast: ColorSchemeContrast) -> Color {
        let strength: Double = colorScheme == .dark
            ? (contrast == .increased ? 0.22 : 0.13)
            : (contrast == .increased ? 0.13 : 0.08)
        switch self {
        case .fine: return Color(red: 0.07, green: 0.56, blue: 0.42).opacity(strength)
        case .problem: return Color(red: 0.86, green: 0.47, blue: 0.04).opacity(strength)
        case .critical: return Color(red: 0.82, green: 0.18, blue: 0.18).opacity(strength)
        case .paused, .note, .working: return Color(red: 0.38, green: 0.46, blue: 0.48).opacity(strength)
        }
    }

    /// Hairline border matching this state, strengthened under Increase Contrast.
    func border(colorScheme: ColorScheme, contrast: ColorSchemeContrast) -> Color {
        let strength: Double = contrast == .increased ? 0.72 : (colorScheme == .dark ? 0.36 : 0.28)
        return color.opacity(strength)
    }

    /// What VoiceOver says.
    var label: String {
        switch self {
        case .fine: return "Works"
        case .paused: return "Paused"
        case .note: return "Good to know"
        case .problem: return "Needs attention"
        case .critical: return "Does not work"
        case .working: return "In progress"
        }
    }

    private static func dynamic(
        light: (CGFloat, CGFloat, CGFloat),
        lightHigh: (CGFloat, CGFloat, CGFloat),
        dark: (CGFloat, CGFloat, CGFloat),
        darkHigh: (CGFloat, CGFloat, CGFloat)
    ) -> Color {
        Color(nsColor: NSColor(name: nil) { appearance in
            let rgb: (CGFloat, CGFloat, CGFloat)
            switch appearance.bestMatch(from: [.aqua, .darkAqua, .accessibilityHighContrastAqua, .accessibilityHighContrastDarkAqua]) {
            case .accessibilityHighContrastAqua: rgb = lightHigh
            case .accessibilityHighContrastDarkAqua: rgb = darkHigh
            case .darkAqua: rgb = dark
            default: rgb = light
            }
            return NSColor(srgbRed: rgb.0, green: rgb.1, blue: rgb.2, alpha: 1)
        })
    }
}

struct GlyphView: View {
    let glyph: StateGlyph
    var size: CGFloat = 13
    /// Stronger in a selected row, where a coloured symbol would disappear.
    @Environment(\.backgroundProminence) private var prominence
    @Environment(\.colorScheme) private var colorScheme

    var body: some View {
        if glyph == .working {
            ProgressView()
                .controlSize(.small)
                .scaleEffect(size / 16)
                .frame(width: size, height: size)
                .accessibilityLabel(glyph.label)
        } else {
            Image(systemName: glyph.symbol)
                .symbolRenderingMode(.palette)
                .foregroundStyle(mark, prominence == .increased ? .white : glyph.color)
                .font(.system(size: size))
                .accessibilityLabel(glyph.label)
        }
    }

    /// The sign inside the shape. Black on bright dark-mode amber; crisp white on deep light-mode amber and other fills.
    private var mark: Color {
        if prominence == .increased { return Theme.brand }
        if glyph == .problem, colorScheme == .dark { return .black }
        return .white
    }
}

/// A soft status-tinted tile behind a larger `GlyphView`, used in hero banners and onboarding cards.
struct GlyphBadge: View {
    let glyph: StateGlyph
    var boxSize: CGFloat = 40
    var glyphSize: CGFloat = 22
    @Environment(\.colorScheme) private var colorScheme
    @Environment(\.colorSchemeContrast) private var contrast

    var body: some View {
        let shape = RoundedRectangle(cornerRadius: boxSize * 0.28, style: .continuous)
        ZStack {
            shape.fill(glyph.surface(colorScheme: colorScheme, contrast: contrast))
            shape.strokeBorder(glyph.border(colorScheme: colorScheme, contrast: contrast), lineWidth: contrast == .increased ? 1.5 : 1)
            GlyphView(glyph: glyph, size: glyphSize)
        }
        .frame(width: boxSize, height: boxSize)
    }
}
