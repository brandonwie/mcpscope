import MCPScopeCore
import SwiftUI

/// Says why the list is empty. Some servers can never appear in it.
struct NoRequests: View {
    @Environment(AppStore.self) private var store
    let server: String?
    let search: String
    let onlyProblems: Bool

    var body: some View {
        let events = store.activity.events
        if events.isEmpty {
            if let problem = store.serviceProblem {
                ServiceProblem(problem: problem)
            } else if let error {
                EmptyPage("Could Not Read the Requests", symbol: "exclamationmark.triangle", text: error) {
                    Button("Try Again") {
                        store.refresh()
                        store.loadActivity()
                    }
                }
            } else if !store.activity.hasLoaded || store.overall == .starting {
                ProgressView()
            } else {
                nothing("No Requests Yet", "The requests of your agents appear here as soon as they use a server. " + Self.unseen)
            }
        } else if let server, store.requests(events, to: server).isEmpty {
            nothing("No Requests to \(server)", store.server(server).map(store.whyNoRequests) ?? "None of the last requests went to it.")
        } else if !search.isEmpty {
            EmptyPage(search: search)
        } else {
            EmptyPage("No Problems", symbol: "checkmark.circle", text: "Every request\(server.map { " to \($0)" } ?? "") in the list got its answer.")
        }
    }

    private static let unseen = "Local servers that an agent starts itself do not appear here."

    /// Without any state the reason for that explains the missing requests too.
    private var error: String? { store.activity.error ?? (store.snapshot == nil ? store.loadError : nil) }

    private func nothing(_ title: String, _ reason: String) -> some View {
        EmptyPage(title, symbol: "list.bullet.rectangle", text: reason)
    }
}
