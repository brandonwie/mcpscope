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
        let allServers = store.globalCatalogServers
        let filtered = filteredServers(from: allServers)
        let activeGlobal = filtered.filter(\.isGlobal)
        let available = filtered.filter { !$0.isGlobal && $0.globalBlockReason == nil }
        let blocked = filtered.filter { !$0.isGlobal && $0.globalBlockReason != nil }

        return ScrollViewReader { scroll in
            ScrollView {
                VStack(alignment: .leading, spacing: Theme.sectionSpacing) {
                    GlobalOverviewBanner(
                        globalCount: allServers.filter(\.isGlobal).count,
                        availableCount: allServers.filter { !$0.isGlobal && $0.globalBlockReason == nil }.count,
                        blockedCount: allServers.filter { !$0.isGlobal && $0.globalBlockReason != nil }.count
                    )

                    if filtered.isEmpty {
                        SectionCard {
                            EmptyPage(search: search)
                                .frame(minHeight: 220)
                        }
                    } else {
                        if !activeGlobal.isEmpty {
                            PageSection("On Globally", symbol: "globe") {
                                VStack(spacing: 10) {
                                    ForEach(activeGlobal) { server in
                                        rowView(for: server)
                                    }
                                }
                            } aside: {
                                Text("\(activeGlobal.count) \(activeGlobal.count == 1 ? "server" : "servers")")
                                    .foregroundStyle(.detail)
                                    .monospacedDigit()
                            }
                        }

                        if !available.isEmpty {
                            PageSection(activeGlobal.isEmpty ? "Catalog Servers" : "Available Globally", symbol: "server.rack") {
                                VStack(spacing: 10) {
                                    ForEach(available) { server in
                                        rowView(for: server)
                                    }
                                }
                            } aside: {
                                Text("\(available.count) \(available.count == 1 ? "server" : "servers")")
                                    .foregroundStyle(.detail)
                                    .monospacedDigit()
                            }
                        }

                        if !blocked.isEmpty {
                            PageSection("Not Available Globally", symbol: "nosign") {
                                VStack(spacing: 10) {
                                    ForEach(blocked) { server in
                                        rowView(for: server)
                                    }
                                }
                            } aside: {
                                Text("\(blocked.count) \(blocked.count == 1 ? "server" : "servers")")
                                    .foregroundStyle(.detail)
                                    .monospacedDigit()
                            }
                        }
                    }
                }
                .padding(Theme.overviewEdge)
                .frame(maxWidth: 1080, alignment: .leading)
                .frame(maxWidth: .infinity, alignment: .leading)
            }
            .task(id: highlighted) {
                guard let target = highlighted, !target.isEmpty else { return }
                if !search.isEmpty, !filtered.contains(where: { $0.name == target }) {
                    search = ""
                }
                try? await Task.sleep(for: .milliseconds(80))
                guard !Task.isCancelled else { return }
                if reduceMotion {
                    scroll.scrollTo(target, anchor: .center)
                } else {
                    withAnimation(.easeOut(duration: 0.2)) {
                        scroll.scrollTo(target, anchor: .center)
                    }
                }
                focusedServer = target
            }
        }
    }

    private func rowView(for server: CatalogServerRow) -> some View {
        GlobalServerCard(
            server: server,
            isHighlighted: highlighted == server.name,
            isFocused: focusedServer == server.name,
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
        .focused($focusedServer, equals: server.name)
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
        let globalCount = store.servers.filter(\.isGlobal).count
        return "\(globalCount) on globally · \(total) \(total == 1 ? "server" : "servers")"
    }
}

/// Top summary card explaining Global servers and showing current counts at a glance.
private struct GlobalOverviewBanner: View {
    let globalCount: Int
    let availableCount: Int
    let blockedCount: Int

    @Environment(\.colorSchemeContrast) private var contrast

    var body: some View {
        SectionCard(padding: 20) {
            ViewThatFits(in: .horizontal) {
                HStack(alignment: .center, spacing: 16) {
                    intro
                    Spacer(minLength: 16)
                    metrics
                }
                VStack(alignment: .leading, spacing: 14) {
                    intro
                    metrics
                }
            }
        }
    }

