import MCPScopeCore
import SwiftUI

/// The board: a row for each server, and a checkbox for each repository.
struct ServersTable: View {
    typealias Order = KeyPathComparator<ServerRow>

    @Environment(AppStore.self) private var store
    let rows: [ServerRow]
    @Binding var order: [Order]
    @Binding var selection: String?

    /// The width of the table. It begins with that of the normal window beside the inspector.
    @State private var room: CGFloat = 650
    /// What a scroll bar that is always there takes from it. The bar goes away when there are few rows, and then no
    /// column must come or go.
    @State private var scrollBar = scrollBarWidth
    /// The widths of the columns by their names, after the user has dragged one.
    @State private var chosenWidths: [String: CGFloat] = [:]

    var body: some View {
        let columns = columns
        table(columns.all)
            .tableStyle(.inset(alternatesRowBackgrounds: false))
            .environment(\.defaultMinListRowHeight, 28)
            .background(TableBridge(columns: columns.all.map { .init(name: $0.kind.name, width: $0.width) }, spacing: columns.spacing,
                                    selection: selectedRow) { chosenWidths = $0 })
            .onGeometryChange(for: CGFloat.self) { $0.size.width } action: { room = $0 }
            // The user can plug in a mouse.
            .onReceive(NotificationCenter.default.publisher(for: NSScroller.preferredScrollerStyleDidChangeNotification)) { _ in scrollBar = scrollBarWidth }
            .contextMenu(forSelectionType: String.self) { names in
                if let server = names.first.flatMap(store.server) { ServerMenuItems(server: server, hasMainActions: true) }
            } primaryAction: { _ in
                store.preferences.showsInspector = true
            }
            .onDeleteCommand { if let selection, !store.isPending(.server(selection)) { store.askToRemoveServer(selection) } }
            .accessibilityLabel("Servers")
    }

    /// Nil when the search hides the selected server, because then it has no row that could come into sight.
    private var selectedRow: TableBridge.Row? {
        rows.firstIndex { $0.name == selection }.map { .init(id: rows[$0].name, index: $0, count: rows.count) }
    }

    @ViewBuilder
    private func table(_ columns: [ServerColumns.Column]) -> some View {
        if #available(macOS 14.4, *) {
            Table(rows, selection: $selection, sortOrder: $order) {
                TableColumnForEach(columns) { column($0.kind, width: $0.width) }
            }
        } else if columns.count > 3 {
            // This version cannot build columns from a list.
            Table(rows, selection: $selection, sortOrder: $order) {
                column(.server)
                column(.state)
                column(.type)
                column(.tools)
                column(.usedBy)
            }
        } else {
            Table(rows, selection: $selection, sortOrder: $order) {
                column(.server)
                column(.state)
                column(.usedBy)
            }
        }
    }

    private func column(_ kind: ServerColumns.Kind, width: CGFloat = 0) -> some TableColumnContent<ServerRow, Order> {
        TableColumn(heading(of: kind, width: width), sortUsing: kind.order) { ServerCell(store: store, row: $0, kind: kind) }
            .width(min: kind.leastWidth)
            .alignment(kind.alignment)
    }

    /// The names of all servers count, so that nothing moves while the user types a search.
    private var columns: ServerColumns {
        var isFree = false
        if #available(macOS 14.4, *) { isFree = true }
        let repos = store.repos.map(\.slug)
        // The other columns always have room for the arrow.
        let sorted = ([.type, .tools] + repos.map(ServerColumns.Kind.repo)).first(where: isSorted)
        return ServerColumns(room: room - scrollBar, repos: repos, isFree: isFree, longestName: TextWidth.ofLongest(store.servers.map(\.name)) + 8,
                             sorted: sorted.map { .init($0, needs: TextWidth.ofHeading($0.name, isSorted: true)) }) { TextWidth.ofHeading($0) }
    }

    private func isSorted(by kind: ServerColumns.Kind) -> Bool { order.first?.keyPath == kind.order.keyPath }

    /// The names of repositories can be long. The other headings fit.
    private func heading(of kind: ServerColumns.Kind, width: CGFloat) -> String {
        guard case let .repo(slug) = kind else { return kind.name }
        let isSorted = isSorted(by: kind)
        return ServerColumns.cut(slug, to: chosenWidths[slug] ?? width) { TextWidth.ofHeading($0, isSorted: isSorted) }
    }
}

/// Bars that appear only while the user scrolls lie above the table.
@MainActor
private var scrollBarWidth: CGFloat {
    NSScroller.preferredScrollerStyle == .legacy ? NSScroller.scrollerWidth(for: .regular, scrollerStyle: .legacy) : 0
}

private extension ServerColumns.Kind {
    var name: String {
        switch self {
        case .server: return "Server"
        case .state: return "State"
        case .type: return "Type"
        case .tools: return "Tools"
        case .usedBy: return "Used By"
        case let .repo(slug): return slug
        }
    }

    var order: ServersTable.Order {
        switch self {
        case .server: return ServerQuery.byName[0]
        case .state: return .init(\.urgency)
        case .type: return .init(\.type)
        case .tools: return .init(\.toolCount, order: .reverse)
        case .usedBy: return .init(\.usedBy.count, order: .reverse)
        case let .repo(slug): return .init(\.[rankIn: slug])
        }
    }

    var alignment: TableColumnAlignment {
        switch self {
        case .server, .state, .type, .usedBy: return .leading
        case .tools: return .trailing
        case .repo: return .center
        }
    }

    /// The user cannot make a column narrower.
    var leastWidth: CGFloat {
        switch self {
        case .server, .state, .usedBy: return 80
        case .type: return 46
        case .tools, .repo: return 34
        }
    }
}

/// The width of short texts in a table, for the choice of its columns.
@MainActor
enum TextWidth {
    private struct Heading: Hashable { let text: String, isSorted: Bool }
    private static var headings: [Heading: CGFloat] = [:]

    /// With the room that the system leaves free around a heading. The one of the sorted column is bold and has an arrow.
    static func ofHeading(_ text: String, isSorted: Bool = false) -> CGFloat {
        let heading = Heading(text: text, isSorted: isSorted)
        if let width = headings[heading] { return width }
        // The names of the repositories seldom change, and each has only a few short forms.
        if headings.count > 1000 { headings = [:] }
        let cell = NSTableHeaderCell(textCell: text)
        if isSorted, let font = cell.font { cell.font = .boldSystemFont(ofSize: font.pointSize) }
        let width = (cell.cellSize.width + (isSorted ? 28 : 4)).rounded(.up)
        headings[heading] = width
        return width
    }

    /// Texts with the same number of letters are not equally wide, so some more than one count.
    static func ofLongest(_ texts: [String]) -> CGFloat {
        let font = NSFont.preferredFont(forTextStyle: .body)
        return texts.sorted { $0.count > $1.count }.prefix(5).map { ($0 as NSString).size(withAttributes: [.font: font]).width }.max()?.rounded(.up) ?? 0
    }
}
