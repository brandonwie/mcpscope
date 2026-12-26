import MCPScopeCore
import SwiftUI

extension AppStore {
    /// Show an eligible catalog server as off until its first switch. Reading a list never adds a grant.
    package func switchRows(in repo: RepoRow) -> [RepoServerRow] {
        let available = addableServers(for: repo).map { RepoServerRow($0, enabled: false, exposure: nil) }
        return (repo.servers + available).sorted { $0.name.localizedStandardCompare($1.name) == .orderedAscending }
    }
}

struct RepositoryServers: View {
    @Environment(AppStore.self) private var store
    @State private var query = ""
    @State private var firstNames: Set<String>
    let repo: RepoRow

    init(repo: RepoRow) {
        self.repo = repo
        // Put the switches already in use at the top of a large catalog. Keep the
        // order for the life of the page so toggling never moves the next target.
        _firstNames = State(initialValue: Set(repo.servers.filter(\.enabled).map(\.name)))
    }

    private func matches(_ rows: [RepoServerRow]) -> [RepoServerRow] {
        let term = query.trimmingCharacters(in: .whitespacesAndNewlines)
        if !term.isEmpty { return rows.filter { $0.name.localizedCaseInsensitiveContains(term) } }
        guard rows.count > 8 else { return rows }
        return rows.filter { firstNames.contains($0.name) } + rows.filter { !firstNames.contains($0.name) }
    }

    var body: some View {
        let shared = store.sharedFindings(in: repo), first = store.firstTestProblem(in: repo), offered = store.repairsInAnswer(for: repo)
        let rows = store.switchRows(in: repo), visible = matches(rows)
        Section {
            if !shared.isEmpty {
                TestFindings(problems: shared.problems, notes: shared.notes, repo: repo, offered: offered, hasGlyphs: true, first: first)
            }
            if rows.count > 8 || !query.isEmpty {
                HStack {
                    Image(systemName: "magnifyingglass").foregroundStyle(.secondary).accessibilityHidden(true)
                    TextField("Find a server", text: $query, prompt: Text("Find a server"))
                        .textFieldStyle(.plain).labelsHidden()
                    if !query.isEmpty {
                        Button("Clear search", systemImage: "xmark.circle.fill") { query = "" }
                            .buttonStyle(.borderless).labelStyle(.iconOnly)
                    }
                }
            }
            ForEach(visible) { server in
                RepositoryServerRow(server: server, repo: repo, shared: shared, offered: offered, first: first)
            }
            if visible.isEmpty {
                if !rows.isEmpty {
                    Text("No matching servers").foregroundStyle(.secondary)
                } else if store.servers.isEmpty {
                    Button("Import Servers…") { store.section = .connect }
                } else {
                    Text("No servers available for the selected agents.").foregroundStyle(.secondary)
                }
            }
        } header: {
            HStack(alignment: .firstTextBaseline, spacing: 8) {
                Text("Servers")
                Text("\(rows.filter(\.enabled).count) on").font(.detail).foregroundStyle(.secondary)
                Spacer()
                if let tested = store.testedText(of: repo) {
                    Text(tested).font(.detail).foregroundStyle(.detail)
                }
                Button("Manage Servers") { store.section = .servers }.font(.detail).buttonStyle(.link)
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
