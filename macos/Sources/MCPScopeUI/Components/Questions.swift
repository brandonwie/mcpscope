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

    var body: some View {
        VStack(alignment: .leading, spacing: 14) {
            Text(question.title).font(.headline)
            Text(question.message).fixedSize(horizontal: false, vertical: true)
            ScrollView {
                Text(question.command ?? "")
                    .font(.system(size: 12, design: .monospaced))
                    .textSelection(.enabled)
                    .frame(maxWidth: .infinity, alignment: .leading)
                    .padding(10)
            }
            .frame(maxHeight: 160)
            .fixedSize(horizontal: false, vertical: true)
            .background(.quaternary.opacity(0.5), in: RoundedRectangle(cornerRadius: 6))
            HStack {
                Spacer()
                Button("Cancel", role: .cancel) { store.cancelConfirmation() }.keyboardShortcut(.cancelAction)
                Button(question.button) { store.accept(question) }
            }
        }
        .padding(20)
        .frame(width: 460)
    }
}
