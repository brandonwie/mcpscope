import AppKit
import SwiftUI

/// The desktop window: the grouped navigation rail at the left, one page at the right.
public struct MainWindowView: View {
    private let store: AppStore

    public init(store: AppStore) { self.store = store }

    public var body: some View {
        NavigationSplitView {
            Sidebar()
                .navigationSplitViewColumnWidth(min: 216, ideal: 244, max: 320)
        } detail: {
            page
        }
        .tint(Theme.brand)
        .showsQuestions(of: store)
        .environment(store)
        // Somebody may have moved a folder in the Finder, repaired a config file, or turned a server off in T3 Code. No event of
        // the service says so.
        .onReceive(NotificationCenter.default.publisher(for: NSApplication.didBecomeActiveNotification)) { _ in
            store.reload(includingSetup: true)
            if !store.configFiles.isLoading { store.loadConfigFiles() }
        }
    }

    @ViewBuilder
    private var page: some View {
        switch store.route {
        case .overview, .settings: OverviewView().showsNotices(of: store)
        case let .global(selected): GlobalView(highlighted: selected).showsNotices(of: store)
        // This page shows the notices beside its inspector, so that they cover no button there.
        case .servers: ServersView()
        case .activity: ActivityView().showsNotices(of: store)
        case let .repos(slug): RepositoryView(slug: slug).showsNotices(of: store)
        case .connect: ConnectView().showsNotices(of: store)
        case .health: HealthView().showsNotices(of: store)
        // This page has an inspector too.
        case .backups: BackupsView()
        }
    }
}
