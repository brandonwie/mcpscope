import MCPScopeCore
import SwiftUI

/// The catalog: every server that MCPScope knows, who uses it, and everything about the selected one.
struct ServersView: View {
    @Environment(AppStore.self) private var store
    @State private var query = ServerQuery()
    @State private var listing = ServerListing()
    @State private var isAdding = false

    var body: some View {
        let rows = listing.rows(of: store.serverRows, for: query)
        ServersTable(rows: rows, order: $query.order, selection: selection)
            .overlay {
                if rows.isEmpty { NoServers(query: $query, isAdding: $isAdding) }
            }
            .showsNotices(of: store)
            .searchable(text: $query.search, placement: .toolbar, prompt: "Search Servers")
            .toolbar { tools }
            .inspector(isPresented: showsInspector) {
                ServerInspector(name: selection.wrappedValue)
                    .inspectorColumnWidth(min: 280, ideal: 300, max: 420)
                    .toolbar { details }
            }
            .navigationTitle("Servers")
            .navigationSubtitle(subtitle(for: rows))
            .sheet(isPresented: $isAdding) { AddServerSheet() }
            .sheet(item: keyRequest) { EnterKeySheet(server: $0.id) }
            .onChange(of: selection.wrappedValue) { _, name in
                // The form or another surface has opened a server that the filter hides.
                guard let name, !rows.contains(where: { $0.name == name }) else { return }
                (query.filter, query.search) = (.all, "")
            }
    }

    private var selection: Binding<String?> {
        Binding {
            store.route.section == .servers ? store.route.name : nil
        } set: { name in
            // A table that goes away can report an empty selection. The user is somewhere else by then.
            if store.route.section == .servers, store.route != .servers(name) { store.route = .servers(name) }
        }
    }

    /// Without any server there is nothing to say about one. Before the first answer nobody knows that yet.
    private var isEmpty: Bool { store.servers.isEmpty && (store.snapshot != nil || store.loadError != nil) }

    private var showsInspector: Binding<Bool> {
        Binding { store.preferences.showsInspector && !isEmpty } set: { if !isEmpty { store.preferences.showsInspector = $0 } }
    }

    private struct KeyRequest: Identifiable { let id: String }

    private var keyRequest: Binding<KeyRequest?> {
        Binding { store.keyRequest.map(KeyRequest.init) } set: { if $0 == nil { store.keyRequest = nil } }
    }

    @ToolbarContentBuilder
    private var tools: some ToolbarContent {
        ToolbarItem {
            Picker("Show", selection: $query.filter) {
                ForEach(ServerQuery.Filter.allCases) { Text($0.rawValue).tag($0) }
            }
            .pickerStyle(.menu)
            .accessibilityLabel("Show")
            .help("Choose which servers the table shows")
        }
        ToolbarItem {
            Menu("Add", systemImage: "plus") {
                Button("Add Server…") { isAdding = true }
                Button("Import from Agents…") { store.show(.connect) }
            }
            .accessibilityLabel("Add")
            .help("Add a server")
        }
    }

    @ToolbarContentBuilder
    private var details: some ToolbarContent {
        ToolbarItem {
            Button("Details", systemImage: "sidebar.trailing") { store.preferences.showsInspector.toggle() }
                .help(store.preferences.showsInspector ? "Hide the details" : "Show the details of the selected server")
                .disabled(isEmpty)
        }
    }

    private func subtitle(for rows: [ServerRow]) -> String {
        let all = store.servers.count
        guard all > 0 else { return "" }
        guard rows.count == all else { return "\(rows.count) of \(all) servers" }
        let tools = rows.compactMap(\.toolCount).reduce(0, +)
        return "\(all) \(all == 1 ? "server" : "servers")" + (tools == 0 ? "" : ", \(tools) tools")
    }
}

/// Says why the table is empty, and offers the next step.
private struct NoServers: View {
    @Environment(AppStore.self) private var store
    @Binding var query: ServerQuery
    @Binding var isAdding: Bool

    var body: some View {
        if store.snapshot == nil {
            if let error = store.loadError {
                ContentUnavailableView {
                    Label("MCPScope Cannot Read Its State", systemImage: "exclamationmark.triangle")
                } description: {
                    Text(error).textSelection(.enabled)
                } actions: {
                    Button("Try Again") { store.refresh() }
                }
            } else {
                ProgressView()
            }
        } else if let problem = store.problemHidingServers {
            ServiceProblem(problem: problem)
        } else if store.servers.isEmpty {
            ContentUnavailableView {
                Label("No Servers Yet", systemImage: "server.rack")
            } description: {
                Text("Take over the servers that your agents already use, or add one yourself. Then turn it on in a repository.")
            } actions: {
                Button("Import from Agents…") { store.show(.connect) }.buttonStyle(.borderedProminent)
                Button("Add Server…") { isAdding = true }
            }
        } else if !query.search.isEmpty {
            ContentUnavailableView.search(text: query.search)
        } else if query.filter == .needsAttention {
            ContentUnavailableView("Nothing Needs Your Attention", systemImage: "checkmark.circle", description: Text("No server that is on has a known problem."))
        } else {
            ContentUnavailableView("No Server Is in Use", systemImage: "server.rack",
                                   description: Text("Choose All, then turn a server on in one of your repositories."))
        }
    }
}
