import MCPScopeCore
import SwiftUI

/// Purposeful grouped navigation rail for the main window.
/// Built around declarative destination arrays so new sections slot in cleanly with matching hit areas,
/// icons, badges, contrast and scroll behavior.
struct Sidebar: View {
    @Environment(AppStore.self) private var store
    @State private var isDropTarget = false

    fileprivate enum Item: Hashable {
        case section(Route.Section)
        case repo(String)
    }

    fileprivate struct Destination: Identifiable {
        let section: Route.Section
        let symbol: String
        var problems: Int = 0
        var id: Route.Section { section }
    }

    private var primaryDestinations: [Destination] {
        [
            Destination(section: .overview, symbol: "gauge.with.dots.needle.50percent", problems: store.overviewProblemCount),
            Destination(section: .global, symbol: "globe"),
            Destination(section: .servers, symbol: "server.rack"),
            Destination(section: .activity, symbol: "list.bullet.rectangle"),
        ]
    }

    private var setupDestinations: [Destination] {
        [
            Destination(section: .connect, symbol: "plus.circle"),
            Destination(section: .health, symbol: "stethoscope"),
            Destination(section: .backups, symbol: "clock.arrow.circlepath"),
        ]
    }

    var body: some View {
        VStack(spacing: 0) {
            SidebarBrandHeader()
            Divider().opacity(0.6)
            ScrollViewReader { scroll in
                ScrollView {
                    VStack(alignment: .leading, spacing: 18) {
                        RailGroup(title: "Workspace") {
                            ForEach(primaryDestinations) { destination in
                                sectionRow(destination)
                            }
                        }

                        SidebarRepositories(selectedItem: selectedItem)

                        RailGroup(title: "Setup") {
                            ForEach(setupDestinations) { destination in
                                sectionRow(destination)
                            }
                        }
                    }
                    .padding(.horizontal, 10)
                    .padding(.vertical, 12)
                }
                .scrollIndicators(.automatic)
                // The panel, a link or a button can open a place that a long list does not show now. In a new window the
                // scroll view has no size yet. Without the wait it would scroll away from a place that it shows anyway.
                .task(id: selectedItem) {
                    try? await Task.sleep(for: .milliseconds(100))
                    if !Task.isCancelled, let place = selectedItem {
                        scroll.scrollTo(place, anchor: .center)
                    }
                }
            }
            Divider().opacity(0.6)
            ServiceLine(isSelected: selectedItem == .section(.health))
        }
        .background(.railBackground)
        // The number beside the Overview and the signs of the repositories are about the config files too. These pages look
        // at the files themselves. Beside any other page nobody else does.
        .loadsResults { if ![.overview, .repos, .health].contains(store.section) { store.loadConfigFiles() } }
        // The whole rail takes a folder. Nobody has to hit the repositories section.
        .dropDestination(for: URL.self) { items, _ in
            guard store.scan(dropped: items) else { return false }
            store.show(.connect)
            return true
        } isTargeted: { isDropTarget = $0 }
        .overlay {
            if isDropTarget {
                RoundedRectangle(cornerRadius: 12, style: .continuous)
                    .strokeBorder(Theme.brand, lineWidth: 2.5)
                    .background(
                        RoundedRectangle(cornerRadius: 12, style: .continuous)
                            .fill(.brandWash)
                    )
                    .padding(6)
                    .allowsHitTesting(false)
            }
        }
    }

    private func sectionRow(_ destination: Destination) -> some View {
        let item = Item.section(destination.section)
        return RailRow(
            title: destination.section.title,
            symbol: destination.symbol,
            isSelected: selectedItem == item,
            badge: destination.problems
        ) {
            store.section = destination.section
        }
        .accessibilityValue(
            destination.problems == 0 ? "" : "\(destination.problems) \(destination.problems == 1 ? "problem" : "problems")"
        )
        .id(item)
    }

    private var selectedItem: Item? {
        if case let .repos(slug) = store.route {
            return store.shownRepo(slug).map { .repo($0.slug) }
        }
        return .section(store.section)
    }
}

