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
        // Long names get their whole width as long as the other columns still have enough.
        ViewThatFits(in: .horizontal) {
            grid(nameWidth: nil, spacing: 14)
            grid(nameWidth: 120, spacing: 14)
            grid(nameWidth: 72, spacing: 10)
        }
        .padding(.top, 2)
    }

    private func grid(nameWidth: CGFloat?, spacing: CGFloat) -> some View {
        Grid(alignment: .leading, horizontalSpacing: spacing, verticalSpacing: 0) {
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
            ForEach(requests) { RequestCells(request: $0, nameWidth: nameWidth) }
        }
    }
}

private struct RequestCells: View {
    let request: LastRequest
    /// Nil for names in their whole width.
    let nameWidth: CGFloat?

    var body: some View {
        // The eye finds the server first, and then a result that needs somebody.
        GridRow {
            Text(request.when).monospacedDigit().fixedSize()
                .accessibilityLabel(request.sentence)
            Group {
                name(request.server).foregroundStyle(Color.primary)
                // Its last word often is the one that matters.
                Text(request.request).truncationMode(.middle).help(request.request)
                    .frame(minWidth: 100, idealWidth: 100, maxWidth: .infinity, alignment: .leading)
                name(request.repo ?? "")
                HStack(spacing: 5) {
                    if let glyph = request.glyph { GlyphView(glyph: glyph, size: 12) }
                    // The tooltip of a failure has the whole error.
                    Text(request.result ?? "").foregroundStyle(request.glyph == nil ? AnyShapeStyle(.detail) : AnyShapeStyle(Color.primary))
                        .help(request.error ?? request.result ?? "")
                }
                .frame(minWidth: 154, idealWidth: 154, maxWidth: .infinity, alignment: .leading)
                Text(request.duration ?? "").monospacedDigit().fixedSize()
            }
            .accessibilityHidden(true)
        }
        .lineLimit(1)
        .foregroundStyle(.detail)
        .frame(minHeight: 26)
    }

    private func name(_ text: String) -> some View {
        Text(text).truncationMode(.middle).help(text)
            .frame(minWidth: nameWidth ?? 72, maxWidth: nameWidth, alignment: .leading)
            .fixedSize(horizontal: nameWidth == nil, vertical: false)
    }
}
