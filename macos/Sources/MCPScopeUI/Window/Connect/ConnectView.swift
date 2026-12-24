import MCPScopeCore
import SwiftUI

struct ConnectView: View {
    @Environment(AppStore.self) private var store

    var body: some View {
        ContentUnavailableView("Connect", systemImage: "hammer")
            .navigationTitle("Connect")
    }
}
