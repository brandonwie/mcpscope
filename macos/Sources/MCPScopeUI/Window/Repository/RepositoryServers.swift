import MCPScopeCore
import SwiftUI

/// All switches for one repository, including servers it has never used.
struct RepositoryServers: View {
    @Environment(AppStore.self) private var store
    let repo: RepoRow
    @State private var query = ""

    var body: some View {
        let rows = store.serverRows(in: repo)
        let search = ServerSearch(query)
        let visible = query.isEmpty ? rows : rows.filter { search.score(server: $0.name, repo: "") != nil }
        let shared = store.sharedFindings(in: repo), first = store.firstTestProblem(in: repo), offered = store.repairsInAnswer(for: repo)
        Section {
            if rows.count > 8 || !query.isEmpty { filter }
            if !shared.isEmpty {
                TestFindings(problems: shared.problems, notes: shared.notes, repo: repo, offered: offered, hasGlyphs: true, first: first)
            }
            if rows.isEmpty {
                HStack {
                    Text(store.servers.isEmpty ? "No servers yet" : "No servers available for these agents")
                    Spacer()
                    if store.servers.isEmpty {
                        Button("Import Servers…") { store.section = .connect }
                    }
                    Button("Manage Servers") { store.section = .servers }
                }
            } else if visible.isEmpty {
                Text("No matching servers").foregroundStyle(.detail)
            }
            ForEach(visible) { server in
                RepositoryServerRow(server: server, repo: repo, shared: shared, offered: offered, first: first)
            }
        } header: {
            HStack(alignment: .firstTextBaseline) {
                Text("Servers")
                if !rows.isEmpty {
                    Text("\(store.enabledCount(in: repo)) on").monospacedDigit().foregroundStyle(.detail)
                }
                Spacer()
                if let tested = store.testedText(of: repo) {
                    Text(tested).font(.detail).foregroundStyle(.detail)
                }
            }
        } footer: {
            if !rows.isEmpty {
                Text(repo.whenAgentsNotice).detailText()
            }
        }
    }

    private var filter: some View {
        HStack(spacing: 8) {
            Image(systemName: "magnifyingglass").foregroundStyle(.detail).accessibilityHidden(true)
            TextField("Filter servers", text: $query).textFieldStyle(.plain).autocorrectionDisabled()
            if !query.isEmpty {
                Button("Clear filter", systemImage: "xmark.circle.fill") { query = "" }
                    .buttonStyle(.borderless).labelStyle(.iconOnly)
            }
        }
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