/// Crafted brand lockup at the top of the navigation rail.
private struct SidebarBrandHeader: View {
    @Environment(AppStore.self) private var store

    var body: some View {
        HStack(spacing: 10) {
            BrandMark(size: 28)
            VStack(alignment: .leading, spacing: 1) {
                Text("MCPScope")
                    .font(.system(size: 14.5, weight: .bold))
                    .foregroundStyle(.primary)
                    .lineLimit(1)
                Text(subtitle)
                    .font(.system(size: 11.5, weight: .medium))
                    .foregroundStyle(SidebarDetail())
                    .lineLimit(1)
            }
            Spacer(minLength: 0)
        }
        .padding(.horizontal, 14)
        .padding(.top, 8)
        .padding(.bottom, 12)
        .accessibilityElement(children: .combine)
    }

    private var subtitle: String {
        let count = store.repos.count
        if count == 0 { return "MCP Switchboard" }
        return "\(count) \(count == 1 ? "repository" : "repositories")"
    }
}

/// A labelled group of navigation rows inside the rail.
private struct RailGroup<Content: View, HeaderAside: View>: View {
    let title: String
    @ViewBuilder let content: Content
    @ViewBuilder let headerAside: HeaderAside

    init(
        title: String,
        @ViewBuilder content: () -> Content,
        @ViewBuilder headerAside: () -> HeaderAside = { EmptyView() }
    ) {
        self.title = title
        self.content = content()
        self.headerAside = headerAside()
    }

    var body: some View {
        VStack(alignment: .leading, spacing: 4) {
            HStack(spacing: 6) {
                Text(title.uppercased())
                    .font(.navGroup)
                    .tracking(0.6)
                    .foregroundStyle(SidebarDetail())
                    .accessibilityAddTraits(.isHeader)
                Spacer(minLength: 4)
                headerAside
            }
            .padding(.horizontal, 10)
            .padding(.bottom, 2)

            VStack(alignment: .leading, spacing: 2) {
                content
            }
        }
    }
}

/// Generous, high-contrast navigation rail button with leading accent indicator, icon, label and optional trailing badge or glyph.
private struct RailRow: View {
    let title: String
    let symbol: String
    let isSelected: Bool
    var badge: Int = 0
    var glyph: StateGlyph? = nil
    var truncatesMiddle: Bool = false
    let action: () -> Void

    @State private var isHovered = false
    @Environment(\.appearsActive) private var appearsActive
    @Environment(\.colorScheme) private var colorScheme
    @Environment(\.colorSchemeContrast) private var contrast

    private var usesSolidSelection: Bool {
        isSelected && appearsActive && contrast == .increased
    }

    var body: some View {
        Button(action: action) {
            HStack(spacing: 10) {
                Image(systemName: symbol)
                    .font(.system(size: 14, weight: isSelected ? .semibold : .medium))
                    .foregroundStyle(iconColor)
                    .frame(width: 20, alignment: .center)
                    .accessibilityHidden(true)

                Text(title)
                    .font(isSelected ? .system(size: 13.5, weight: .semibold) : .navItem)
                    .foregroundStyle(textColor)
                    .lineLimit(1)
                    .truncationMode(truncatesMiddle ? .middle : .tail)

                Spacer(minLength: 6)

                if badge > 0 {
                    ProblemBadge(count: badge, isOverSolid: usesSolidSelection)
                } else if let glyph {
                    GlyphView(glyph: glyph, size: 13)
                        .environment(\.backgroundProminence, usesSolidSelection ? .increased : .standard)
                        .accessibilityHidden(true)
                }
            }
            .padding(.horizontal, 10)
            .frame(maxWidth: .infinity, minHeight: Theme.railRowHeight, alignment: .leading)
            .background { rowBackground }
            .overlay(alignment: .leading) {
                if isSelected && !usesSolidSelection {
                    Capsule()
                        .fill(appearsActive ? Theme.brand : Color.secondary.opacity(0.6))
                        .frame(width: 3, height: 18)
                        .padding(.leading, 2)
                }
            }
            .contentShape(RoundedRectangle(cornerRadius: 9, style: .continuous))
        }
        .buttonStyle(.plain)
        .onHover { isHovered = $0 }
        .accessibilityAddTraits(isSelected ? .isSelected : [])
    }

