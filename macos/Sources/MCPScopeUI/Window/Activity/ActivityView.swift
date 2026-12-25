import MCPScopeCore
import SwiftUI

/// The requests that agents send through MCPScope, live.
struct ActivityView: View {
    @Environment(AppStore.self) private var store
    @State private var search = ""
    @State private var onlyProblems = false

    var body: some View {
        // The list is a view of its own, because a busy feed must not redraw the toolbar.
        RequestList(server: server, search: search, onlyProblems: onlyProblems)
            .searchable(text: $search, tokens: servers, placement: .toolbar, prompt: "Search Requests") { Text($0.id) }
            .toolbar {
                ToolbarItem {
                    Picker("Show", selection: $onlyProblems) {
                        Text("All").tag(false)
                        Text("Problems").tag(true)
                    }
                    .pickerStyle(.segmented)
                    .help("Choose which requests the table shows")
                }
            }
            .navigationTitle(Route.Section.activity.title)
    }

    private var server: String? {
        store.route.section == .activity ? store.route.name : nil
    }

    private struct Server: Identifiable { let id: String }

    /// The place `activity/linear` shows only the requests to linear. The search field shows that, and there the
    /// user can take it away.
    private var servers: Binding<[Server]> {
        Binding {
            server.map { [Server(id: $0)] } ?? []
        } set: { servers in
            if store.route.section == .activity { store.route = .activity(servers.first?.id) }
        }
    }
}
