import MCPScopeCore
import SwiftUI

/// The last requests to one server. The feed changes often, so only this part of the inspector reads it.
struct ServerRequests: View {
    private static let count = 3

    @Environment(AppStore.self) private var store
    let server: CatalogServerRow

    var body: some View {
        let names = store.namesByBrokerID
        let events = Array(store.activity.events.lazy.filter { $0.server == server.brokerKey }.prefix(Self.count))
        PageSection("Recent Requests") {
            if events.isEmpty {
                Text(nothing).font(.detail).foregroundStyle(.detail).fixedSize(horizontal: false, vertical: true)
            } else {
                VStack(alignment: .leading, spacing: 8) {
                    ForEach(events) { RecentRequest(row: RequestRow($0, names: names)) }
                }
            }
        } aside: {
            if !events.isEmpty {
                Button("Show All") { store.route = .activity(server.name) }.buttonStyle(.link)
            }
        }
    }

    private var nothing: String { store.whyNoRequests(to: server) }
}

private struct RecentRequest: View {
    let row: RequestRow

    var body: some View {
        VStack(alignment: .leading, spacing: 1) {
            HStack(alignment: .firstTextBaseline) {
                Text(row.request).lineLimit(1).truncationMode(.middle)
                Spacer(minLength: Theme.gap)
                Text(RequestRow.time(row.event.time)).font(.detail).monospacedDigit().foregroundStyle(.detail)
            }
            HStack(spacing: 4) {
                if let repo = row.repo { Text(repo).lineLimit(1).truncationMode(.middle) }
                Spacer(minLength: Theme.gap)
                if let glyph = row.glyph { GlyphView(glyph: glyph, size: 11) }
                if let result = row.result { Text(result).lineLimit(1) }
            }
            .font(.detail)
            .foregroundStyle(.detail)
        }
        .accessibilityElement(children: .combine)
        .help(row.event.error ?? row.request)
    }
}
