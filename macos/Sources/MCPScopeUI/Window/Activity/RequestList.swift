import MCPScopeCore
import SwiftUI

/// The table of the requests with the details of the selected one below it.
struct RequestList: View {
    @Environment(AppStore.self) private var store
    let server: String?
    let search: String
    let onlyProblems: Bool

    @State private var feed = RequestFeed()
    @State private var cache = RequestRows()
    @State private var selection: RequestRow.ID?
    @State private var scroll = TableScroll()

    var body: some View {
        let all = store.activity.events
        let shown = rows(feed.shown(of: all)), waiting = rows(feed.waiting(of: all)).count
        let selected = shown.first { $0.id == selection }
        VStack(spacing: 0) {
            RequestTable(rows: shown, scroll: scroll, selection: $selection)
                .overlay {
                    if shown.isEmpty { NoRequests(server: server, search: search, onlyProblems: onlyProblems) }
                }
            if !all.isEmpty {
                Divider()
                RequestDetails(row: selected, canSelect: !shown.isEmpty)
                    .overlay(alignment: .bottomTrailing) {
                        // Here it covers nothing, and no row moves when it comes.
                        if waiting > 0 {
                            NewRequests(count: waiting) { bringIn(all) }.padding(.horizontal, Theme.pageEdge).padding(.vertical, 12)
                        }
                    }
            }
        }
        .navigationSubtitle(subtitle(shown: shown.count, all: feed.shown(of: all).count))
        // The user looks at something in the list, so it must not move.
        .onChange(of: selected != nil || !scroll.isAtTop) { _, isReading in
            if isReading { feed.hold(store.activity.events) } else { feed.release() }
        }
    }

    private func bringIn(_ all: [ActivityEvent]) {
        feed.bringIn(all)
        scroll.toTop()
    }

    private func rows(_ events: [ActivityEvent]) -> [RequestRow] {
        var (events, names) = (events, store.namesByBrokerID)
        if let server {
            events = store.requests(events, to: server)
            // Another server with the same account can come first in the catalog.
            if let id = store.server(server)?.brokerKey { names[id] = server }
        }
        return cache.rows(for: events, names: names).filter { (!onlyProblems || $0.isProblem) && $0.matches(search) }
    }

    private func subtitle(shown: Int, all: Int) -> String {
        guard shown == all else { return "\(shown) of \(all) requests" }
        return all == 0 ? "" : "\(all) \(all == 1 ? "request" : "requests")"
    }
}

/// New requests wait until the user asks for them.
private struct NewRequests: View {
    let count: Int
    let show: () -> Void

    var body: some View {
        Button("\(count) new \(count == 1 ? "request" : "requests")", systemImage: "arrow.up", action: show)
            .buttonStyle(.borderedProminent)
            .controlSize(.small)
            .help("Show them at the top of the list")
    }
}
