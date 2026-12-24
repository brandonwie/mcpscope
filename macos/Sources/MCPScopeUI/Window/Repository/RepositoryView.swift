import MCPScopeCore
import SwiftUI

/// The page of one connected repo. Without a slug it shows the first one.
struct RepositoryView: View {
    @Environment(AppStore.self) private var store
    let slug: String?

    var body: some View {
        ContentUnavailableView(slug ?? "Repositories", systemImage: "hammer")
            .navigationTitle(slug ?? "Repositories")
    }
}
