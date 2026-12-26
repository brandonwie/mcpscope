import MCPScopeCore
import SwiftUI

/// Asks for the key that a server gets in a header. MCPScope can never show the key again.
public struct EnterKeySheet: View {
    @Environment(AppStore.self) private var store
    private let server: String

    public init(server: String) { self.server = server }

    public var body: some View {
        let row = store.server(server)
        KeyForm(server: server, seen: store.seen(.server(server)), question: KeyQuestion(for: server, row),
                entries: KeyEntries(headers: row?.keyHeaders ?? []))
    }
}

private struct KeyForm: View {
    @Environment(AppStore.self) private var store
    let server: String
    // All three are as they were when the form came. The first saved key changes what the store says, and so can another program.
    @State var seen: Seen
    @State var question: KeyQuestion
    @State var entries: KeyEntries
    @State private var news = 0
    @FocusState private var focusedField: String?

    var body: some View {
        let hasSeveral = entries.headers.count > 1
        FormSheet(title: question.title, explanation: question.explanation, button: question.button,
                  item: .server(server), news: news, missing: store.keyObstacle ?? entries.missing,
                  fieldLimit: hasSeveral ? 300 : nil, submit: save) {
            Section {
                // A key is only for this address.
                if let address = seen.address {
                    LabeledContent("Address") {
                        Text(address.shortAddress).foregroundStyle(.detail).lineLimit(1).truncationMode(.middle).help(address)
                    }
                }
                if hasSeveral {
                    ForEach(entries.headers, id: \.self) { header in
                        SecureField(header, text: $entries[header], prompt: Text(entries.prompt(for: header)))
                            .focused($focusedField, equals: header)
                    }
                } else {
                    if let header = entries.headers.first {
                        LabeledContent("Header") { Text(header).foregroundStyle(.detail) }
                    } else {
                        TextField("Header", text: $entries.newHeader)
                    }
                    SecureField("Key", text: $entries[entries.fields[0]], prompt: Text(entries.prompt(for: entries.fields[0])))
                        .focused($focusedField, equals: entries.fields[0])
                }
            } footer: {
                if let hint = entries.hint {
                    Text(hint).detailText()
                } else if hasSeveral {
                    Text("Leave a field empty to keep the key that is saved for it.").detailText()
                }
            }
        }
        // The name of the header is there already. In that field, everybody could read a key that the user pastes.
        .onAppear { focusedField = entries.initialFocus }
    }

    private func save() async -> Bool {
        for entry in entries.entered where !Task.isCancelled {
            guard await store.storeKey(entry.key, header: entry.header, for: server, replacesSignIn: question.replacesSignIn, seen: seen,
                                       update: showNewState).value else { return false }
            entries.markSaved(entry)
            // The first key can take the place of a sign-in.
            seen.account = store.seen(.server(server)).account
        }
        // The user can have typed another key meanwhile. The form stays open with it.
        return entries.entered.isEmpty
    }

    /// What the user has typed stays when the server still wants the same headers.
    private func showNewState() {
        let row = store.server(server), headers = row?.keyHeaders ?? []
        (seen, question) = (store.seen(.server(server)), KeyQuestion(for: server, row))
        if headers != entries.headers {
            entries = KeyEntries(headers: headers)
            focusedField = entries.initialFocus
        }
        news += 1
    }
}
