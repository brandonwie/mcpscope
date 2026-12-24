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
                    Text("Connect a repository to turn this server on.").font(.detail).foregroundStyle(.detail)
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
        VStack(alignment: .leading, spacing: 4) {
            HStack(spacing: Theme.gap) {
                VStack(alignment: .leading, spacing: 1) {
                    Text(repo.slug).lineLimit(1).truncationMode(.middle).help(repo.shortPath)
                    state(of: row).font(.detail).foregroundStyle(.detail)
                }
                Spacer(minLength: 0)
                if store.hasSwitch(row, in: repo) {
                    ServerSwitch(server: row, repo: repo, label: "\(server.name) in \(repo.slug)").controlSize(.small)
                }
            }
            if row.enabled { TestLine(server: server.name, repo: repo.slug) }
        }
        .contextMenu {
            Button("Open \(repo.slug)") { store.route = .repos(repo.slug) }
            if !repo.isReadOnly { CopyCommandButton(store.command(for: .serverInRepo(server: server.name, repo: repo.slug))) }
        }
    }

    /// The second line. It is always there, so that a switch moves nothing, and it tells on from off in words: macOS
    /// draws every switch grey in a window that is not active.
    @ViewBuilder
    private func state(of row: RepoServerRow) -> some View {
        let isOn = row.enabled ? "On" : "Off"
        if repo.isReadOnly {
            Text("\(isOn), read only").help("Agents here use their own settings. MCPScope only reads them.")
        } else if repo.isMissing {
            Text("\(isOn), but the folder is missing").help(repo.shortPath)
        } else if row.enabled {
            ModeMenu(server: row, repo: repo)
        } else {
            Text(isOn)
        }
    }
}

/// How the server reaches the agents in one repository: at once in every session, or only in new ones.
private struct ModeMenu: View {
    @Environment(AppStore.self) private var store
    let server: RepoServerRow
    let repo: RepoRow

    var body: some View {
        let mode = server.isGateway ? "Live" : store.waitsForNewSession(server.name, in: repo.slug) ? "From the next session" : "In New Sessions"
        if store.canRunLive(server.name, in: repo.slug) {
            Menu {
                Toggle(needsPermission ? "Live, Through the Gateway…" : "Live, Through the Gateway", isOn: choice(.gateway))
                Toggle("In New Sessions", isOn: choice(.native))
            } label: {
                // The menu of the system starts further right than the name above it.
                Text("\(mode) \(Image(systemName: "chevron.down"))").imageScale(.small)
            }
            .menuStyle(.button)
            .buttonStyle(.plain)
            .menuIndicator(.hidden)
            .fixedSize()
            .accessibilityLabel("\(mode), \(server.name) in \(repo.slug)")
            .help(server.isGateway ? "Running sessions see a change at once" : "Agents get this server when they start a new session")
        } else {
            Text(mode)
        }
    }

    private var needsPermission: Bool { !server.isRemote && server.allowDaemonStdio != true && !server.isGateway }

    private func choice(_ exposure: Exposure) -> Binding<Bool> {
        Binding {
            server.isGateway == (exposure == .gateway)
        } set: { _ in
            store.setServer(server.name, in: repo.slug, on: true, exposure: exposure)
        }
    }
}

/// The result of the last test of this server in this repository.
private struct TestLine: View {
    @Environment(AppStore.self) private var store
    let server: String
    let repo: String

    var body: some View {
        let test = store.connectionTest(of: server, in: repo)
        if test.isLoading {
            HStack(spacing: 6) {
                ProgressView().controlSize(.mini)
                Text("Testing…").font(.detail).foregroundStyle(.detail)
            }
        } else if let time = test.loadedAt {
            let summary = test.value.map(TestSummary.init)
            let works = test.error == nil && summary?.works == true
            HStack(alignment: .firstTextBaseline, spacing: 6) {
                GlyphView(glyph: works ? .fine : .problem, size: 12).frame(width: 14)
                VStack(alignment: .leading, spacing: 2) {
                    Text(test.error ?? summary?.text ?? "").lineLimit(6).textSelection(.enabled)
                    HStack(spacing: 10) {
                        Text("Tested at \(RequestRow.time(time, seconds: false))").foregroundStyle(.detail)
                        if !works {
                            Button("Copy") { Clipboard.copy(test.error ?? summary?.source ?? "") }.buttonStyle(.link)
                        }
                    }
                }
                .font(.detail)
            }
            .fixedSize(horizontal: false, vertical: true)
        }
    }
}
