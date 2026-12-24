import SwiftUI

/// The desktop window: the places at the left, one page at the right.
public struct MainWindowView: View {
    private let store: AppStore

    public init(store: AppStore) { self.store = store }

    public var body: some View {
        NavigationSplitView {
            Sidebar().navigationSplitViewColumnWidth(min: 200, ideal: 230, max: 320)
        } detail: {
            page.showsNotices(of: store)
        }
        .showsQuestions(of: store)
        .environment(store)
    }

    @ViewBuilder
    private var page: some View {
        switch store.route {
        case .overview, .settings: OverviewView()
        case .servers: ServersView()
        case .activity: ActivityView()
        case let .repos(slug): RepositoryView(slug: slug)
        case .connect: ConnectView()
        case .health: HealthView()
        case .backups: BackupsView()
        }
    }
}
