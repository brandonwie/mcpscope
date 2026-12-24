import SwiftUI

/// The last ten requests of the agents. This is the only part of the Overview that reads the log, so a busy
/// agent redraws nothing else.
struct LastRequests: View {
    @Environment(AppStore.self) private var store
    let log: ActivityLog

    var body: some View {
        PageSection("Recent Requests") {
            if !log.events.isEmpty {
                RequestGrid(requests: requests)
            } else if let reason {
                Text(reason).font(.detail).foregroundStyle(.detail).fixedSize(horizontal: false, vertical: true)
            } else {
                LateProgress(isActive: true)
            }
        } aside: {
            if !log.events.isEmpty { Button("Show All") { store.show(.activity()) }.buttonStyle(.link).help("Open Activity") }
        }
    }

    private var requests: [LastRequest] {
        let names = Dictionary(store.servers.map { ($0.brokerKey, $0.name) }) { first, _ in first }
        return log.events.prefix(10).map { LastRequest($0, names: names) }
    }

    /// Why there is no request. Nil while the log loads.
    private var reason: String? {
        // The answer at the top says what is wrong with the service.
        if store.overall == .stopped { return "The requests of your agents appear here while the service runs." }
        if let error = log.error { return "MCPScope could not read the requests: \(error)" }
        return log.isLoading ? nil : "The requests of your agents appear here as soon as they use a server. Local servers that an agent "
            + "starts itself do not appear here."
    }
}

private struct RequestGrid: View {
    let requests: [LastRequest]

    var body: some View {
        Grid(alignment: .leading, horizontalSpacing: 16, verticalSpacing: 0) {
            GridRow {
                Text("Time")
                Text("Server")
                Text("Request")
                Text("Repository")
                Text("Result")
                Text("Duration").gridColumnAlignment(.trailing)
            }
            .font(.detail)
            .foregroundStyle(.detail)
            .padding(.bottom, 5)
            .accessibilityHidden(true)
            Divider()
            ForEach(requests) { RequestCells(request: $0) }
        }
        .padding(.top, 2)
    }
}

private struct RequestCells: View {
    let request: LastRequest

    var body: some View {
        // The eye finds the server first, and then a result that needs somebody.
        GridRow {
            Text(time).monospacedDigit().fixedSize()
                .accessibilityLabel(request.sentence)
            Group {
                cell(request.server).foregroundStyle(Color.primary)
                cell(request.request)
                cell(request.repo ?? "")
                HStack(spacing: 5) {
                    if let glyph = request.glyph { GlyphView(glyph: glyph, size: 12) }
                    // The tooltip of a failure has the whole error.
                    cell(request.result ?? "", help: request.error).foregroundStyle(request.glyph == nil ? Color.detail : .primary)
                }
                .frame(minWidth: 140)
                Text(request.duration ?? "").monospacedDigit().fixedSize()
            }
            .accessibilityHidden(true)
        }
        .foregroundStyle(.detail)
        .frame(minHeight: 26)
    }

    private var time: String {
        let isToday = Calendar.current.isDateInToday(request.time)
        return isToday ? request.time.formatted(date: .omitted, time: .standard) : DayWords.short(request.time)
    }

    private func cell(_ text: String, help: String? = nil) -> some View {
        Text(text).lineLimit(1).truncationMode(.middle).frame(maxWidth: .infinity, alignment: .leading).help(help ?? text)
    }
}
