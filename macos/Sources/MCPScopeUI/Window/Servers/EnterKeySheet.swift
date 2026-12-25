import MCPScopeCore
import SwiftUI

/// Asks for the key that a server gets in a header. MCPScope can never show the key again.
public struct EnterKeySheet: View {
    @Environment(AppStore.self) private var store
    private let server: String

    public init(server: String) { self.server = server }

    public var body: some View {
        let row = store.server(server)
        KeyForm(server: server, question: KeyQuestion(for: server, row), entries: KeyEntries(headers: row?.keyHeaders ?? []))
    }
}

private struct KeyForm: View {
    @Environment(AppStore.self) private var store
    let server: String
    // Both are as they were when the form came. The first saved key changes what the store says.
    @State var question: KeyQuestion
    @State var entries: KeyEntries
    @FocusState private var isAtKey: Bool

    var body: some View {
        let hasSeveral = entries.headers.count > 1
        FormSheet(title: question.title, explanation: question.explanation, button: question.button,
                  item: .server(server), missing: store.keyObstacle ?? entries.missing, submit: save) {
            Section {
                if hasSeveral {
                    ForEach(entries.headers, id: \.self) { header in
                        SecureField(header, text: $entries[header], prompt: entries.saved.contains(header) ? Text("Saved") : nil)
                    }
                } else {
                    if let header = entries.headers.first {
                        LabeledContent("Header", value: header)
                    } else {
                        TextField("Header", text: $entries.newHeader)
                    }
                    SecureField("Key", text: $entries[entries.fields[0]]).focused($isAtKey)
                }
            } footer: {
                if let hint = entries.hint {
                    Text(hint)
                } else if hasSeveral {
                    Text("Leave a field empty to keep the key that is saved for it.")
                }
            }
        }
        // The name of the header is there already. In that field, everybody could read a key that the user pastes.
        .onAppear { isAtKey = true }
    }

    private func save() async -> Bool {
        for entry in entries.entered where !Task.isCancelled {
            guard await store.storeKey(entry.key, header: entry.header, for: server, replacesSignIn: question.replacesSignIn).value else { return false }
            entries.markSaved(entry)
        }
        // The user can have typed another key meanwhile. The form stays open with it.
        return entries.entered.isEmpty
    }
}
