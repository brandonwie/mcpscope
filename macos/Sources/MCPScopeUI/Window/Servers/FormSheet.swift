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
    /// What the user still has to enter, or why the change cannot work now.
    let missing: String?
    let submit: @MainActor () async -> Bool
    @ViewBuilder let fields: Fields

    /// The last press of the button. An older error about the same server is not about this form.
    @State private var attempt: (item: PendingItem, date: Date)?
    @State private var isRunning = false
    /// The change goes on when the user closes the form. Its end must not close the next form then.
    @State private var submission: Task<Void, Never>?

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
                // The form can empty its fields while it works, and then nothing is missing.
                Text(isBusy ? "" : missing ?? "").font(.detail).foregroundStyle(.detail)
                Spacer()
                LateProgress(isActive: isBusy)
                Button("Cancel", role: .cancel) { dismiss() }.keyboardShortcut(.cancelAction)
                Button(button, action: start)
                    .keyboardShortcut(.defaultAction)
                    .disabled(missing != nil || isBusy)
            }
            .padding([.horizontal, .bottom], 20)
        }
        .frame(width: 480)
        .onDisappear {
            forgetFailure()
            submission?.cancel()
        }
    }

    private var isBusy: Bool { isRunning || store.isPending(item) }

    private var failure: Notice? {
        attempt.flatMap { attempt in store.notices.last { $0.kind == .error && $0.item == attempt.item && $0.date >= attempt.date } }
    }

    private func start() {
        forgetFailure()
        (attempt, isRunning) = ((item, .now), true)
        submission = Task {
            let works = await submit()
            isRunning = false
            if works, !Task.isCancelled { dismiss() }
        }
    }

    /// The user has seen it here. The window need not show it again.
    private func forgetFailure() {
        if let failure { store.dismiss(failure) }
    }
}
