import MCPScopeCore
import SwiftUI

/// The Global servers screen: turn catalog servers on or off globally across selected agents with preview & backup.
struct GlobalView: View {
    @Environment(AppStore.self) private var store
    @Environment(\.accessibilityReduceMotion) private var reduceMotion
    let highlighted: String?

    @State private var search = ""
    @State private var reviewRequest: GlobalReviewRequest?
    @FocusState private var focusedServer: String?

    var body: some View {
        Group {
            if store.snapshot == nil {
                if let error = store.loadError {
                    ReadingProblem(title: ServiceState.unknown.title, error: error) { store.refresh() }
                        .asPage()
                } else {
                    ProgressView("Reading servers…")
                        .frame(maxWidth: .infinity, maxHeight: .infinity)
                }
            } else if let problem = store.problemHidingServers {
                ServiceProblem(problem: problem)
                    .asPage()
            } else if store.servers.isEmpty {
                EmptyPage(
                    "No Servers Yet",
                    symbol: "globe",
                    text: "Import servers from your agents or add one in Servers first. You can then turn any supported server on globally here."
                ) {
                    Button("Import Servers…") { store.show(.connect) }
                        .buttonStyle(.borderedProminent)
                    Button("Open Servers") { store.show(.servers()) }
                }
                .asPage()
            } else {
                catalogContent
            }
        }
        .background(.appCanvas)
        .navigationTitle(Route.Section.global.title)
        .navigationSubtitle(subtitle)
        .searchable(text: $search, placement: .toolbar, prompt: "Search Global Servers")
        .toolbar {
            ToolbarItem {
                Button {
                    store.show(.servers())
                } label: {
                    Label("All Servers", systemImage: "server.rack")
                }
                .help("Open the full server catalog")
            }
            ToolbarItem {
                ReloadButton(isLoading: store.isPending(.global(.refresh)))
            }
        }
        .sheet(item: $reviewRequest) { request in
            GlobalReviewSheet(request: request)
        }
    }

    private var catalogContent: some View {
        let all = store.globalCatalogServers
        let shown = filteredServers(from: all)
        return ScrollViewReader { scroll in
            ScrollView {
                LazyVStack(alignment: .leading, spacing: Theme.sectionSpacing) {
                    GlobalHeader(active: all.filter(\.isGlobal).count)
                    if shown.isEmpty {
                        EmptyPage(search: search).frame(minHeight: 220)
                    } else {
                        section("In every folder", rows: shown.filter(\.isGlobal))
                        section("By project", rows: shown.filter { !$0.isGlobal && $0.globalBlockReason == nil })
                        section("Unavailable", rows: shown.filter { !$0.isGlobal && $0.globalBlockReason != nil })
                    }
                }
                .padding(Theme.overviewEdge)
                .frame(maxWidth: 1040, alignment: .leading)
                .frame(maxWidth: .infinity)
            }
            .task(id: highlighted) {
                guard let target = highlighted, !target.isEmpty else { return }
                if !shown.contains(where: { $0.name == target }) { search = "" }
                await Task.yield()
                guard !Task.isCancelled else { return }
                withAnimation(reduceMotion ? nil : .easeOut(duration: 0.2)) {
                    scroll.scrollTo(target, anchor: .center)
                }
                focusedServer = target
            }
        }
    }

    @ViewBuilder
    private func section(_ title: String, rows: [CatalogServerRow]) -> some View {
        if !rows.isEmpty {
            VStack(alignment: .leading, spacing: 10) {
                HStack(spacing: 8) {
                    Text(title).font(.sectionTitle).accessibilityAddTraits(.isHeader)
                    Text(rows.count, format: .number)
                        .monospacedDigit().font(.detail.weight(.semibold))
                        .padding(.horizontal, 7).padding(.vertical, 2)
                        .foregroundStyle(.detail)
                        .background(Color.primary.opacity(0.075), in: Capsule())
                }
                .accessibilityElement(children: .combine)
                .accessibilityLabel("\(title), \(rows.count) servers")
                VStack(spacing: 0) {
                    ForEach(rows) { server in
                        if server.id != rows.first?.id { Divider().padding(.leading, 68) }
                        rowView(for: server)
                    }
                }
                .cardContainer()
            }
        }
    }

    private func rowView(for server: CatalogServerRow) -> some View {
        GlobalServerCard(
            server: server,
            isHighlighted: highlighted == server.name,
            focus: $focusedServer,
            onToggle: { targetEnabled in
                guard reviewRequest == nil else { return }
                reviewRequest = GlobalReviewRequest(
                    server: server,
                    mode: targetEnabled ? .enable : .disable
                )
            },
            onEditAgents: {
                guard reviewRequest == nil else { return }
                reviewRequest = GlobalReviewRequest(server: server, mode: .editAgents)
            },
            onJumpToOwner: { owner in
                store.route = .global(owner)
            }
        )
        .id(server.name)
    }

