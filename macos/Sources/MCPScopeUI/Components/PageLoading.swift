import SwiftUI

extension Loadable {
    /// False until the first load has a result or an error. Before that nobody knows if there is nothing.
    var hasEnded: Bool { value != nil || error != nil }
}

extension View {
    /// Loads the results of a page when it appears, when the user asks for a refresh, and shortly after something
    /// in MCPScope has changed. The page keeps showing the old results meanwhile.
    func loadsResults(_ load: @escaping @MainActor () -> Void) -> some View {
        modifier(ResultLoading(load: load))
    }
}

private struct ResultLoading: ViewModifier {
    @Environment(AppStore.self) private var store
    let load: @MainActor () -> Void
    @State private var changes = 0

    func body(content: Content) -> some View {
        content
            .task { load() }
            .onChange(of: store.isPending(.global(.refresh))) { _, isRefreshing in
                if isRefreshing { load() }
            }
            .onChange(of: store.snapshot?.revision) { changes += 1 }
            .task(id: changes) {
                // One change of the user is often several for the service.
                guard changes > 0, (try? await Task.sleep(for: .seconds(1))) != nil else { return }
                load()
            }
    }
}

/// Reads the state and the results of the page again, like Refresh in the menu.
struct ReloadButton: View {
    @Environment(AppStore.self) private var store
    var title = "Refresh"
    /// The page loads its results. Loads that the user did not ask for show nothing.
    let isLoading: Bool
    @State private var wasAsked = false
    @State private var isLate = false

    var body: some View {
        Button {
            wasAsked = true
            store.refresh()
        } label: {
            Label {
                Text(title)
            } icon: {
                if isLate { ProgressView().controlSize(.small) } else { Image(systemName: "arrow.clockwise") }
            }
        }
        .help(title)
        .task(id: isBusy) {
            isLate = false
            guard isBusy else { return wasAsked = false }
            try? await Task.sleep(for: .milliseconds(600))
            isLate = !Task.isCancelled
        }
    }

    private var isBusy: Bool { store.isPending(.global(.refresh)) || wasAsked && isLoading }
}
