import MCPScopeCore
import SwiftUI

struct OverviewView: View {
    @Environment(AppStore.self) private var store

    var body: some View {
        ContentUnavailableView("Overview", systemImage: "hammer")
            .navigationTitle("Overview")
    }
}
