import SwiftUI

extension View {
    /// Shows `AppStore.confirmation`. Only the main window does this: the panel closes when a dialog takes
    /// the keyboard from it.
    func showsQuestions(of store: AppStore) -> some View {
        modifier(Questions(store: store))
    }
}

private struct Questions: ViewModifier {
    let store: AppStore

    func body(content: Content) -> some View {
        content
            .alert(plain?.title ?? "", isPresented: isPresented(plain), presenting: plain) { question in
                Button(question.button, role: question.isDestructive ? .destructive : nil) { store.accept(question) }
                    .keyboardShortcut(shortcut(for: question))
                Button("Cancel", role: .cancel) { store.cancelConfirmation() }
            } message: { question in
                Text(question.message)
            }
            .sheet(item: Binding(get: { withCommand }, set: { if $0 == nil { store.cancelConfirmation() } })) { question in
                CommandQuestion(question: question, store: store)
            }
            .onChange(of: store.confirmation?.id, initial: true) { _, question in store.drawnQuestion = question }
    }

    private var plain: Confirmation? { store.confirmation.flatMap { $0.command == nil ? $0 : nil } }
    private var withCommand: Confirmation? { store.confirmation.flatMap { $0.command == nil ? nil : $0 } }

    /// An alert gives Return to the first button that destroys nothing, unless the button has another shortcut.
    private func shortcut(for question: Confirmation) -> KeyboardShortcut? {
        question.hasNews && !question.isDestructive ? KeyboardShortcut(.return, modifiers: .command) : nil
    }

    private func isPresented(_ question: Confirmation?) -> Binding<Bool> {
        Binding(get: { question != nil }, set: { if !$0 { store.cancelConfirmation() } })
    }
}

/// Asks for a permission: MCPScope may run a command, or Codex may use the settings in a folder. A command is long and must
/// be readable to the last character, so this is a sheet and no alert. An alert also takes Return for a yes.
private struct CommandQuestion: View {
    let question: Confirmation
    let store: AppStore
    @Environment(\.colorSchemeContrast) private var contrast

    var body: some View {
        VStack(alignment: .leading, spacing: 16) {
            HStack(alignment: .center, spacing: 12) {
                ZStack {
                    RoundedRectangle(cornerRadius: 10, style: .continuous)
                        .fill(.brandWash)
                        .strokeBorder(contrast == .increased ? Theme.brand : Theme.brand.opacity(0.25), lineWidth: 1)
                    Image(systemName: "terminal")
                        .font(.system(size: 16, weight: .semibold))
                        .foregroundStyle(.brandInk)
                }
                .frame(width: 36, height: 36)
                .accessibilityHidden(true)

                Text(question.title)
                    .font(.pageHeadline)
                    .fixedSize(horizontal: false, vertical: true)
                    .accessibilityAddTraits(.isHeader)
            }

            Text(question.message)
                .font(.callout)
                .foregroundStyle(.detail)
                .fixedSize(horizontal: false, vertical: true)

            VStack(alignment: .leading, spacing: 0) {
                ScrollView {
                    Text(question.command ?? "")
                        .font(.system(size: 12.5, design: .monospaced))
                        .foregroundStyle(.primary)
                        .textSelection(.enabled)
                        .frame(maxWidth: .infinity, alignment: .leading)
                        .padding(12)
                }
                .frame(maxHeight: 170)
                .fixedSize(horizontal: false, vertical: true)
            }
            .background {
                RoundedRectangle(cornerRadius: Theme.controlRadius, style: .continuous)
                    .fill(.cardFill)
                    .strokeBorder(.cardBorder, lineWidth: contrast == .increased ? 1.5 : 1)
            }

            HStack(spacing: 10) {
                if let command = question.command, !command.isEmpty {
                    Button {
                        Clipboard.copy(command)
                    } label: {
                        Label("Copy Command", systemImage: "doc.on.doc")
                    }
                    .buttonStyle(.bordered)
                }
                Spacer()
                Button("Cancel", role: .cancel) { store.cancelConfirmation() }
                    .keyboardShortcut(.cancelAction)
                    .controlSize(.large)
                Button(question.button) { store.accept(question) }
                    .buttonStyle(.borderedProminent)
                    .controlSize(.large)
            }
        }
        .padding(22)
        .frame(minWidth: 460, idealWidth: 500)
        .tint(Theme.brand)
    }
}
