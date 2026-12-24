import MCPScopeCore
import SwiftUI

/// Everything about one server, in the order of the questions that people have: does it work, who uses it, what
/// happened, with which account, and where is it?
struct ServerInspector: View {
    @Environment(AppStore.self) private var store
    let name: String?

    var body: some View {
        if let server = name.flatMap(store.server) {
            ServerDetails(server: server).id(server.name)
        } else if store.snapshot == nil {
            // The first answer of the service is on its way, and the selected server is in it.
            Color.clear
        } else {
            ContentUnavailableView("No Server Selected", systemImage: "server.rack",
                                   description: Text("Select a server to see if it works, who uses it and where it is."))
        }
    }
}

private struct ServerDetails: View {
    let server: CatalogServerRow

    var body: some View {
        ScrollView {
            VStack(alignment: .leading, spacing: 14) {
                Text(server.name)
                    .font(.pageHeadline)
                    .textSelection(.enabled)
                    .fixedSize(horizontal: false, vertical: true)
                    .accessibilityAddTraits(.isHeader)
                ServerAnswer(server: server)
                if server.signIn != .byAgent {
                    Divider()
                    ServerRepositories(server: server)
                    Divider()
                    ServerRequests(server: server)
                }
                if server.isRemote, server.isDaemonProxied {
                    Divider()
                    ServerAccount(server: server)
                }
                Divider()
                ServerConnection(server: server)
            }
            .padding(16)
            .frame(maxWidth: .infinity, alignment: .leading)
        }
        .safeAreaInset(edge: .bottom, spacing: 0) { ServerActions(server: server) }
    }
}

/// The two controls that are always in reach, at the foot of the inspector.
private struct ServerActions: View {
    @Environment(AppStore.self) private var store
    let server: CatalogServerRow

    var body: some View {
        let can = store.controls(of: server)
        VStack(spacing: 0) {
            Divider()
            HStack {
                if can.canPause {
                    Button(server.isPaused ? "Resume" : "Pause Everywhere") { store.setPaused(!server.isPaused, server: server.name) }
                        .disabled(can.serviceObstacle != nil)
                        .help(can.serviceObstacle ?? (server.isPaused
                            ? "Agents can use \(server.name) again" : "Stops \(server.name) in every repository at once"))
                    LateProgress(isActive: store.isPending(.server(server.name)))
                }
                Spacer()
                Menu("More") { ServerMenuItems(server: server) }.fixedSize()
            }
            .padding(.horizontal, 16)
            .padding(.vertical, 12)
        }
        .background(.bar)
    }
}
