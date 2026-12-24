import MCPScopeCore
import SwiftUI

struct BackupsView: View {
    @Environment(AppStore.self) private var store

    var body: some View {
        ContentUnavailableView("Backups", systemImage: "hammer")
            .navigationTitle("Backups")
    }
}
