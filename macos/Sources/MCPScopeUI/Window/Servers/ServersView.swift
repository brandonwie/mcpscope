import MCPScopeCore
import SwiftUI

struct ServersView: View {
    @Environment(AppStore.self) private var store

    var body: some View {
        ContentUnavailableView("Servers", systemImage: "hammer")
            .navigationTitle("Servers")
    }
}
