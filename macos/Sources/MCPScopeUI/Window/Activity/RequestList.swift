import MCPScopeCore
import SwiftUI

/// The table of the requests with the details of the selected one below it.
struct RequestList: View {
    @Environment(AppStore.self) private var store
    let server: String?
    let search: String
    let onlyProblems: Bool

    @State private var feed = RequestFeed()
    @State private var selection: RequestRow.ID?
    @State private var scroll = TableScroll()

    var body: some View {
        let all = store.activity.events
        let shown = rows(feed.shown(of: all)), waiting = rows(feed.waiting(of: all)).count
        let selected = shown.first { $0.id == selection }
        VStack(spacing: 0) {
            RequestTable(rows: shown, scroll: scroll, selection: $selection)
                .overlay(alignment: .topTrailing) {
                    // It stands on the headings, so that it covers no request.
                    if waiting > 0 { NewRequests(count: waiting) { bringIn(all) }.padding(.top, 4).padding(.trailing, 108) }
                }
                .overlay {
                    if shown.isEmpty { NoRequests(server: server, search: search, onlyProblems: onlyProblems) }
                }
            if !all.isEmpty {
                Divider()
                RequestDetails(row: selected)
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
        let names = store.namesByBrokerID
        return events.map { RequestRow($0, names: names) }.filter { row in
            (server == nil || row.server == server) && (!onlyProblems || row.isProblem) && row.matches(search)
        }
    }

    private func subtitle(shown: Int, all: Int) -> String {
        guard shown == all else { return "\(shown) of \(all) requests" }
        return all == 0 ? "" : "\(all) \(all == 1 ? "request" : "requests")"
    }
}

private struct RequestTable: View {
    @Environment(AppStore.self) private var store
    let rows: [RequestRow]
    let scroll: TableScroll
    @Binding var selection: RequestRow.ID?

    var body: some View {
        Table(rows, selection: $selection) {
            TableColumn("Time") { row in
                Text(RequestRow.time(row.event.time)).monospacedDigit()
            }
            .width(min: 70, ideal: 90, max: 170)
            TableColumn("Server") { row in
                Text(row.server).lineLimit(1).truncationMode(.middle).help(row.server)
            }
            .width(min: 70, ideal: 120)
            TableColumn("Request") { row in
                Text(row.request).lineLimit(1).truncationMode(.middle).help(row.request)
            }
            .width(min: 90, ideal: 200)
            TableColumn("Repository") { row in
                Text(row.repo ?? "").lineLimit(1).truncationMode(.middle).help(row.repo ?? "")
            }
            .width(min: 70, ideal: 110)
            TableColumn("Result") { row in
                HStack(spacing: 5) {
                    // VoiceOver reads the words, and they are enough.
                    if let glyph = row.glyph { GlyphView(glyph: glyph, size: 12).frame(width: 14).accessibilityHidden(true) }
                    Text(row.result ?? "").lineLimit(1)
                }
                .help(row.event.error ?? "")
            }
            .width(min: 90, ideal: 210)
            TableColumn("Duration") { row in
                Text(row.duration ?? "").monospacedDigit()
            }
            .width(min: 56, ideal: 64, max: 110)
            .alignment(.trailing)
        }
        .tableStyle(.inset(alternatesRowBackgrounds: false))
        .environment(\.defaultMinListRowHeight, 26)
        .background(TableBridge(widths: [90, 120, 200, 110, 210, 64], scroll: scroll))
        .contextMenu(forSelectionType: RequestRow.ID.self) { ids in
            if let row = rows.first(where: { ids.contains($0.id) }) { items(for: row) }
        } primaryAction: { ids in
            if let row = rows.first(where: { ids.contains($0.id) }), store.server(row.server) != nil { store.route = .servers(row.server) }
        }
        .onExitCommand { selection = nil }
        .accessibilityLabel("Requests")
    }

    @ViewBuilder
    private func items(for row: RequestRow) -> some View {
        Button("Copy") { Clipboard.copy(row.report) }
        Divider()
        if store.server(row.server) != nil {
            Button("Show \(row.server)") { store.route = .servers(row.server) }
            Button("Only Requests to \(row.server)") { store.route = .activity(row.server) }
        }
        if let repo = row.repo, store.repo(repo) != nil {
            Button("Show \(repo)") { store.route = .repos(repo) }
        }
    }
}

/// New requests wait until the user asks for them.
private struct NewRequests: View {
    let count: Int
    let show: () -> Void

    var body: some View {
        Button("\(count) new \(count == 1 ? "request" : "requests")", action: show)
            .buttonStyle(.borderedProminent)
            .controlSize(.small)
            .help("Show them at the top of the list")
    }
}
