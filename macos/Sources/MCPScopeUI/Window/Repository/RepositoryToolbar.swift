import MCPScopeCore
import SwiftUI

struct RepositoryToolbar: ToolbarContent {
    let store: AppStore
    let repo: RepoRow

    var body: some ToolbarContent {
        ToolbarItemGroup(placement: .primaryAction) {
            if !repo.isReadOnly, !repo.isMissing { TestConnectionsButton(store: store, repo: repo, isInToolbar: true) }
            Menu {
                RepositoryFolderItems(store: store, repo: repo)
                if !repo.isReadOnly, !repo.isMissing {
                    Button("Rewrite Config Files") { store.rewriteConfigFiles(of: repo.slug) }
                        .disabled(store.isPending(.global(.configFiles)) || !store.canUseSettings)
                    // The menu of a row has this too, but the keyboard does not reach that one.
                    let removable = repo.servers.filter { store.server($0.name)?.defaultEnabled != true }
                    Menu("Remove a Server") {
                        ForEach(removable) { server in
                            Button(server.name) { store.takeOff(server.name, from: repo.slug) }
                        }
                    }
                    .disabled(removable.isEmpty)
                }
                Divider()
                Group {
                    Button("Disconnect…") { store.askToDisconnect(repo.slug, removingFiles: false) }
                    if !repo.isReadOnly, !repo.isMissing {
                        Button("Disconnect and Remove Entries…") { store.askToDisconnect(repo.slug, removingFiles: true) }
                    }
                }
                // It works only once, and the error of the second time would take the place of Undo.
                .disabled(store.isPending(.repo(repo.slug)))
            } label: {
                MoreLabel()
            }
            // VoiceOver on macOS 27 does not find a toolbar menu without an arrow in the standard style.
            .menuStyle(.button).buttonStyle(.plain)
            .menuIndicator(.hidden)
            .accessibilityLabel("More")
            .help("More for \(repo.slug)")
        }
    }
}

/// The three dots, with the size and the colours that the standard style would give them.
private struct MoreLabel: View {
    @Environment(\.appearsActive) private var isActive

    var body: some View {
        Image(systemName: symbol)
            .foregroundStyle(isActive ? .primary : .tertiary)
            .frame(width: 36, height: 36)
            .contentShape(Rectangle())
    }

    /// The toolbar of macOS 26 draws a circle around each button.
    private var symbol: String {
        if #available(macOS 26, *) { return "ellipsis" }
        return "ellipsis.circle"
    }
}

/// Tests every server of the repository that can be tested now.
struct TestConnectionsButton: View {
    let store: AppStore
    let repo: RepoRow
    /// With a symbol, like the other buttons with words in a toolbar. In a menu no item has one.
    var isInToolbar = false

    var body: some View {
        let isBusy = store.isTesting(repo), reason = isBusy ? "The test runs." : store.whyNothingToTest(in: repo)
        Group {
            if isInToolbar {
                ProgressButton(title: "Test Connections", symbol: "network", isBusy: isBusy, action: test).labelStyle(.titleAndIcon)
            } else {
                Button("Test Connections", action: test)
            }
        }
        .disabled(reason != nil)
        .help(reason ?? "Ask each server that is on for its tools, the way an agent does")
    }

    private func test() {
        store.route = .repos(repo.slug)
        store.testConnections(in: repo.slug)
    }
}

/// What the toolbar and the sidebar offer for the folder.
struct RepositoryFolderItems: View {
    let store: AppStore
    let repo: RepoRow

    var body: some View {
        if repo.isMissing {
            Button("Copy Path") { Clipboard.copy(repo.fullPath) }
        } else {
            FolderMenuItems(path: repo.fullPath)
        }
        CopyCommandButton(store.command(for: .repo(repo.slug)))
    }
}
