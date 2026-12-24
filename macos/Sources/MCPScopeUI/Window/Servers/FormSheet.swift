import MCPScopeCore
import SwiftUI

/// A form that changes one server. It stays open until the change has worked, and it shows why one did not: the
/// form covers the notices of the window.
struct FormSheet<Fields: View>: View {
    @Environment(AppStore.self) private var store
    @Environment(\.dismiss) private var dismiss

    let title: String
    let explanation: String
    /// The title of the button that makes the change.
    let button: String
    /// What the change is about.
    let item: PendingItem
    /// What the user still has to enter.
    let missing: String?
    let submit: @MainActor () async -> Bool
    @ViewBuilder let fields: Fields

    var body: some View {
        VStack(alignment: .leading, spacing: 0) {
            VStack(alignment: .leading, spacing: 6) {
                Text(title).font(.headline).accessibilityAddTraits(.isHeader)
                Text(explanation).font(.detail).foregroundStyle(.detail)
            }
            .fixedSize(horizontal: false, vertical: true)
            .padding([.horizontal, .top], 20)
            // The menu with the saved passwords of macOS opens below a key field and would cover it there.
            if let failure {
                HStack(alignment: .firstTextBaseline, spacing: Theme.gap) {
                    GlyphView(glyph: .critical, size: 13)
                    VStack(alignment: .leading, spacing: 4) {
                        Text(failure.text)
                        if let detail = failure.detail { ErrorText(detail) }
                    }
                }
                .padding(.horizontal, 20)
                .padding(.top, 12)
            }
            Form { fields }
                .formStyle(.grouped)
                .scrollDisabled(true)
                .fixedSize(horizontal: false, vertical: true)
            HStack {
                Text(missing ?? "").font(.detail).foregroundStyle(.detail)
                Spacer()
                LateProgress(isActive: store.isPending(item))
                Button("Cancel", role: .cancel) { dismiss() }.keyboardShortcut(.cancelAction)
                Button(button, action: start)
                    .keyboardShortcut(.defaultAction)
                    .disabled(missing != nil || store.isPending(item))
            }
            .padding([.horizontal, .bottom], 20)
        }
        .frame(width: 480)
        .onDisappear(perform: forgetFailure)
    }

    private var failure: Notice? {
        store.notices.last { $0.kind == .error && $0.item == item }
    }

    private func start() {
        Task { if await submit() { dismiss() } }
    }

    /// The user has seen it here. The window need not show it again.
    private func forgetFailure() {
        if let failure { store.dismiss(failure) }
    }
}

/// The word that people forget in front of a key. A server that wants it says only that the key is wrong.
public enum KeyHint {
    public static func text(header: String, key: String) -> String? {
        guard header.trimmingCharacters(in: .whitespaces).lowercased() == "authorization", !key.isEmpty, !key.contains(" ") else { return nil }
        return "Most servers want the word Bearer and a space before the key in this header."
    }
}
