import MCPScopeCore
import SwiftUI

/// Adds a server to the catalog by hand.
public struct AddServerSheet: View {
    @Environment(AppStore.self) private var store
    @State private var draft: ServerDraft

    public init(draft: ServerDraft = ServerDraft()) { _draft = State(initialValue: draft) }

    public var body: some View {
        FormSheet(title: "Add a server", explanation: "Choose Global or a repository to turn it on after adding it.",
                  button: "Add", item: .server(draft.server.name),
                  missing: (draft.kind == .remote && draft.usesKey ? store.keyObstacle : nil) ?? draft.problem(names: store.servers.map(\.name)),
                  holdsFields: true, submit: add) {
            Section {
                Picker("Type", selection: $draft.kind) {
                    Text("Remote").tag(ServerDraft.Kind.remote)
                    Text("Local").tag(ServerDraft.Kind.local)
                }
                .pickerStyle(.segmented)
                TextField("Name", text: $draft.name, prompt: Text("notion"))
                if draft.kind == .remote {
                    TextField("Address", text: $draft.address, prompt: Text("https://mcp.notion.com/mcp"))
                } else {
                    TextField("Command", text: $draft.command, prompt: Text("npx -y @playwright/mcp"), axis: .vertical)
                        .lineLimit(1...5)
                        .font(.body.monospaced())
                }
            } footer: {
                if draft.kind == .local {
                    Text("As you would type it in a terminal. Environment values can stand in front of it, such as LOG_LEVEL=debug.")
                        .detailText()
                }
            }
            if draft.kind == .remote {
                Section {
                    Toggle("It wants a key instead of a sign-in", isOn: $draft.usesKey)
                    if draft.usesKey {
                        TextField("Header", text: $draft.keyHeader)
                        SecureField("Key", text: $draft.key)
                    }
                } footer: {
                    if draft.usesKey, let hint = KeyHint.text(header: draft.keyHeader, key: draft.key) { Text(hint).detailText() }
                }
            }
        }
    }

    private func add() async -> Bool {
        let name = draft.server.name
        guard await store.addServer(draft).value else { return false }
        // The form leads to the new server. A user who has closed it meanwhile can be on any page.
        if !Task.isCancelled { store.route = .servers(name) }
        return true
    }
}