    @ViewBuilder
    private var rowBackground: some View {
        let shape = RoundedRectangle(cornerRadius: 9, style: .continuous)
        if usesSolidSelection {
            shape
                .fill(Theme.brand)
                .strokeBorder(colorScheme == .dark ? Color.white.opacity(0.45) : Color.black.opacity(0.25), lineWidth: 1)
        } else if isSelected {
            shape
                .fill(appearsActive ? AnyShapeStyle(.brandWash) : AnyShapeStyle(Color.primary.opacity(0.08)))
                .strokeBorder(
                    appearsActive
                        ? Theme.brand.opacity(colorScheme == .dark ? 0.35 : 0.25)
                        : Color.clear,
                    lineWidth: 1
                )
        } else if isHovered {
            shape
                .fill(.cardHoverFill)
                .strokeBorder(contrast == .increased ? Theme.brand : Color.clear, lineWidth: 1)
        }
    }

    private var iconColor: AnyShapeStyle {
        if usesSolidSelection { return AnyShapeStyle(Color.white) }
        if isSelected {
            return appearsActive ? AnyShapeStyle(.brandInk) : AnyShapeStyle(.primary)
        }
        return appearsActive ? AnyShapeStyle(.detail) : AnyShapeStyle(.secondary)
    }

    private var textColor: AnyShapeStyle {
        if usesSolidSelection { return AnyShapeStyle(Color.white) }
        if !appearsActive { return AnyShapeStyle(.secondary) }
        return AnyShapeStyle(.primary)
    }
}

/// High-contrast numeric pill for problems needing attention.
private struct ProblemBadge: View {
    let count: Int
    let isOverSolid: Bool
    @Environment(\.colorScheme) private var colorScheme
    @Environment(\.colorSchemeContrast) private var contrast

    var body: some View {
        Text("\(count)")
            .font(.system(size: 11.5, weight: .bold))
            .monospacedDigit()
            .foregroundStyle(isOverSolid ? Theme.brand : (colorScheme == .dark ? .black : .white))
            .padding(.horizontal, 7)
            .padding(.vertical, 2)
            .background {
                Capsule()
                    .fill(isOverSolid ? Color.white : StateGlyph.problem.color)
                    .strokeBorder(
                        contrast == .increased
                            ? (colorScheme == .dark ? Color.white.opacity(0.6) : Color.black.opacity(0.3))
                            : Color.clear,
                        lineWidth: 1
                    )
            }
            .accessibilityHidden(true)
    }
}

/// The colour of rail text that is not a primary destination name.
private struct SidebarDetail: ShapeStyle {
    func resolve(in environment: EnvironmentValues) -> Color {
        // In a window behind another one the names are dim, and nothing beside them should be brighter.
        environment.appearsActive ? DetailStyle().resolve(in: environment) : .secondary
    }
}

private struct SidebarRepositories: View {
    @Environment(AppStore.self) private var store
    @Environment(\.accessibilityReduceMotion) private var reduceMotion
    let selectedItem: Sidebar.Item?
    @State private var isAddHovered = false

