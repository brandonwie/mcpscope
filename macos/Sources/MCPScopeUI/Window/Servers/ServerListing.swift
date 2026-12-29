import Foundation

/// What the user asked the table of servers to show.
public struct ServerQuery: Equatable {
    public enum Filter: String, CaseIterable, Identifiable, Sendable {
        case all = "All"
        case inUse = "In Use"
        case needsAttention = "Needs Attention"
        public var id: String { rawValue }
    }

    public var filter = Filter.all
    public var search = ""
    public var order = ServerQuery.byName

    public static let byName = [KeyPathComparator(\ServerRow.name, comparator: .localizedStandard)]

    public init() {}

    /// Each word of the search must be in one of the things that the table shows, or in the address or the command.
    public func matches(_ row: ServerRow) -> Bool {
        switch filter {
        case .inUse where !row.isGlobal && row.usedBy.isEmpty, .needsAttention where !row.needsAttention: return false
        default: break
        }
        let texts = [row.name, row.target, row.type, row.state?.word ?? "", row.shortState ?? ""] + row.usedBy + (row.isGlobal ? ["Global"] : [])
        return search.split(whereSeparator: \.isWhitespace).allSatisfy { word in
            texts.contains { $0.localizedStandardContains(word) }
        }
    }
}

/// The rows of the table in their order.
///
/// They hold still while the user looks. A switch can change what the filter or the order says about its row, but
/// the row keeps its place, so that a second click takes the switch back. The list starts anew when the user
/// asks for something else.
@MainActor
public final class ServerListing {
    private var query: ServerQuery?
    private var names: [String] = []

    public init() {}

    public func rows(of servers: [ServerRow], for query: ServerQuery) -> [ServerRow] {
        if query != self.query { (self.query, names) = (query, []) }
        let order = query.order + ServerQuery.byName
        let byName = Dictionary(servers.map { ($0.name, $0) }) { first, _ in first }
        let known = Set(names)
        var rows = names.compactMap { byName[$0] }
        // Everything is new in a new list, and later a server that somebody has just added.
        for row in servers.sorted(using: order) where !known.contains(row.name) && query.matches(row) {
            let place = rows.firstIndex { order.compare(row, $0) == .orderedAscending }
            rows.insert(row, at: place ?? rows.endIndex)
        }
        names = rows.map(\.name)
        return rows
    }
}
