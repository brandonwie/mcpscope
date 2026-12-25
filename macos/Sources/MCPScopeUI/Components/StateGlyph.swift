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
        case .fine: return .green
        case .paused, .note, .working: return .gray
        case .problem: return .orange
        case .critical: return .red
        }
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
}

struct GlyphView: View {
    let glyph: StateGlyph
    var size: CGFloat = 13
    /// Stronger in a selected row, where a coloured symbol would disappear.
    @Environment(\.backgroundProminence) private var prominence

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

    /// The sign inside the shape. Black on orange, because white on orange is hard to see.
    private var mark: Color {
        if prominence == .increased { return .accentColor }
        return glyph == .problem ? .black : .white
    }
}
