import MCPScopeCore
import SwiftUI

struct HealthView: View {
    @Environment(AppStore.self) private var store

    var body: some View {
        ContentUnavailableView("Health", systemImage: "hammer")
            .navigationTitle("Health")
    }
}
