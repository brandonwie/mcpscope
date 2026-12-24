import MCPScopeCore
import SwiftUI

/// Says why the list is empty. Some servers can never appear in it.
struct NoRequests: View {
    @Environment(AppStore.self) private var store
    let server: String?
    let search: String
    let onlyProblems: Bool

    var body: some View {
        if !search.isEmpty {
            ContentUnavailableView.search(text: search)
        } else if store.activity.events.isEmpty {
            if store.snapshot != nil, store.overall == .stopped {
                ContentUnavailableView {
                    Label("The Service Is Stopped", systemImage: "exclamationmark.octagon")
                } description: {
                    Text("The requests of your agents appear here while it runs.")
                } actions: {
                    Button("Start") { store.startService() }.buttonStyle(.borderedProminent)
                }
            } else if let error {
                ContentUnavailableView {
                    Label("Could Not Read the Requests", systemImage: "exclamationmark.triangle")
                } description: {
                    Text(error)
                } actions: {
                    Button("Try Again") {
                        store.refresh()
                        store.loadActivity()
                    }
                }
            } else if store.activity.isLoading || store.overall == .starting {
                ProgressView()
            } else {
                nothing("No Requests Yet", "The requests of your agents appear here as soon as they use a server. " + Self.unseen)
            }
        } else if onlyProblems {
            ContentUnavailableView("No Problems", systemImage: "checkmark.circle", description: Text("Every request in the list got its answer."))
        } else {
            nothing("No Requests to \(server ?? "This Server")", store.server(server ?? "").map(store.whyNoRequests) ?? "")
        }
    }

    private static let unseen = "Local servers that an agent starts itself do not appear here."

    /// Without any state the reason for that explains the missing requests too.
    private var error: String? { store.activity.error ?? (store.snapshot == nil ? store.loadError : nil) }

    private func nothing(_ title: String, _ reason: String) -> some View {
        ContentUnavailableView(title, systemImage: "list.bullet.rectangle", description: Text(reason))
    }
}
