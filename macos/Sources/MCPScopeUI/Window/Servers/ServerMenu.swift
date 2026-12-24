import MCPScopeCore
import SwiftUI

/// The rest of what a person can do with a server: the More menu of the inspector and the context menu of a row.
struct ServerMenuItems: View {
    @Environment(AppStore.self) private var store
    let server: CatalogServerRow

    var body: some View {
        let can = store.controls(of: server)
        if can.canTest {
            Obstacle(can.testObstacle) {
                RepoChoice(title: "Test", repos: can.testRepos) { repo in
                    showResult()
                    store.testConnection(of: server.name, in: repo)
                }
                RepoChoice(title: "Test the Pause", asks: true, repos: can.testRepos) { repo in
                    showResult()
                    store.askToTestPause(of: server.name, in: repo)
                }
            }
        }
        if can.canClearCache {
            Obstacle(can.testObstacle == can.serviceObstacle ? nil : can.serviceObstacle) {
                Button("Clear Cache") { store.clearCache(of: server.name) }
            }
            .disabled(can.serviceObstacle != nil)
        }
        Divider()
        if can.canPause { CopyCommandButton(store.command(for: .server(server.name))) }
        if can.canWithdrawPermission {
            Button("Withdraw the Permission to Run It") { store.disallowCommand(of: server.name) }
        }
        if !can.permissionRepos.isEmpty {
            Menu("Allow to Run Live In") {
                ForEach(can.permissionRepos, id: \.self) { repo in
                    Button("\(repo)…") { store.setServer(server.name, in: repo, on: true, exposure: .gateway) }
                }
            }
        }
        Divider()
        Button("Remove Server…", role: .destructive) { store.askToRemoveServer(server.name) }
    }

    /// The inspector shows the result of a test, and the context menu can belong to a row that is not selected.
    private func showResult() {
        store.route = .servers(server.name)
        store.preferences.showsInspector = true
    }
}

/// Items that cannot work now stay in the menu under a line that says why.
private struct Obstacle<Items: View>: View {
    let reason: String?
    @ViewBuilder let items: Items

    init(_ reason: String?, @ViewBuilder items: () -> Items) {
        self.reason = reason
        self.items = items()
    }

    var body: some View {
        if let reason {
            Section(reason) { items }.disabled(true)
        } else {
            items
        }
    }
}

/// One item when only one repository is possible, and else a menu to choose one.
struct RepoChoice: View {
    let title: String
    /// The action opens a question.
    var asks = false
    let repos: [String]
    let action: (String) -> Void

    var body: some View {
        if repos.count > 1 {
            Menu("\(title) In") {
                ForEach(repos, id: \.self) { repo in
                    Button(repo + dots) { action(repo) }
                }
            }
        } else {
            Button(title + dots) { if let repo = repos.first { action(repo) } }
        }
    }

    private var dots: String { asks ? "…" : "" }
}