    private var intro: some View {
        HStack(alignment: .top, spacing: 14) {
            ZStack {
                let shape = RoundedRectangle(cornerRadius: 12, style: .continuous)
                shape.fill(.brandWash)
                shape.strokeBorder(
                    contrast == .increased ? Theme.brand : Theme.brand.opacity(0.28),
                    lineWidth: contrast == .increased ? 1.5 : 1
                )
                Image(systemName: "globe")
                    .font(.system(size: 20, weight: .semibold))
                    .foregroundStyle(.brandInk)
            }
            .frame(width: 42, height: 42)
            .accessibilityHidden(true)

            VStack(alignment: .leading, spacing: 4) {
                Text("Global Servers")
                    .font(.heroHeadline)
                    .foregroundStyle(.primary)
                    .accessibilityAddTraits(.isHeader)
                Text("Turn a server on globally to share it across your agents without setting up each repository. Every switch previews exact config changes and creates a backup before applying.")
                    .font(.system(size: 13.5))
                    .foregroundStyle(.detail)
                    .fixedSize(horizontal: false, vertical: true)
            }
        }
    }

    private var metrics: some View {
        HStack(spacing: 10) {
            MetricPill(
                symbol: "checkmark.circle.fill",
                value: "\(globalCount)",
                label: "Global On",
                emphasized: globalCount > 0
            )
            MetricPill(
                symbol: "circle",
                value: "\(availableCount)",
                label: "Off",
                emphasized: false
            )
            if blockedCount > 0 {
                MetricPill(
                    symbol: "nosign",
                    value: "\(blockedCount)",
                    label: "Unsupported",
                    emphasized: false
                )
            }
        }
        .fixedSize(horizontal: true, vertical: false)
    }
}

private struct MetricPill: View {
    let symbol: String
    let value: String
    let label: String
    let emphasized: Bool

    @Environment(\.colorScheme) private var colorScheme
    @Environment(\.colorSchemeContrast) private var contrast

    var body: some View {
        HStack(spacing: 7) {
            Image(systemName: symbol)
                .font(.system(size: 13, weight: .semibold))
                .foregroundStyle(emphasized ? AnyShapeStyle(.brandInk) : AnyShapeStyle(.detail))
                .accessibilityHidden(true)
            VStack(alignment: .leading, spacing: 0) {
                Text(value)
                    .font(.system(size: 15, weight: .bold))
                    .monospacedDigit()
                    .foregroundStyle(.primary)
                Text(label)
                    .font(.system(size: 11.5, weight: .medium))
                    .foregroundStyle(.detail)
            }
        }
        .padding(.horizontal, 12)
        .padding(.vertical, 8)
        .background {
            let shape = RoundedRectangle(cornerRadius: 10, style: .continuous)
            ZStack {
                shape.fill(emphasized ? AnyShapeStyle(.brandWash) : AnyShapeStyle(.cardFill))
                shape.strokeBorder(
                    emphasized
                        ? (contrast == .increased ? Theme.brand : Theme.brand.opacity(0.32))
                        : CardBorderStyle.color(colorScheme: colorScheme, contrast: contrast),
                    lineWidth: contrast == .increased ? 1.5 : 1
                )
            }
        }
        .accessibilityElement(children: .combine)
    }
}

/// One server row card in the Global catalog, with wide hit areas, clear on/off controls, and explicit text states.
private struct GlobalServerCard: View {
    @Environment(AppStore.self) private var store
    @Environment(\.colorScheme) private var colorScheme
    @Environment(\.colorSchemeContrast) private var contrast

    let server: CatalogServerRow
    let isHighlighted: Bool
    let isFocused: Bool
    let onToggle: (Bool) -> Void
    let onEditAgents: () -> Void
    let onJumpToOwner: (String) -> Void

    @State private var isHovered = false

    private var blockReason: String? { server.globalBlockReason }
    private var isBlocked: Bool { blockReason != nil }
    private var isPending: Bool { store.isPending(.server(server.name)) }
    private var serverState: ServerState? { store.state(of: server) }
    private var keepersLine: String? { store.globalKeepersLine(for: server) }

