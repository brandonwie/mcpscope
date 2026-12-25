import MCPScopeCore
import SwiftUI

/// The servers that this repository knows, on and off, and a menu to add another one.
struct RepositoryServers: View {
    @Environment(AppStore.self) private var store
    let repo: RepoRow

    var body: some View {
        let shared = store.sharedFindings(in: repo), first = store.firstTestProblem(in: repo), offered = store.repairsInAnswer(for: repo)
        Section {
            if !shared.isEmpty {
                TestFindings(problems: shared.problems, notes: shared.notes, repo: repo, offered: offered, hasGlyphs: true, first: first)
            }
            ForEach(repo.servers) { server in
                RepositoryServerRow(server: server, repo: repo, shared: shared, offered: offered, first: first)
            }
            AddServerMenu(repo: repo) { RowMenuLabel(title: "Add Server…", symbol: "chevron.down") }
                .rowMenu()
                .padding(.vertical, -2)
        } header: {
            HStack(alignment: .firstTextBaseline) {
                Text("Servers")
                Spacer()
                if let tested = store.testedText(of: repo) {
                    Text(tested).font(.detail).foregroundStyle(.detail)
                }
            }
        } footer: {
            Text(repo.whenAgentsNotice).detailText()
        }
    }
}

/// The servers of the catalog that the repository does not have.
struct AddServerMenu<Label: View>: View {
    @Environment(AppStore.self) private var store
    let repo: RepoRow
    @ViewBuilder let label: Label

    var body: some View {
        let servers = store.addableServers(for: repo)
        Menu {
            ForEach(servers) { server in
                if store.canRunLive(server.name, in: repo.slug) {
                    Menu(server.name) {
                        Button(server.choice(.gateway)) { add(server, .gateway) }
                        Button(server.choice(.native)) { add(server, .native) }
                    }
                } else {
                    Button(server.name) { add(server, .native) }
                }
            }
            if !servers.isEmpty { Divider() }
            if store.servers.isEmpty {
                Button("Import Servers…") { store.section = .connect }
            } else {
                Button("Show All Servers") { store.section = .servers }
            }
        } label: {
            label
        }
        .fixedSize()
    }

    private func add(_ server: CatalogServerRow, _ mode: Exposure) {
        store.setServer(server.name, in: repo.slug, on: true, exposure: mode)
    }
}

/// The text of a menu in a row. The look that a form gives to its menus is too loud for every row.
struct RowMenuLabel: View {
    let title: String
    let symbol: String

    var body: some View {
        HStack(spacing: 4) {
            Text(title).lineLimit(1)
            Image(systemName: symbol).font(.system(size: 9, weight: .semibold)).accessibilityHidden(true)
        }
        .contentShape(Rectangle())
    }
}

extension View {
    /// The style that belongs to `RowMenuLabel`.
    func rowMenu() -> some View {
        menuStyle(.button).buttonStyle(.plain).menuIndicator(.hidden).fixedSize()
    }

    /// Several texts that are one sentence for VoiceOver.
    func readsAs(_ sentence: String, hint: String? = nil) -> some View {
        accessibilityElement(children: .ignore).accessibilityAddTraits(.isStaticText)
            .accessibilityLabel(sentence).accessibilityHint(hint ?? "")
    }

    /// Text of the second level that can need several lines. Every note below a section uses it, because macOS 15 would put
    /// one at the right edge.
    func detailText() -> some View {
        font(.detail).foregroundStyle(.detail)
            .multilineTextAlignment(.leading)
            .fixedSize(horizontal: false, vertical: true)
            .frame(maxWidth: .infinity, alignment: .leading)
    }
}