    var body: some View {
        VStack(alignment: .leading, spacing: 4) {
            HStack(spacing: 6) {
                Group {
                    if canClose {
                        collapseButton
                    } else {
                        Text(Route.Section.repos.title.uppercased())
                            .font(.navGroup)
                            .tracking(0.6)
                            .foregroundStyle(SidebarDetail())
                            .accessibilityAddTraits(.isHeader)
                    }
                }
                Spacer(minLength: 4)
                Button {
                    store.chooseFolder()
                } label: {
                    Image(systemName: "plus")
                        .font(.system(size: 12, weight: .semibold))
                        .foregroundStyle(isAddHovered ? AnyShapeStyle(.brandInk) : AnyShapeStyle(SidebarDetail()))
                        .frame(width: 26, height: 26)
                        .background {
                            RoundedRectangle(cornerRadius: 6, style: .continuous)
                                .fill(isAddHovered ? AnyShapeStyle(.brandWash) : AnyShapeStyle(Color.clear))
                        }
                        .contentShape(RoundedRectangle(cornerRadius: 6, style: .continuous))
                }
                .buttonStyle(.plain)
                .onHover { isAddHovered = $0 }
                .accessibilityLabel("Connect Repository…")
                .help("Connect a repository")
            }
            .padding(.leading, 10)
            .padding(.trailing, 4)

            if isOpen {
                VStack(alignment: .leading, spacing: 2) {
                    ForEach(store.reposByName) { repo in
                        let item = Sidebar.Item.repo(repo.slug)
                        SidebarRepository(repo: repo, isSelected: selectedItem == item)
                            .id(item)
                    }
                }
            }

            if store.isFirstStart {
                FirstStartDropHint()
            }
        }
    }

    /// A short list is always open. A long one can be closed, so that Setup comes nearer.
    private var canClose: Bool { store.repos.count > 6 }
    private var isOpen: Bool { !canClose || store.preferences.showsRepositories }

    private var collapseButton: some View {
        Button {
            withAnimation(reduceMotion ? nil : .easeOut(duration: 0.2)) {
                store.preferences.showsRepositories.toggle()
            }
        } label: {
            HStack(spacing: 5) {
                Text(Route.Section.repos.title.uppercased())
                    .font(.navGroup)
                    .tracking(0.6)
                Image(systemName: "chevron.right")
                    .font(.system(size: 9, weight: .bold))
                    .rotationEffect(.degrees(isOpen ? 90 : 0))
                    .accessibilityHidden(true)
                // A closed list must not hide a problem.
                if !isOpen, let glyph = store.mostSevereGlyph {
                    GlyphView(glyph: glyph, size: 11)
                }
            }
            .foregroundStyle(SidebarDetail())
            .padding(.vertical, 3)
            .contentShape(Rectangle())
        }
        .buttonStyle(.plain)
        .help(isOpen ? "Hide the repositories" : "Show the repositories")
        .accessibilityValue(isOpen ? "Expanded" : "Collapsed")
    }
}

private struct FirstStartDropHint: View {
    @Environment(AppStore.self) private var store
    @Environment(\.colorSchemeContrast) private var contrast
    @State private var isHovered = false

    var body: some View {
        Button {
            store.chooseFolder()
        } label: {
            HStack(spacing: 8) {
                Image(systemName: "folder.badge.plus")
                    .font(.system(size: 14, weight: .medium))
                    .foregroundStyle(.brandInk)
                    .accessibilityHidden(true)
                Text("Drop a folder here")
                    .font(.system(size: 12.5, weight: .medium))
                    .foregroundStyle(SidebarDetail())
                Spacer(minLength: 0)
            }
            .padding(.horizontal, 10)
            .padding(.vertical, 10)
            .background {
                let shape = RoundedRectangle(cornerRadius: 9, style: .continuous)
                ZStack {
                    shape.fill(isHovered ? AnyShapeStyle(.brandWash) : AnyShapeStyle(Color.clear))
                    shape.strokeBorder(
                        isHovered || contrast == .increased ? Theme.brand : Color.secondary.opacity(0.4),
                        style: StrokeStyle(lineWidth: contrast == .increased ? 1.5 : 1, dash: [4, 3])
                    )
                }
            }
            .contentShape(RoundedRectangle(cornerRadius: 9, style: .continuous))
        }
        .buttonStyle(.plain)
        .onHover { isHovered = $0 }
        .padding(.horizontal, 2)
        .padding(.top, 2)
        .help("Drop a folder or click to connect a repository")
    }
}

