import MCPScopeCore
import SwiftUI

/// Answers "is everything fine?", then five scannable status cards, then what the agents did last.
struct OverviewView: View {
    @Environment(AppStore.self) private var store

    var body: some View {
        ScrollView {
            VStack(alignment: .leading, spacing: Theme.sectionSpacing) {
                AnswerBlock(answer: store.overviewAnswer, style: .hero)
                if store.isFirstStart {
                    OverviewFirstSteps()
                } else if !store.repos.isEmpty || store.servers.contains(where: \.isGlobal) {
                    FactStrip()
                    LastRequests(log: store.activity)
                }
            }
            .padding(Theme.overviewEdge)
            .overviewWidth()
        }
        .background(.appCanvas)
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