    var body: some View {
        VStack(alignment: .leading, spacing: 10) {
            ViewThatFits(in: .horizontal) {
                HStack(alignment: .center, spacing: 14) {
                    identity
                    Spacer(minLength: 14)
                    controls
                }
                VStack(alignment: .leading, spacing: 12) {
                    identity
                    HStack {
                        Spacer(minLength: 0)
                        controls
                    }
                }
            }

            if let keepersLine {
                HStack(spacing: 7) {
                    Image(systemName: server.projectOn.isEmpty ? "checkmark.shield" : "folder.fill")
                        .font(.system(size: 12, weight: .medium))
                        .foregroundStyle(.detail)
                        .frame(width: 16, alignment: .center)
                        .accessibilityHidden(true)
                    Text(keepersLine)
                        .font(.system(size: 13))
                        .foregroundStyle(.detail)
                        .lineLimit(1)
                        .truncationMode(.tail)
                        .help(server.projectOn.isEmpty ? keepersLine : server.projectOn.joined(separator: ", "))
                }
                .padding(.leading, 50)
            }

            if let reason = blockReason {
                HStack(alignment: .firstTextBaseline, spacing: 8) {
                    Image(systemName: "exclamationmark.triangle.fill")
                        .font(.system(size: 12.5, weight: .semibold))
                        .foregroundStyle(StateGlyph.problem.color)
                        .accessibilityHidden(true)
                    Text(reason.asSentence)
                        .font(.system(size: 13))
                        .foregroundStyle(.detail)
                        .fixedSize(horizontal: false, vertical: true)
                }
                .padding(.horizontal, 12)
                .padding(.vertical, 8)
                .frame(maxWidth: .infinity, alignment: .leading)
                .background {
                    let shape = RoundedRectangle(cornerRadius: 8, style: .continuous)
                    ZStack {
                        shape.fill(StateGlyph.problem.surface(colorScheme: colorScheme, contrast: contrast))
                        shape.strokeBorder(
                            StateGlyph.problem.border(colorScheme: colorScheme, contrast: contrast),
                            lineWidth: contrast == .increased ? 1.5 : 1
                        )
                    }
                }
                .padding(.leading, 50)
            } else if let owner = server.coveredByOtherGlobal, !server.isGlobal {
                HStack(spacing: 8) {
                    Image(systemName: "globe")
                        .font(.system(size: 12, weight: .semibold))
                        .foregroundStyle(.brandInk)
                        .accessibilityHidden(true)
                    Text("Already covered globally by \(owner).")
                        .font(.system(size: 13))
                        .foregroundStyle(.detail)
                    Button("Show \(owner)") { onJumpToOwner(owner) }
                        .buttonStyle(.link)
                        .font(.system(size: 13, weight: .medium))
                }
                .padding(.leading, 50)
            }
        }
        .padding(.horizontal, 18)
        .padding(.vertical, 15)
        .frame(maxWidth: .infinity, alignment: .leading)
        .cardContainer(radius: Theme.cardRadius, tint: cardTint, isHovered: isHovered && !isBlocked)
        .overlay {
            if isHighlighted || isFocused {
                RoundedRectangle(cornerRadius: Theme.cardRadius, style: .continuous)
                    .strokeBorder(Theme.brand, lineWidth: contrast == .increased ? 2.5 : 2)
                    .allowsHitTesting(false)
            }
        }
        .onHover { isHovered = $0 }
        .contextMenu {
            if !isBlocked {
                if server.isGlobal {
                    Button("Edit Global Agents…", action: onEditAgents)
                    Button("Turn Off Globally…") { onToggle(false) }
                } else {
                    Button("Turn On Globally…") { onToggle(true) }
                }
                Divider()
            }
            if let owner = server.coveredByOtherGlobal {
                Button("Show \(owner) in Global") { onJumpToOwner(owner) }
            }
            Button("Show in Servers") { store.show(.servers(server.name)) }
            if store.canPause(server.name) {
                Button(server.pauseButton) { store.setPaused(!server.isPaused, server: server.name) }
                    .disabled(store.serviceObstacle != nil)
            }
        }
        .accessibilityElement(children: .contain)
        .accessibilityLabel(accessibilitySummary)
    }

    private var cardTint: StateGlyph? {
        if server.isGlobal, serverState?.glyph == .problem || serverState?.glyph == .critical {
            return serverState?.glyph
        }
        return nil
    }

