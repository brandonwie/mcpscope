import MCPScopeCore
import SwiftUI

/// Asks for the key of a server that wants one in a header. MCPScope can never show the key again.
public struct EnterKeySheet: View {
    @Environment(AppStore.self) private var store
    private let server: String
    @State private var header = "Authorization"
    @State private var key = ""

    public init(server: String) { self.server = server }

    public var body: some View {
        FormSheet(title: title, explanation: "MCPScope keeps the key encrypted on this Mac and sends it to \(server). Your agents never see it.",
                  button: "Save Key", item: .server(server), missing: missing, submit: save) {
            Section {
                switch headers.count {
                case 0: TextField("Header", text: $header)
                case 1: LabeledContent("Header", value: headers[0])
                default:
                    Picker("Header", selection: $header) { ForEach(headers, id: \.self) { Text($0) } }
                }
                SecureField("Key", text: $key)
            } footer: {
                if let hint = KeyHint.text(header: header, key: key) { Text(hint) }
            }
        }
        .onAppear { header = headers.first ?? header }
    }

    private var headers: [String] { store.server(server)?.keyHeaders ?? [] }

    private var title: String {
        store.server(server)?.signIn == .secretStored ? "Replace the key for \(server)" : "Enter the key for \(server)"
    }

    private var missing: String? {
        if header.trimmingCharacters(in: .whitespaces).isEmpty { return "Enter the name of the header." }
        return key.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty ? "Enter the key." : nil
    }

    private func save() async -> Bool {
        let secret = key.trimmingCharacters(in: .whitespacesAndNewlines)
        key = ""
        return await store.storeKey(secret, header: header.trimmingCharacters(in: .whitespaces), for: server).value
    }
}