    private func filteredServers(from all: [CatalogServerRow]) -> [CatalogServerRow] {
        let query = search.trimmingCharacters(in: .whitespacesAndNewlines)
        guard !query.isEmpty else { return all }
        return all.filter { server in
            server.name.localizedCaseInsensitiveContains(query)
                || server.globalAgents.map(Agent.name(of:)).contains { $0.localizedCaseInsensitiveContains(query) }
                || server.projectOn.contains { $0.localizedCaseInsensitiveContains(query) }
                || (server.globalBlockReason?.localizedCaseInsensitiveContains(query) == true)
                || (server.coveredByGlobal?.localizedCaseInsensitiveContains(query) == true)
        }
    }

    private var subtitle: String {
        let total = store.servers.count
        guard total > 0 else { return "" }
        if !search.isEmpty {
            return "\(filteredServers(from: store.servers).count) of \(total) servers"
        }
        let globalCount = store.servers.filter(\.isGlobal).count
        return "\(globalCount) on globally · \(total) \(total == 1 ? "server" : "servers")"
    }
}

/// Keep the effect of both directions visible before someone opens a preview.
private struct GlobalHeader: View {
    @Environment(\.colorSchemeContrast) private var contrast
    let active: Int

    var body: some View {
        HStack(spacing: 18) {
            Image(systemName: "globe")
                .font(.system(size: 29, weight: .medium))
                .frame(width: 52, height: 52)
                .background(.white.opacity(0.13), in: RoundedRectangle(cornerRadius: 15))
                .accessibilityHidden(true)
            VStack(alignment: .leading, spacing: 5) {
                Text("Global servers").font(.system(size: 24, weight: .bold, design: .rounded))
                    .accessibilityAddTraits(.isHeader)
                Text("Use a server in every folder. Turn it off here to restore each project’s saved setting.")
                    .font(.system(size: 14)).lineSpacing(2).fixedSize(horizontal: false, vertical: true)
            }
            Spacer(minLength: 0)
            VStack(spacing: 1) {
                Text(active, format: .number)
                    .font(.system(size: 28, weight: .semibold, design: .rounded)).monospacedDigit()
                Text("Global").font(.body.weight(.medium))
            }
            .frame(minWidth: 70)
            .accessibilityElement(children: .ignore)
            .accessibilityLabel("\(active) \(active == 1 ? "server" : "servers") on globally")
            .accessibilityIdentifier("global.count")
        }
        .padding(.horizontal, 22).padding(.vertical, 19)
        .foregroundStyle(.white)
        .background {
            RoundedRectangle(cornerRadius: 16, style: .continuous)
                .fill(LinearGradient(colors: [
                    Color(red: 0.035, green: 0.225, blue: 0.235),
                    contrast == .increased ? Color(red: 0, green: 0.26, blue: 0.235) : Color(red: 0.035, green: 0.405, blue: 0.345)
                ], startPoint: .leading, endPoint: .trailing))
        }
    }
}

private struct GlobalServerCard: View {
    @Environment(AppStore.self) private var store
    @Environment(\.colorScheme) private var scheme
    @Environment(\.colorSchemeContrast) private var contrast
    let server: CatalogServerRow
    let isHighlighted: Bool
    let focus: FocusState<String?>.Binding
    let onToggle: (Bool) -> Void
    let onEditAgents: () -> Void
    let onJumpToOwner: (String) -> Void

    @State private var hovered = false

    private var busy: Bool { store.isPending(.server(server.name)) }
    private var reason: String? { server.globalBlockReason }
    private var serverColor: Color {
        if reason != nil { return .secondary }
        if contrast == .increased { return .primary }
        if server.isRemote {
            return scheme == .dark ? Color(red: 0.48, green: 0.77, blue: 1) : Color(red: 0.10, green: 0.34, blue: 0.63)
        }
        return scheme == .dark ? Color(red: 0.81, green: 0.70, blue: 1) : Color(red: 0.42, green: 0.23, blue: 0.68)
    }