    private var identity: some View {
        HStack(alignment: .center, spacing: 14) {
            ZStack {
                let shape = RoundedRectangle(cornerRadius: 10, style: .continuous)
                shape.fill(iconFill)
                shape.strokeBorder(iconBorder, lineWidth: contrast == .increased ? 1.5 : 1)
                Image(systemName: iconSymbol)
                    .font(.system(size: 16, weight: .semibold))
                    .foregroundStyle(iconForeground)
            }
            .frame(width: 36, height: 36)
            .accessibilityHidden(true)

            VStack(alignment: .leading, spacing: 4) {
                HStack(alignment: .center, spacing: 8) {
                    Text(server.name)
                        .font(.system(size: 15, weight: .semibold))
                        .foregroundStyle(isBlocked ? AnyShapeStyle(.detail) : AnyShapeStyle(.primary))
                        .lineLimit(1)
                        .truncationMode(.middle)
                        .help(server.name)

                    GlobalStatePill(
                        isGlobal: server.isGlobal,
                        isBlocked: isBlocked,
                        coveredByOther: server.coveredByOtherGlobal
                    )

                    if let serverState {
                        HStack(spacing: 4) {
                            if let glyph = serverState.glyph {
                                GlyphView(glyph: glyph, size: 12)
                            }
                            Text(serverState.shortWord)
                                .font(.system(size: 12, weight: .medium))
                                .foregroundStyle(.detail)
                        }
                        .help(serverState.word)
                    }
                }

                HStack(spacing: 8) {
                    Text(server.isRemote ? "Remote" : "Local")
                        .font(.system(size: 12.5, weight: .medium))
                        .foregroundStyle(.detail)

                    if server.isGlobal, !server.globalAgents.isEmpty {
                        Text("·")
                            .foregroundStyle(.detail)
                            .accessibilityHidden(true)
                        Text(server.globalAgents.map(Agent.name(of:)).inWords)
                            .font(.system(size: 12.5))
                            .foregroundStyle(.detail)
                            .lineLimit(1)
                            .truncationMode(.tail)
                    } else if !server.isGlobal, !isBlocked {
                        let suggested = store.initialGlobalAgents(for: server)
                        if !suggested.isEmpty {
                            Text("·")
                                .foregroundStyle(.detail)
                                .accessibilityHidden(true)
                            Text("Suggested: \(suggested.map(Agent.name(of:)).inWords)")
                                .font(.system(size: 12.5))
                                .foregroundStyle(.detail)
                                .lineLimit(1)
                                .truncationMode(.tail)
                        }
                    }
                }
            }
        }
    }

    private var controls: some View {
        HStack(spacing: 10) {
            if isPending {
                ProgressView()
                    .controlSize(.small)
                    .accessibilityLabel("Updating \(server.name)")
            }

            if server.isGlobal, !isBlocked {
                Button {
                    onEditAgents()
                } label: {
                    Label("Agents…", systemImage: "slider.horizontal.3")
                        .font(.system(size: 13, weight: .medium))
                }
                .buttonStyle(.bordered)
                .controlSize(.regular)
                .frame(minHeight: Theme.minHitHeight)
                .disabled(isPending)
                .help("Choose which agents get \(server.name) globally")
            }

            if isBlocked {
                Label("Blocked", systemImage: "nosign")
                    .font(.system(size: 13, weight: .medium))
                    .foregroundStyle(.detail)
                    .padding(.horizontal, 12)
                    .frame(minHeight: Theme.minHitHeight)
                    .background {
                        let shape = RoundedRectangle(cornerRadius: Theme.controlRadius, style: .continuous)
                        ZStack {
                            shape.fill(Color.primary.opacity(colorScheme == .dark ? 0.06 : 0.04))
                            shape.strokeBorder(.cardBorder, lineWidth: 1)
                        }
                    }
                    .help(blockReason ?? "Not available globally")
            } else {
                // Wide, accessible switch hit area that opens the preview/confirmation sheet before changing files.
                HStack(spacing: 10) {
                    Text(server.isGlobal ? "On" : "Off")
                        .font(.system(size: 13, weight: .semibold))
                        .foregroundStyle(server.isGlobal ? AnyShapeStyle(.brandInk) : AnyShapeStyle(.detail))
                        .frame(minWidth: 24, alignment: .trailing)
                        .accessibilityHidden(true)

                    let toggleBinding = Binding<Bool>(
                        get: { server.isGlobal },
                        set: { newValue in
                            guard newValue != server.isGlobal else { return }
                            onToggle(newValue)
                        }
                    )
                    Toggle("Global \(server.name)", isOn: toggleBinding)
                        .toggleStyle(.switch)
                        .controlSize(.regular)
                        .hidesLabel(isOn: toggleBinding)
                        .disabled(isPending)
                        .accessibilityValue(server.isGlobal ? "On globally" : "Off")
                        .accessibilityHint("Opens preview sheet to confirm changes")
                }
                .padding(.horizontal, 12)
                .frame(minHeight: 38)
                .background {
                    let shape = RoundedRectangle(cornerRadius: Theme.controlRadius, style: .continuous)
                    ZStack {
                        shape.fill(server.isGlobal ? AnyShapeStyle(.brandWash) : AnyShapeStyle(Color.primary.opacity(colorScheme == .dark ? 0.05 : 0.03)))
                        shape.strokeBorder(
                            server.isGlobal
                                ? (contrast == .increased ? Theme.brand : Theme.brand.opacity(0.32))
                                : CardBorderStyle.color(colorScheme: colorScheme, contrast: contrast),
                            lineWidth: contrast == .increased ? 1.5 : 1
                        )
                    }
                }
                .contentShape(RoundedRectangle(cornerRadius: Theme.controlRadius, style: .continuous))
                .onTapGesture {
                    guard !isPending else { return }
                    onToggle(!server.isGlobal)
                }
            }
        }
    }

