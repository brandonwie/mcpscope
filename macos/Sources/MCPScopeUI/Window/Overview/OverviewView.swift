import MCPScopeCore
import SwiftUI

/// Service-wide controls belong here. Repository switches stay on their own pages.
struct OverviewView: View {
    @Environment(AppStore.self) private var store

    var body: some View {
        ScrollView {
            VStack(spacing: 0) {
                AnswerBlock(answer: store.overviewAnswer).padding(Theme.pageEdge).overviewWidth()
                if store.isFirstStart {
                    Divider()
                    OverviewFirstSteps().overviewWidth()
                }
                if store.servers.contains(where: { $0.defaultEnabled != nil }) {
                    Divider()
                    MacDefaults().padding(Theme.pageEdge).overviewWidth()
                }
                if !store.repos.isEmpty {
                    Divider()
                    FactStrip().overviewWidth()
                    Divider()
                    LastRequests(log: store.activity).padding(Theme.pageEdge).overviewWidth()
                }
            }
        }
        .navigationTitle(Route.Section.overview.title)
        .toolbar { ReloadButton(isLoading: store.configFiles.isLoading || store.backups.isLoading) }
        .loadsResults {
            store.loadConfigFiles()
            store.loadBackups()
            // The requests arrive by themselves, except after an error.
            if store.activity.error != nil { store.loadActivity() }
        }
    }
}

extension View {
    /// Keeps the names and the numbers of a row together in a very wide window.
    fileprivate func overviewWidth() -> some View {
        frame(maxWidth: 1080, alignment: .leading).frame(maxWidth: .infinity, alignment: .leading)
    }
}
