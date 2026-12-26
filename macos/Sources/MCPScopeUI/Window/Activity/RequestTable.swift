import MCPScopeCore
import SwiftUI

/// The requests, newest first.
struct RequestTable: View {
    @Environment(AppStore.self) private var store
    let rows: [RequestRow]
    let scroll: TableScroll
    @Binding var selection: RequestRow.ID?

    var body: some View {
        // The newest are first, so the last one tells if a time with its day is in the list. The requests that a search
        // hides count too, so that no column moves while the user types.
        let oldest = [rows.last?.event.time, store.activity.events.last?.time].compactMap { $0 }
        let time = TimeWidth.ofColumn(hasDays: !oldest.allSatisfy(Calendar.current.isDateInToday))
        Table(rows, selection: $selection) {
            TableColumn("Time") { row in
                Text(RequestRow.time(row.event.time))
                    .monospacedDigit()
                    .lineLimit(1)
                    .help(row.event.time.formatted(date: .long, time: .standard))
            }
            .width(min: time, ideal: time)
            TableColumn("Server") { row in
                Text(row.server).lineLimit(1).truncationMode(.middle).help(row.server)
            }
            .width(min: 60, ideal: 122)
            TableColumn("Request") { row in
                Text(row.request).lineLimit(1).truncationMode(.middle).help(row.request)
            }
            .width(min: 80, ideal: 178)
            TableColumn("Repository") { row in
                Text(row.repo ?? "").lineLimit(1).truncationMode(.middle).help(row.repo ?? "")
            }
            // A narrower column cuts its heading.
            .width(min: 72, ideal: 130)
            TableColumn("Result") { row in
                HStack(spacing: 5) {
                    // VoiceOver reads the words, and they are enough.
                    if let glyph = row.glyph { GlyphView(glyph: glyph, size: 12).frame(width: 14).accessibilityHidden(true) }
                    Text(row.result ?? "").lineLimit(1)
                }
                .accessibilityElement(children: .ignore)
                .accessibilityLabel(row.result ?? "Answered")
                .accessibilityAddTraits(.isStaticText)
                .help([row.result, row.error].compactMap { $0 }.joined(separator: "\n"))
            }
            .width(min: 90, ideal: 204)
            TableColumn("Duration") { row in
                Text(row.duration ?? "").monospacedDigit().lineLimit(1).help(row.duration ?? "")
            }
            .width(min: 52, ideal: 64)
            .alignment(.trailing)
        }
        .tableStyle(.inset(alternatesRowBackgrounds: false))
        .environment(\.defaultMinListRowHeight, 26)
        .background(TableBridge(columns: [.init(name: "Time", width: time), .init(name: "Server", width: 122), .init(name: "Request", width: 178),
                                          .init(name: "Repository", width: 130), .init(name: "Result", width: 204), .init(name: "Duration", width: 64)],
                                scroll: scroll))
        .contextMenu(forSelectionType: RequestRow.ID.self) { ids in
            if let row = row(in: ids) { items(for: row) }
        } primaryAction: { ids in
            if let row = row(in: ids), store.server(row.server) != nil { store.route = .servers(row.server) }
        }
        .copyable(row(in: [selection].compactMap { $0 }).map { [$0.report] } ?? [])
        .onExitCommand { selection = nil }
        .accessibilityLabel("Requests")
    }

    private func row(in ids: some Collection<RequestRow.ID>) -> RequestRow? {
        ids.first.flatMap { id in rows.first { $0.id == id } }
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

/// The width of the column with the times. Each region writes them in its own way, so it has to be measured.
@MainActor
private enum TimeWidth {
    static func ofColumn(hasDays: Bool) -> CGFloat { hasDays ? max(today, older) : today }

    private static let today = width { date in [date.formatted(date: .omitted, time: .standard)] }

    private static let older = width { date in
        (0..<12).compactMap { Calendar.current.date(byAdding: .month, value: $0, to: date)?.formatted(.dateTime.day().month(.abbreviated).hour().minute()) }
    }

    /// The widest of these texts for a day and an hour with two digits, before and after noon.
    private static func width(_ texts: (Date) -> [String]) -> CGFloat {
        let font = NSFont.monospacedDigitSystemFont(ofSize: NSFont.preferredFont(forTextStyle: .body).pointSize, weight: .regular)
        let days = [11, 23].compactMap { Calendar.current.date(from: DateComponents(year: 2001, month: 1, day: 28, hour: $0, minute: 58, second: 58)) }
        return (days.flatMap(texts).map { ($0 as NSString).size(withAttributes: [.font: font]).width }.max() ?? 80).rounded(.up) + 8
    }
}