    private var iconSymbol: String {
        if server.isGlobal { return "globe" }
        if isBlocked { return "nosign" }
        return server.isRemote ? "cloud" : "terminal"
    }

    private var iconFill: AnyShapeStyle {
        if server.isGlobal { return AnyShapeStyle(.brandWash) }
        return AnyShapeStyle(Color.primary.opacity(colorScheme == .dark ? 0.07 : 0.04))
    }

    private var iconBorder: Color {
        if server.isGlobal {
            return contrast == .increased ? Theme.brand : Theme.brand.opacity(0.32)
        }
        return CardBorderStyle.color(colorScheme: colorScheme, contrast: contrast)
    }

    private var iconForeground: AnyShapeStyle {
        if server.isGlobal { return AnyShapeStyle(.brandInk) }
        return AnyShapeStyle(.detail)
    }

    private var accessibilitySummary: String {
        var parts = [server.name]
        if server.isGlobal {
            parts.append("On globally")
            if !server.globalAgents.isEmpty {
                parts.append("for \(server.globalAgents.map(Agent.name(of:)).inWords)")
            }
        } else if let blockReason {
            parts.append("Unsupported globally: \(blockReason)")
        } else {
            parts.append("Off globally")
        }
        if let keepersLine { parts.append(keepersLine) }
        return parts.joined(separator: ", ")
    }
}

private struct GlobalStatePill: View {
    let isGlobal: Bool
    let isBlocked: Bool
    let coveredByOther: String?

    @Environment(\.colorScheme) private var colorScheme
    @Environment(\.colorSchemeContrast) private var contrast

    var body: some View {
        let content: (symbol: String, text: String, foreground: AnyShapeStyle, fill: AnyShapeStyle, border: Color) = {
            if isGlobal {
                return (
                    "checkmark.circle.fill",
                    "On Globally",
                    AnyShapeStyle(.brandInk),
                    AnyShapeStyle(.brandWash),
                    contrast == .increased ? Theme.brand : Theme.brand.opacity(0.35)
                )
            }
            if isBlocked {
                return (
                    "nosign",
                    "Unsupported",
                    AnyShapeStyle(.detail),
                    AnyShapeStyle(Color.primary.opacity(colorScheme == .dark ? 0.08 : 0.05)),
                    CardBorderStyle.color(colorScheme: colorScheme, contrast: contrast)
                )
            }
            if let coveredByOther {
                return (
                    "globe",
                    "Via \(coveredByOther)",
                    AnyShapeStyle(.brandInk),
                    AnyShapeStyle(.brandWash),
                    contrast == .increased ? Theme.brand : Theme.brand.opacity(0.30)
                )
            }
            return (
                "circle",
                "Off",
                AnyShapeStyle(.detail),
                AnyShapeStyle(Color.primary.opacity(colorScheme == .dark ? 0.06 : 0.04)),
                CardBorderStyle.color(colorScheme: colorScheme, contrast: contrast)
            )
        }()

        HStack(spacing: 4) {
            Image(systemName: content.symbol)
                .font(.system(size: 10.5, weight: .semibold))
                .accessibilityHidden(true)
            Text(content.text)
                .font(.system(size: 11.5, weight: .semibold))
        }
        .foregroundStyle(content.foreground)
        .padding(.horizontal, 8)
        .padding(.vertical, 3)
        .background {
            ZStack {
                Capsule().fill(content.fill)
                Capsule().strokeBorder(content.border, lineWidth: contrast == .increased ? 1.25 : 1)
            }
        }
        .fixedSize()
    }
}