    var body: some View {
        HStack(alignment: .center, spacing: 14) {
            Image(systemName: server.isRemote ? "cloud.fill" : "terminal.fill")
                .font(.system(size: 17, weight: .medium)).foregroundStyle(serverColor)
                .frame(width: 38, height: 38)
                .background(serverColor.opacity(0.11), in: RoundedRectangle(cornerRadius: 11))
                .accessibilityHidden(true)
            Button {
                if let owner = server.coveredByOtherGlobal { onJumpToOwner(owner) }
                else if reason != nil { store.show(.servers(server.name)) }
                else { onToggle(!server.isGlobal) }
            } label: {
                VStack(alignment: .leading, spacing: 5) {
                    HStack(alignment: .firstTextBaseline, spacing: 8) {
                        Text(server.name).font(.system(size: 16, weight: .semibold))
                            .lineLimit(2).truncationMode(.middle).help(server.name)
                        if let state = store.state(of: server), state.glyph != nil {
                            HStack(spacing: 4) {
                                if let glyph = state.glyph { GlyphView(glyph: glyph, size: 13) }
                                Text(state.shortWord).font(.detail).foregroundStyle(.detail)
                            }.help(state.word)
                        }
                    }
                    if let reason {
                        Text(reason.asSentence).font(.body).foregroundStyle(.detail)
                            .fixedSize(horizontal: false, vertical: true)
                    } else {
                        if server.isGlobal {
                            Text(server.globalAgents.map(Agent.name(of:)).inWords)
                                .font(.body).foregroundStyle(.detail)
                                .fixedSize(horizontal: false, vertical: true)
                        }
                        if let line = store.globalKeepersLine(for: server) {
                            Text(line).font(.body).foregroundStyle(.detail)
                                .fixedSize(horizontal: false, vertical: true).help(server.projectOn.inWords)
                        }
                    }
                }
                .frame(maxWidth: .infinity, alignment: .leading)
                .contentShape(Rectangle())
            }
            .buttonStyle(.plain)
            .disabled(busy)
            .accessibilityIdentifier("global.name.\(server.name)")
            .accessibilityHint(server.coveredByOtherGlobal != nil ? "Show the Global server" :
                               reason == nil ? "Review Global settings" : "Show server details")
            controls
        }
        .padding(.horizontal, 16).padding(.vertical, 14)
        .frame(minHeight: 70)
        .background {
            let shape = RoundedRectangle(cornerRadius: Theme.cardRadius, style: .continuous)
            if hovered || isHighlighted { shape.fill(.brandWash) }
            if isHighlighted || focus.wrappedValue == server.name {
                shape.strokeBorder(Theme.brand, lineWidth: contrast == .increased ? 3 : 2)
            }
        }
        .contentShape(Rectangle())
        .onHover { hovered = $0 }
        .contextMenu {
            if reason == nil {
                if server.isGlobal { Button("Change Agents…", action: onEditAgents) }
                Button(server.isGlobal ? "Turn Off Global…" : "Turn On Global…") { onToggle(!server.isGlobal) }
                    .disabled(busy)
                Divider()
            }
            if let owner = server.coveredByOtherGlobal { Button("Show \(owner) in Global") { onJumpToOwner(owner) } }
            Button("Show in Servers") { store.show(.servers(server.name)) }
            if store.canPause(server.name) {
                Button(server.pauseButton) { store.setPaused(!server.isPaused, server: server.name) }
                    .disabled(store.serviceObstacle != nil)
            }
        }
    }

    private var controls: some View {
        HStack(spacing: 12) {
            if busy { ProgressView().controlSize(.small).accessibilityLabel("Updating \(server.name)") }
            if let owner = server.coveredByOtherGlobal {
                Button("Show \(owner)") { onJumpToOwner(owner) }
                    .focused(focus, equals: server.name)
            } else if reason != nil {
                Button("Details") { store.show(.servers(server.name)) }
                    .focused(focus, equals: server.name)
                    .accessibilityLabel("Details for \(server.name)")
            } else {
                if server.isGlobal {
                    Button(action: onEditAgents) { Label("Agents…", systemImage: "slider.horizontal.3") }
                        .accessibilityIdentifier("global.agents.\(server.name)")
                        .help("Choose which agents can use \(server.name) in every folder")
                        .accessibilityLabel("Choose agents for \(server.name)")
                }
                // The label and the switch share one button and one VoiceOver action.
                Button { onToggle(!server.isGlobal) } label: {
                    HStack(spacing: 9) {
                        Text(server.isGlobal ? "On" : "Off")
                            .font(.body.weight(.semibold))
                            .foregroundStyle(server.isGlobal ? AnyShapeStyle(.brandInk) : AnyShapeStyle(.detail))
                        Capsule()
                            .fill(server.isGlobal ? Theme.brand : Color.secondary.opacity(contrast == .increased ? 0.8 : 0.5))
                            .frame(width: 40, height: 24)
                            .overlay(alignment: server.isGlobal ? .trailing : .leading) {
                                Circle().fill(.white).padding(3)
                            }
                            .overlay { Capsule().strokeBorder(Color.primary.opacity(contrast == .increased ? 0.8 : 0.18)) }
                            .accessibilityHidden(true)
                    }
                    .frame(minWidth: 92, minHeight: 40)
                    .contentShape(Rectangle())
                }
                .buttonStyle(.plain)
                .focused(focus, equals: server.name)
                .accessibilityIdentifier("global.switch.\(server.name)")
                .accessibilityLabel("Global for \(server.name)")
                .accessibilityValue(server.isGlobal ? "On" : "Off")
                .accessibilityHint("Review changes before switching")
            }
        }
        .controlSize(.large).fixedSize().disabled(busy)
    }
}