private struct SidebarRepository: View {
    @Environment(AppStore.self) private var store
    let repo: RepoRow
    let isSelected: Bool

    private var symbol: String {
        if repo.isMissing { return "folder.badge.questionmark" }
        return isSelected ? "folder.fill" : "folder"
    }

    var body: some View {
        RailRow(
            title: repo.slug,
            symbol: symbol,
            isSelected: isSelected,
            glyph: store.glyph(of: repo),
            truncatesMiddle: true
        ) {
            store.route = .repos(repo.slug)
        }
        .accessibilityValue(store.glyph(of: repo)?.label ?? "")
        .help("\(repo.slug)\n\(repo.shortPath)")
        .contextMenu {
            RepositoryFolderItems(store: store, repo: repo)
            if !repo.isReadOnly, !repo.isMissing { TestConnectionsButton(store: store, repo: repo) }
            Divider()
            Button("Disconnect…") { store.askToDisconnect(repo.slug, removingFiles: false) }
                .disabled(store.isPending(.repo(repo.slug)))
        }
    }
}

/// The state of the service pinned at the foot of the navigation rail.
private struct ServiceLine: View {
    @Environment(AppStore.self) private var store
    @Environment(\.colorScheme) private var colorScheme
    @Environment(\.colorSchemeContrast) private var contrast
    let isSelected: Bool
    @State private var isHovered = false

    var body: some View {
        let line = store.serviceLine
        let needsAttention = line.glyph == .problem || line.glyph == .critical
        Button { store.section = .health } label: {
            HStack(spacing: 8) {
                // The symbols are not equally wide, and the text must not move.
                GlyphView(glyph: line.glyph, size: 14)
                    .frame(width: 18)
                    .accessibilityHidden(true)
                Text(line.text)
                    .font(.system(size: 12.5, weight: .medium))
                    .foregroundStyle(needsAttention ? AnyShapeStyle(.primary) : AnyShapeStyle(SidebarDetail()))
                    .lineLimit(1)
                Spacer(minLength: 4)
                Image(systemName: "chevron.right")
                    .font(.system(size: 10, weight: .semibold))
                    .foregroundStyle(SidebarDetail())
                    .opacity(isHovered || isSelected || contrast == .increased ? 0.9 : 0.45)
                    .accessibilityHidden(true)
            }
            .padding(.horizontal, 12)
            .frame(maxWidth: .infinity, minHeight: 40, alignment: .leading)
            .background {
                RoundedRectangle(cornerRadius: 9, style: .continuous)
                    .fill(backgroundFill(glyph: line.glyph, needsAttention: needsAttention))
                    .strokeBorder(
                        borderColor(glyph: line.glyph, needsAttention: needsAttention),
                        lineWidth: contrast == .increased ? 1.5 : 1
                    )
            }
            .contentShape(RoundedRectangle(cornerRadius: 9, style: .continuous))
        }
        .buttonStyle(.plain)
        .onHover { isHovered = $0 }
        .padding(.horizontal, 10)
        .padding(.vertical, 8)
        .help(line.help)
    }

    private func backgroundFill(glyph: StateGlyph, needsAttention: Bool) -> AnyShapeStyle {
        if needsAttention {
            return AnyShapeStyle(glyph.surface(colorScheme: colorScheme, contrast: contrast))
        }
        if isHovered || isSelected {
            return AnyShapeStyle(.cardHoverFill)
        }
        return AnyShapeStyle(CardFillStyle().opacity(0.65))
    }

    private func borderColor(glyph: StateGlyph, needsAttention: Bool) -> Color {
        if needsAttention {
            return glyph.border(colorScheme: colorScheme, contrast: contrast)
        }
        if isHovered || isSelected {
            return contrast == .increased ? Theme.brand : Theme.brand.opacity(0.35)
        }
        return CardBorderStyle.color(colorScheme: colorScheme, contrast: contrast)
    }
}
