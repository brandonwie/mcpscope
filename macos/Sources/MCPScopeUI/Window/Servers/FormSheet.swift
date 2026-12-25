import AppKit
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
    /// How often another program has changed what the form is about. The next press can still be meant for the old state: the second
    /// half of a double click, or a Return key that is held down. So the button rests for a moment, and Return never presses it again.
    var news = 0
    /// What the user still has to enter, or why the change cannot work now.
    let missing: String?
    let submit: @MainActor () async -> Bool
    @ViewBuilder let fields: Fields

    /// The last press of the button. An older error about the same server is not about this form.
    @State private var attempt: (item: PendingItem, date: Date)?
    @State private var isRunning = false
    /// The change goes on when the user closes the form. Its end must not close the next form then.
    @State private var submission: Task<Void, Never>?
    /// The news that the user has had a moment to see.
    @State private var seenNews = 0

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
                    GlyphView(glyph: .problem, size: 13)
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
                    .keyboardShortcut(news == 0 ? .defaultAction : nil)
                    .disabled(missing != nil || isBusy || news != seenNews)
            }
            .padding([.horizontal, .bottom], 20)
        }
        .frame(width: 480)
        .task(id: news) {
            // The user decides how far apart the two halves of a double click can be.
            try? await Task.sleep(for: .seconds(max(1, NSEvent.doubleClickInterval)))
            if !Task.isCancelled { seenNews = news }
        }
        // VoiceOver is at the button or in a field, and does not say that a text has come above it.
        .onChange(of: failure?.id) {
            guard let failure else { return }
            let text: String = [failure.text, failure.detail].compactMap { $0 }.joined(separator: " ")
            var speech = AttributedString(text)
            speech.accessibilitySpeechAnnouncementPriority = .high
            AccessibilityNotification.Announcement(speech).post()
        }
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
