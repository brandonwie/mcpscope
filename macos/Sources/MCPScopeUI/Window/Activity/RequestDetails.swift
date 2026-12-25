import MCPScopeCore
import SwiftUI

/// The whole text of the selected request. The place is always there, so that a click does not move the table.
struct RequestDetails: View {
    @Environment(AppStore.self) private var store
    let row: RequestRow?
    /// False when the list has nothing to select.
    let canSelect: Bool

    var body: some View {
        Group {
            if let row {
                HStack(alignment: .top, spacing: 16) {
                    ScrollView { text(row) }
                    VStack(alignment: .trailing, spacing: 8) {
                        Button("Copy") { Clipboard.copy(row.report) }
                        if store.server(row.server) != nil {
                            Button("Show \(row.server)") { store.route = .servers(row.server) }.lineLimit(1)
                        }
                    }
                    // The button for new requests comes below these two. The text keeps its width then.
                    .frame(minWidth: 150, alignment: .trailing)
                }
            } else {
                Text(canSelect ? "Select a request to see all of it." : "")
                    .foregroundStyle(.detail)
                    .frame(maxWidth: .infinity, maxHeight: .infinity)
            }
        }
        .padding(.horizontal, Theme.pageEdge)
        .padding(.vertical, 12)
        .frame(height: 148)
    }

    private func text(_ row: RequestRow) -> some View {
        VStack(alignment: .leading, spacing: 6) {
            Text(row.request).font(.headline)
            Text(facts(of: row)).font(.detail).foregroundStyle(.detail)
            if row.isProblem || row.result != nil {
                HStack(spacing: 5) {
                    if let glyph = row.glyph { GlyphView(glyph: glyph, size: 13) }
                    Text(row.result ?? "")
                }
            }
            if let error = row.event.error, !error.isEmpty { Text(error).font(.detail) }
        }
        .textSelection(.enabled)
        .frame(maxWidth: .infinity, alignment: .leading)
    }

    private func facts(of row: RequestRow) -> String {
        [row.event.time.formatted(date: .long, time: .standard), row.server, row.repo, row.event.method, row.duration]
            .compactMap { $0 }.joined(separator: "  ·  ")
    }
}
