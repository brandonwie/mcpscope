import MCPScopeCore
import SwiftUI

/// The board: a row for each server, and a checkbox for each repository.
struct ServersTable: View {
    typealias Order = KeyPathComparator<ServerRow>
    /// More columns than this do not fit beside the inspector.
    private static let mostColumns = 6
    private static let rowHeight: CGFloat = 28

    @Environment(AppStore.self) private var store
    let rows: [ServerRow]
    @Binding var order: [Order]
    @Binding var selection: String?

    var body: some View {
        table
            .tableStyle(.inset(alternatesRowBackgrounds: false))
            .environment(\.defaultMinListRowHeight, Self.rowHeight)
            // A server that the search hides has no row that could come into sight.
            .background(TableBridge(widths: widths, spacing: hasRepoColumns ? 9 : 12, selection: rows.first { $0.name == selection }?.name))
            .contextMenu(forSelectionType: String.self) { names in
                if let server = names.first.flatMap(store.server) { ServerMenuItems(server: server) }
            } primaryAction: { _ in
                store.preferences.showsInspector = true
            }
            .onDeleteCommand { if let selection { store.askToRemoveServer(selection) } }
            .accessibilityLabel("Servers")
    }

    private var hasRepoColumns: Bool {
        if #available(macOS 14.4, *) { return store.repos.count <= Self.mostColumns }
        return false
    }

    /// Together they fill the normal window beside the inspector.
    private var widths: [CGFloat?] {
        hasRepoColumns ? [108, 97, 48, 36] + store.repos.map { _ in nil } : [168, 97, 48, 36, 220]
    }

    @ViewBuilder
    private var table: some View {
        if #available(macOS 14.4, *), hasRepoColumns {
            Table(rows, selection: $selection, sortOrder: $order) {
                facts
                TableColumnForEach(store.repos) { repo in
                    TableColumn(repo.slug, sortUsing: Order(\.[rankIn: repo.slug])) { row in
                        RepoCheckbox(server: row.name, repo: repo)
                    }
                    .width(min: 34, ideal: 52, max: 150)
                    .alignment(.center)
                }
            }
        } else {
            Table(rows, selection: $selection, sortOrder: $order) {
                facts
                TableColumn("Used By", sortUsing: Order(\.usedBy.count, order: .reverse)) { row in
                    Text(store.users(of: row)).lineLimit(1).truncationMode(.tail).help(row.usedBy.joined(separator: "\n"))
                }
                .width(min: 80, ideal: 210)
            }
        }
    }

    @TableColumnBuilder<ServerRow, Order>
    private var facts: some TableColumnContent<ServerRow, Order> {
        TableColumn("Server", sortUsing: ServerQuery.byName[0]) { row in
            Text(row.name)
                .lineLimit(1)
                .truncationMode(.middle)
                .help(row.target.isEmpty ? row.name : "\(row.name)\n\(row.target)")
        }
        .width(min: 90, ideal: 108)
        TableColumn("State", sortUsing: Order(\.urgency)) { row in
            if let state = row.state { StateLabel(state: state) }
        }
        .width(min: 95, ideal: 97)
        TableColumn("Type", sortUsing: Order(\.type)) { row in
            Text(row.type).help(row.target)
        }
        .width(min: 47, ideal: 48, max: 90)
        TableColumn("Tools", sortUsing: Order(\.toolCount, order: .reverse)) { row in
            ToolCount(row: row)
        }
        .width(min: 34, ideal: 36, max: 70)
        .alignment(.trailing)
    }
}

/// A word with its symbol.
struct StateLabel: View {
    let state: ServerState

    var body: some View {
        HStack(spacing: 5) {
            // VoiceOver reads the word, and that is enough.
            if let glyph = state.glyph { GlyphView(glyph: glyph, size: 12).frame(width: 14).accessibilityHidden(true) }
            Text(state.word).lineLimit(1)
        }
        .help(state.word)
    }
}

private struct ToolCount: View {
    let row: ServerRow

    var body: some View {
        if let count = row.toolCount {
            Text(count, format: .number).monospacedDigit()
        } else {
            Text(verbatim: "–")
                .foregroundStyle(.detail)
                .help("MCPScope does not know the tools of this server")
                .accessibilityLabel("Not known")
        }
    }
}

/// The switch of one server in one repository. MCPScope has none in a repository that it only reads, and none for a
/// server with own sign-in.
private struct RepoCheckbox: View {
    @Environment(AppStore.self) private var store
    let server: String
    let repo: RepoRow

    var body: some View {
        if let row = store.server(server).map(repo.row(for:)) {
            if store.hasSwitch(row, in: repo) {
                Toggle("\(server) in \(repo.slug)", isOn: Binding(
                    get: { row.enabled },
                    set: { store.setServer(server, in: repo.slug, on: $0) }
                ))
                .toggleStyle(.checkbox)
                .labelsHidden()
                .overlay(alignment: .trailing) {
                    LateProgress(isActive: store.isPending(.serverInRepo(server: server, repo: repo.slug))).offset(x: 20)
                }
            } else if repo.isReadOnly, row.enabled {
                Image(systemName: "checkmark")
                    .foregroundStyle(.detail)
                    .help("\(repo.slug) is read only. Its agents use their own settings.")
                    .accessibilityLabel("On, read only")
            }
        }
    }
}
