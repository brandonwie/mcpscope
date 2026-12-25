import SwiftUI

/// One line of a form: what it is, more about it below, and its buttons at the right. VoiceOver reads the text as
/// one sentence.
struct FactRow<Buttons: View>: View {
    private let title: String
    private let text: String?
    private let glyph: StateGlyph?
    private let buttons: Buttons

    init(_ title: String, _ text: String?, glyph: StateGlyph? = nil, @ViewBuilder buttons: () -> Buttons) {
        self.title = title
        self.text = text
        self.glyph = glyph
        self.buttons = buttons()
    }

    var body: some View {
        HStack(alignment: .firstTextBaseline, spacing: Theme.gap) {
            HStack(alignment: .firstTextBaseline, spacing: Theme.gap) {
                // The symbols are not equally wide, and the text must not move.
                if let glyph { GlyphView(glyph: glyph, size: 14).frame(width: 16) }
                VStack(alignment: .leading, spacing: 2) {
                    Text(title)
                    if let text { Text(text).font(.detail).foregroundStyle(.detail).textSelection(.enabled) }
                }
                .fixedSize(horizontal: false, vertical: true)
            }
            .accessibilityElement(children: .combine).accessibilityAddTraits(.isStaticText)
            Spacer(minLength: Theme.gap)
            buttons
        }
    }
}

/// A switch in a form, with what it does below its name.
struct OptionRow: View {
    private let title: String
    private let text: String?
    private let isPending: Bool
    @Binding private var isOn: Bool

    init(_ title: String, _ text: String? = nil, isPending: Bool = false, isOn: Binding<Bool>) {
        self.title = title
        self.text = text
        self.isPending = isPending
        _isOn = isOn
    }

    var body: some View {
        HStack(alignment: .firstTextBaseline, spacing: Theme.gap) {
            // A form can put a label of its own under the switch, so the text stands beside it. VoiceOver reads it with the switch.
            label.fixedSize(horizontal: false, vertical: true).accessibilityHidden(true)
            Spacer(minLength: Theme.gap)
            LateProgress(isActive: isPending)
            Toggle(isOn: $isOn) { label }.toggleStyle(.switch).controlSize(.small).hidesLabel(isOn: $isOn)
        }
    }

    private var label: some View {
        VStack(alignment: .leading, spacing: 2) {
            Text(title)
            if let text { Text(text).font(.detail).foregroundStyle(.detail) }
        }
    }
}
