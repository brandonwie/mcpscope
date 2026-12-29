import SwiftUI

/// The last ten requests of the agents. This is the only part of the Overview that reads the log, so a busy
/// agent redraws nothing else.
struct LastRequests: View {
    @Environment(AppStore.self) private var store
    let log: ActivityLog

    var body: some View {
        PageSection("Recent Requests", symbol: "list.bullet.rectangle") {
            SectionCard(padding: log.events.isEmpty ? 18 : 16) {
                if !log.events.isEmpty {
                    RequestGrid(requests: requests)
                } else if let reason {
                    HStack(alignment: .top, spacing: 10) {
                        Image(systemName: "waveform.path.ecg")
                            .font(.system(size: 15, weight: .medium))
                            .foregroundStyle(.detail)
                            .frame(width: 22, height: 22)
                            .accessibilityHidden(true)
                        Text(reason)
                            .font(.callout)
                            .foregroundStyle(.detail)
                            .fixedSize(horizontal: false, vertical: true)
                    }
                } else {
                    HStack(spacing: 8) {
                        LateProgress(isActive: true)
                        Text("Loading recent requests…")
                            .font(.callout)
                            .foregroundStyle(.detail)
                    }
                }
            }
        } aside: {
            if !log.events.isEmpty {
                Button {
                    store.show(.activity())
                } label: {
                    Label("Show All", systemImage: "arrow.up.right")
                }
                .buttonStyle(.bordered)
                .help("Open Activity")
            }
        }
    }

    private var requests: [RequestRow] {
        let names = store.namesByBrokerID
        return log.events.prefix(10).map { RequestRow($0, names: names) }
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
    let requests: [RequestRow]

    var body: some View {
        // Long names get their whole width as long as the other columns still have enough.
        ViewThatFits(in: .horizontal) {
            grid(nameWidth: nil, spacing: 16)
            grid(nameWidth: 124, spacing: 14)
            grid(nameWidth: 76, spacing: 10)
        }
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
            .font(.system(size: 11.5, weight: .semibold))
            .foregroundStyle(.detail)
            .padding(.bottom, 8)
            .accessibilityHidden(true)

            Divider()

            ForEach(Array(requests.enumerated()), id: \.element.id) { index, request in
                RequestCells(request: request, nameWidth: nameWidth)
                if index < requests.count - 1 {
                    Divider().opacity(0.45)
                }
            }
        }
    }
}

private struct RequestCells: View {
    let request: RequestRow
    /// Nil for names in their whole width.
    let nameWidth: CGFloat?

    var body: some View {
        // The eye finds the server first, and then a result that needs somebody.
        GridRow {
            Text(RequestRow.time(request.event.time))
                .monospacedDigit()
                .fixedSize()
                .accessibilityLabel(request.sentence)
            Group {
                name(request.server)
                    .fontWeight(.medium)
                    .foregroundStyle(Color.primary)
                // Its last word often is the one that matters.
                Text(request.request)
                    .truncationMode(.middle)
                    .help(request.request)
                    .frame(minWidth: 100, idealWidth: 100, maxWidth: .infinity, alignment: .leading)
                name(request.repo ?? "")
                HStack(spacing: 6) {
                    if let glyph = request.glyph { GlyphView(glyph: glyph, size: 13) }
                    // The tooltip of a failure has the whole error.
                    Text(request.result ?? "")
                        .fontWeight(request.glyph == nil ? .regular : .medium)
                        .foregroundStyle(request.glyph == nil ? AnyShapeStyle(.detail) : AnyShapeStyle(Color.primary))
                        .help(request.error ?? request.result ?? "")
                }
                .frame(minWidth: 154, idealWidth: 154, maxWidth: .infinity, alignment: .leading)
                Text(request.duration ?? "")
                    .monospacedDigit()
                    .fixedSize()
            }
            .accessibilityHidden(true)
        }
        .font(.system(size: 13))
        .lineLimit(1)
        .foregroundStyle(.detail)
        .frame(minHeight: 34)
    }

    private func name(_ text: String) -> some View {
        Text(text)
            .truncationMode(.middle)
            .help(text)
            .frame(minWidth: nameWidth ?? 72, maxWidth: nameWidth, alignment: .leading)
            .fixedSize(horizontal: nameWidth == nil, vertical: false)
    }
}
