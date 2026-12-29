import MCPScopeCore
import SwiftUI

/// A switch for each repository, with the way that the server reaches the agents there.
struct ServerRepositories: View {
    @Environment(AppStore.self) private var store
    let server: CatalogServerRow

    var body: some View {
        PageSection("Repositories") {
            if store.repos.isEmpty {
                VStack(alignment: .leading, spacing: 8) {
                    Text(server.isGlobal ? "Available to the selected agents in every folder." : "Choose Global or connect a repository to use this server.")
                        .font(.detail).foregroundStyle(.detail)
                    if server.globalBlockReason == nil {
                        Button("Open Global") { store.show(.global(server.name)) }
                    }
                    Button("Connect Repository…") { store.chooseFolder() }
                }
            } else {
                VStack(alignment: .leading, spacing: 8) {
                    ForEach(store.repos) { repo in
                        ServerRepositoryRow(server: server, repo: repo)
                    }
                }
            }
        }
    }
}

private struct ServerRepositoryRow: View {
    @Environment(AppStore.self) private var store
    let server: CatalogServerRow
    let repo: RepoRow

    var body: some View {
        let row = repo.row(for: server)
        let globalBy = store.globalOwner(of: row, in: repo)
        VStack(alignment: .leading, spacing: 4) {
            HStack(spacing: Theme.gap) {
                VStack(alignment: .leading, spacing: 1) {
                    Text(repo.slug).lineLimit(1).truncationMode(.middle).help(repo.shortPath)
                    state(of: row, globalBy: globalBy).font(.detail).foregroundStyle(.detail)
                }
                Spacer(minLength: 0)
                if let globalBy {
                    GlobalLinkBadge(owner: globalBy, serverName: server.name, compact: true) {
                        store.show(.global(globalBy))
                    }
                } else if store.hasSwitch(row, in: repo) {
                    ServerSwitch(server: row, repo: repo, label: "\(server.name) in \(repo.slug)")
                }
            }
            if row.enabled && globalBy == nil { TestLine(server: server, repo: repo) }
            if !row.enabled, let kept = store.stillStartedNote(of: server.name, in: repo.slug) {
                Text(kept).font(.detail).foregroundStyle(.detail).fixedSize(horizontal: false, vertical: true)
            }
        }
        .contextMenu {
            if let globalBy {
                Button("Manage in Global") { store.show(.global(globalBy)) }
            }
            Button("Open \(repo.slug)") { store.route = .repos(repo.slug) }
            if globalBy == nil, store.hasSwitch(row, in: repo) {
                CopyCommandButton(store.command(for: .serverInRepo(server: server.name, repo: repo.slug)))
            }
        }
    }

    /// The second line. It is always there, so that a switch moves nothing, and it tells on from off in words: macOS
    /// draws every switch grey in a window that is not active.
    @ViewBuilder
    private func state(of row: RepoServerRow, globalBy: String?) -> some View {
        let isOn = row.enabled ? "On" : "Off"
        if let globalBy {
            if let state = store.state(of: row, in: repo), let glyph = state.glyph {
                HStack(spacing: 5) {
                    GlyphView(glyph: glyph, size: 12)
                    Text("\(state.word) · Global")
                }
            } else {
                let base = globalBy == server.name ? "On globally" : "On globally via \(globalBy)"
                Text(row.partialScope(in: repo) ?? "\(base) · \(row.savedProjectLabel)")
            }
        } else if repo.isReadOnly {
            Text("\(isOn), read only").help("Agents here use their own settings. MCPScope only reads them.")
        } else if repo.isMissing {
            Text("\(isOn), but the folder is missing").help(repo.shortPath)
        } else if row.enabled, store.hasSwitch(row, in: repo) {
            HStack(spacing: 5) {
                if repo.isCutOff(row) { GlyphView(glyph: .problem, size: 12) }
                ServerModeMenu(server: row, repo: repo, label: "Changes in \(repo.slug)",
                               title: repo.isCutOff(row) ? "Live, gateway off"
                                   : store.waitsForNewSession(server.name, in: repo.slug) ? "From the next session" : nil)
            }
        } else if let state = store.state(of: row, in: repo), let glyph = state.glyph {
            HStack(spacing: 5) {
                GlyphView(glyph: glyph, size: 12)
                Text(state.word)
            }
        } else {
            Text(row.signIn == .byAgent ? isOn : store.state(of: row, in: repo)?.word ?? isOn)
        }
    }
}
