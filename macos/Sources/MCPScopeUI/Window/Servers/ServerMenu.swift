import MCPScopeCore
import SwiftUI

/// The rest of what a person can do with a server: the More menu of the inspector and the context menu of a row.
struct ServerMenuItems: View {
    @Environment(AppStore.self) private var store
    let server: CatalogServerRow
    /// The inspector has buttons for the most important actions. It can be hidden, so the context menu has them too.
    var hasMainActions = false

    var body: some View {
        let can = store.controls(of: server), canSignIn = store.canSignIn(to: server.name)
        let globalTarget = server.isGlobal ? server.name : server.coveredByGlobal
        let hasMain = hasMainActions && (canSignIn || can.key == .enter || can.canPause)
        let hasMore = can.canPause || can.key == .insteadOfSignIn || can.canWithdrawPermission || !can.permissionRepos.isEmpty
        // A line stands only between two groups. The system draws every line, also one at the top and two in a row, and a
        // `Section` brings its own two lines.
        if let globalTarget {
            Button("Manage in Global") { store.show(.global(globalTarget)) }
            if hasMain || can.canClearCache || hasMore { Divider() }
        } else if server.globalBlockReason == nil {
            Button("Open in Global…") { store.show(.global(server.name)) }
            Divider()
        }
        if hasMain { mainActions(can, canSignIn: canSignIn) }
        if hasMain, can.canClearCache { Divider() }
        if can.canTest { tests(can) }
        if can.canClearCache {
            Button("Clear Cache") { store.clearCache(of: server.name) }.disabled(can.serviceObstacle != nil)
        }
        if hasMain || can.canClearCache, hasMore { Divider() }
        if hasMore { more(can) }
        if hasMain || can.canClearCache || hasMore { Divider() }
        Button("Remove Server…", role: .destructive) { store.askToRemoveServer(server.name) }
            .disabled(store.isPending(.server(server.name)) || server.isGlobal)
            .help(server.isGlobal ? "Turn off Global before removing this server" : "Remove this server")
    }

    @ViewBuilder
    private func mainActions(_ can: ServerControls, canSignIn: Bool) -> some View {
        if canSignIn {
            Button(store.isSigningIn(to: server.name) ? "Open the Sign-In Again" : "Sign In") { store.signIn(to: server.name) }
                .disabled(can.serviceObstacle != nil || can.keyObstacle != nil)
        }
        if can.key == .enter { Button("Enter Key…") { store.keyRequest = server.name }.disabled(can.keyObstacle != nil) }
        if can.canPause {
            Button(server.pauseButton) { store.setPaused(!server.isPaused, server: server.name) }
                .disabled(can.serviceObstacle != nil)
        }
    }

    @ViewBuilder
    private func tests(_ can: ServerControls) -> some View {
        // Items that cannot work now stay in the menu under a line that says why.
        if let obstacle = can.testObstacle { Text(obstacle) }
        Group {
            RepoChoice(title: "Test", repos: can.testRepos) { repo in
                showResult()
                store.testConnection(of: server.name, in: repo)
            }
            RepoChoice(title: "Test the Pause", asks: true, repos: can.testRepos) { repo in
                showResult()
                store.askToTestPause(of: server.name, in: repo)
            }
        }
        .disabled(can.testObstacle != nil)
    }

    @ViewBuilder
    private func more(_ can: ServerControls) -> some View {
        if can.canPause { CopyCommandButton(store.command(for: .server(server.name))) }
        if can.key == .insteadOfSignIn { Button("Use a Key…") { store.keyRequest = server.name }.disabled(can.keyObstacle != nil) }
        if can.canWithdrawPermission { Button("Withdraw the Permission to Run It") { store.disallowCommand(of: server.name) } }
        if !can.permissionRepos.isEmpty {
            Menu("Allow to Run Live In") {
                ForEach(can.permissionRepos, id: \.self) { repo in
                    Button("\(repo)…") { store.setServer(server.name, in: repo, on: true, exposure: .gateway) }
                }
            }
        }
    }

    /// The inspector shows the result of a test, and the context menu can belong to a row that is not selected.
    private func showResult() {
        store.route = .servers(server.name)
        store.preferences.showsInspector = true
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
