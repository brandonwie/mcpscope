import MCPScopeCore
import SwiftUI

/// One repository. Closed, it names the servers that are on. Open, it frames its servers and switches in a grounded card.
struct PanelRepo: View {
    @Environment(PanelModel.self) private var panel
    @Environment(AppStore.self) private var store
    @Environment(\.colorScheme) private var colorScheme
    @Environment(\.colorSchemeContrast) private var contrast
    let repo: RepoRow
    let isOpen: Bool

    var body: some View {
        VStack(alignment: .leading, spacing: 0) {
            Button { panel.toggle(repo.slug) } label: { title }
                .buttonStyle(PanelRowStyle(isHighlighted: panel.current == .repo(repo.slug)))
                .help(repo.shortPath)
                .contextMenu {
                    Button {
                        store.leavePanel(for: .repos(repo.slug))
                    } label: {
                        Label("Show in MCPScope", systemImage: "macwindow")
                    }
                    Divider()
                    RepositoryFolderItems(store: store, repo: repo)
                }
                .accessibilityLabel(repo.slug)
                .accessibilityValue(isOpen ? "Open" : store.summary(of: repo).spoken)
                .accessibilityAddTraits(panel.current == .repo(repo.slug) ? .isSelected : [])
                .id(PanelRow.repo(repo.slug))
            if isOpen { OpenRepo(repo: repo).transition(.opacity) }
        }
        .padding(.vertical, isOpen ? 4 : 0)
        .background {
            if isOpen {
                RoundedRectangle(cornerRadius: 10, style: .continuous)
                    .fill(CardFillStyle().opacity(colorScheme == .dark ? 0.55 : 0.72))
                    .strokeBorder(CardBorderStyle.color(colorScheme: colorScheme, contrast: contrast), lineWidth: contrast == .increased ? 1.5 : 1)
                    .padding(.horizontal, 6)
            }
        }
    }

    private var isShort: Bool { panel.hasShortRows || isOpen }

    private var title: some View {
        HStack(spacing: Theme.gap) {
            Chevron(isOpen: isOpen).frame(width: Theme.gutter)
            VStack(alignment: .leading, spacing: 2) {
                Text(repo.slug).font(.panelTitle).lineLimit(1).truncationMode(.middle)
                if !isShort { SummaryLine(summary: store.summary(of: repo)) }
            }
            .layoutPriority(1)
            // The name of the repository only gets shorter when not even the number of its servers fits beside it.
            if isShort, !isOpen {
                SummaryLine(summary: store.summary(of: repo)).frame(minWidth: 52, maxWidth: .infinity, alignment: .trailing)
            }
        }
        .frame(minHeight: Theme.panelRow)
        .padding(.vertical, isShort ? 1 : 7)
    }
}

/// The servers of the open repository, and the way to turn on one that it does not have yet.
private struct OpenRepo: View {
    @Environment(PanelModel.self) private var panel
    @Environment(AppStore.self) private var store
    let repo: RepoRow

    var body: some View {
        let others = store.addableServers(for: repo), current = panel.current
        VStack(alignment: .leading, spacing: 0) {
            if let note = store.note(on: repo) {
                Text(note)
                    .font(.detail)
                    .foregroundStyle(.detail)
                    .fixedSize(horizontal: false, vertical: true)
                    .padding(.leading, Theme.panelText)
                    .padding(.trailing, Theme.panelEdge)
                    .padding(.bottom, 6)
            }
            ForEach(panel.servers(of: repo)) { server in
                let row = PanelRow.server(server.name, repo: repo.slug)
                PanelServerRow(server: server, repo: repo, isHighlighted: row == current).id(row)
            }
            if !others.isEmpty {
                Menu {
                    ForEach(others) { server in
                        Button(server.name) { store.setServer(server.name, in: repo.slug, on: true) }
                    }
                } label: {
                    HStack(spacing: Theme.gap) {
                        Image(systemName: "plus.circle")
                            .font(.system(size: 13.5, weight: .medium))
                            .foregroundStyle(.brandInk)
                            .frame(width: Theme.gutter)
                            .accessibilityHidden(true)
                        Text("Turn On Another Server")
                            .font(.system(size: 13, weight: .medium))
                            .foregroundStyle(.detail)
                        Image(systemName: "chevron.down")
                            .font(.system(size: 9.5, weight: .semibold))
                            .foregroundStyle(.detail)
                            .accessibilityHidden(true)
                        Spacer(minLength: 0)
                    }
                    .frame(height: Theme.panelRow)
                }
                .menuStyle(.button)
                .buttonStyle(PanelRowStyle())
                .menuIndicator(.hidden)
            }
        }
    }
}

/// The names of the servers that are on, as far as they fit, then "+2". A name is never cut.
private struct SummaryLine: View {
    let summary: RepoSummary

    var body: some View {
        ViewThatFits(in: .horizontal) {
            // More names than these never fit into the width of the panel.
            ForEach((0..<min(summary.names.count, 12)).reversed(), id: \.self) { line(upTo: $0) }
            HStack(spacing: 4) {
                glyph(summary.glyph)
                Text(summary.short)
            }
        }
        .font(.detail)
        .foregroundStyle(.detail)
        .lineLimit(1)
    }

    private func line(upTo last: Int) -> some View {
        HStack(spacing: 4) {
            if let note = summary.note { Text(note + ":") }
            ForEach(summary.names.prefix(last + 1), id: \.self) { server in
                HStack(spacing: 3) {
                    glyph(server.glyph)
                    Text(server == summary.names.last ? server.name : server.name + ",")
                }
            }
            if last + 1 < summary.names.count { Text("+\(summary.names.count - last - 1)") }
        }
        // A symbol makes one part wider than its share, and SwiftUI would cut the name beside it, also when there is room.
        .fixedSize()
    }

    @ViewBuilder
    private func glyph(_ glyph: StateGlyph?) -> some View {
        if let glyph { GlyphView(glyph: glyph, size: 11) }
    }
}
