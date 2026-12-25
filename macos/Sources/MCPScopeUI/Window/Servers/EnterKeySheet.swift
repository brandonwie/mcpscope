import MCPScopeCore
import SwiftUI

/// Asks for the key of a server that wants one in a header. MCPScope can never show the key again.
public struct EnterKeySheet: View {
    @Environment(AppStore.self) private var store
    private let server: String

    public init(server: String) { self.server = server }

    public var body: some View {
        let row = store.server(server)
        KeyForm(server: server, isReplacing: row?.signIn == .secretStored, entries: KeyEntries(headers: row?.keyHeaders ?? []))
    }
}

private struct KeyForm: View {
    @Environment(AppStore.self) private var store
    let server: String
    // Both are as they were when the form came. The first saved key changes what the store says.
    @State var isReplacing: Bool
    @State var entries: KeyEntries

    var body: some View {
        let hasSeveral = entries.headers.count > 1
        FormSheet(title: "\(isReplacing ? "Replace" : "Enter") the \(hasSeveral ? "keys" : "key") for \(server)",
                  explanation: "MCPScope keeps \(hasSeveral ? "each key" : "the key") encrypted on this Mac and sends it to \(server). Your agents never see it.",
                  button: hasSeveral ? "Save" : "Save Key", item: .server(server), missing: entries.missing, submit: save) {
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
                    SecureField("Key", text: $entries[entries.fields[0]])
                }
            } footer: {
                if let hint = entries.hint {
                    Text(hint)
                } else if hasSeveral {
                    Text("Leave a field empty to keep the key that is saved for it.")
                }
            }
        }
    }

    private func save() async -> Bool {
        while let next = entries.takeNext() {
            guard await store.storeKey(next.key, header: next.header, for: server).value else { return false }
            entries.markSaved(next.header)
        }
        return true
    }
}
