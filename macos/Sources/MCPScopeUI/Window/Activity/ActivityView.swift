import MCPScopeCore
import SwiftUI

struct ActivityView: View {
    @Environment(AppStore.self) private var store

    var body: some View {
        ContentUnavailableView("Activity", systemImage: "hammer")
            .navigationTitle("Activity")
    }
}
