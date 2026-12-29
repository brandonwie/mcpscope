import SwiftUI

extension Notice {
    /// What failed and why, in one text.
    var sentence: String { [text, detail].compactMap { $0 }.joined(separator: " ") }
}

/// Why something did not work, in at most two lines, with a way to the place where it can be repaired. It uses
/// the gutter of the panel for its symbol.
struct FailureText: View {
    @Environment(AppStore.self) private var store
    let notice: Notice
    let text: String

    var body: some View {
        HStack(alignment: .center, spacing: Theme.gap) {
            GlyphView(glyph: .problem, size: 14).frame(width: Theme.gutter).accessibilityHidden(true)
            Text(text)
                .font(.detail)
                .foregroundStyle(.detail)
                .lineLimit(2)
                .fixedSize(horizontal: false, vertical: true)
                .help(notice.sentence)
                .accessibilityLabel(notice.sentence)
            Spacer(minLength: 4)
            Button("Details") { store.leavePanel(for: store.place(of: notice)) }
                .buttonStyle(.bordered)
                .controlSize(.small)
                .fixedSize()
            CloseButton { store.dismiss(notice) }
        }
        .padding(.vertical, 2)
    }
}
