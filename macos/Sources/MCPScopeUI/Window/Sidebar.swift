import MCPScopeCore
import SwiftUI

/// The places of the window. Repositories stand here by name, because they are what people look for.
struct Sidebar: View {
    @Environment(AppStore.self) private var store
    @State private var isDropTarget = false

    fileprivate enum Item: Hashable {
        case section(Route.Section)
        case repo(String)
    }

    var body: some View {
        // Not an inset of the list: a long list would shine through the line.
        VStack(spacing: 0) {
            ScrollViewReader { list in
                List(selection: selection) {
                    SidebarRepositories()
                    Section {
                        place(.overview, "gauge.with.dots.needle.50percent", problems: store.overviewProblemCount)
                        place(.servers, "server.rack")
                        place(.activity, "list.bullet.rectangle")
                    } header: {
                        Text("MCPScope").foregroundStyle(SidebarDetail())
                    }
                    Section {
                        place(.connect, "plus.circle")
                        place(.health, "stethoscope")
                        place(.backups, "clock.arrow.circlepath")
                    } header: {
                        Text("Setup").foregroundStyle(SidebarDetail())
                    }
                }
                // The panel, a link or a button can open a place that a long list does not show now. In a new window the
                // list has no size yet. Without the wait it would scroll away from a place that it shows anyway.
                .task(id: selection.wrappedValue) {
                    try? await Task.sleep(for: .milliseconds(100))
                    if !Task.isCancelled, let place = selection.wrappedValue { list.scrollTo(place) }
                }
            }
            ServiceLine()
        }
        // The number beside the Overview and the signs of the repositories are about the config files too. These pages look
        // at the files themselves. Beside any other page nobody else does.
        .loadsResults { if ![.overview, .repos, .health].contains(store.section) { store.loadConfigFiles() } }
        // The whole sidebar takes a folder. Nobody has to hit the section.
        .dropDestination(for: URL.self) { items, _ in
            guard store.scan(dropped: items) else { return false }
            store.show(.connect)
            return true
        } isTargeted: { isDropTarget = $0 }
        .overlay {
            if isDropTarget {
                RoundedRectangle(cornerRadius: 10).strokeBorder(.tint, lineWidth: 2).padding([.horizontal, .bottom], 5).allowsHitTesting(false)
            }
        }
    }

    /// `isPlace` goes around the badge. Below a badge the list does not find the tag of a row, and never draws the row as
    /// the selected one.
    private func place(_ section: Route.Section, _ symbol: String, problems: Int = 0) -> some View {
        Label(section.title, systemImage: symbol)
            .badge(problems == 0 ? nil : Text("\(problems)").foregroundStyle(SidebarDetail()))
            .accessibilityValue(problems == 0 ? "" : "\(problems) \(problems == 1 ? "problem" : "problems")")
            .isPlace(.section(section))
    }

    private var selection: Binding<Item?> {
        Binding {
            if case let .repos(slug) = store.route { return store.shownRepo(slug).map { .repo($0.slug) } }
            return .section(store.section)
        } set: { item in
            switch item {
            case let .section(section): store.section = section
            case let .repo(slug): store.route = .repos(slug)
            case nil: break
            }
        }
    }
}

private extension View {
    /// A row that opens this place, and that the list can scroll to.
    func isPlace(_ item: Sidebar.Item) -> some View { labelStyle(PlaceStyle()).tag(item).id(item) }
}

/// The colour of all text here that is no name of a place. The system's own colour for titles is hard to read.
private struct SidebarDetail: ShapeStyle {
    func resolve(in environment: EnvironmentValues) -> Color {
        // In a window behind another one the names are dim, and nothing beside them should be brighter.
        environment.appearsActive ? DetailStyle().resolve(in: environment) : .secondary
    }
}

/// The name and the icon of a place. With Increase Contrast in dark mode the system writes the name of the selected place
/// in a light blue on blue, so there it is white.
private struct PlaceStyle: LabelStyle {
    @Environment(\.backgroundProminence) private var prominence

    func makeBody(configuration: Configuration) -> some View {
        Label { inWhite(configuration.title) } icon: { inWhite(configuration.icon) }
    }

    /// All other rows keep the colours of the system: a blue icon, and dim names in a window behind another one.
    @ViewBuilder
    private func inWhite(_ part: some View) -> some View {
        if prominence == .increased { part.foregroundStyle(.white) } else { part }
    }
}

private struct SidebarRepositories: View {
    @Environment(AppStore.self) private var store
    @Environment(\.accessibilityReduceMotion) private var reduceMotion

    var body: some View {
        Section {
            if isOpen {
                ForEach(store.reposByName) { repo in
                    SidebarRepository(repo: repo).isPlace(.repo(repo.slug))
                }
            }
            if store.isFirstStart {
                // It starts where the icons of the rows start.
                Text("Drop a folder here").foregroundStyle(SidebarDetail()).padding(.leading, 4).selectionDisabled()
            }
        } header: {
            HStack(spacing: 4) {
                Group { if canClose { title } else { Text(Route.Section.repos.title) } }.foregroundStyle(SidebarDetail())
                Spacer(minLength: 0)
                Button("Connect Repository…", systemImage: "plus") { store.chooseFolder() }
                    .labelStyle(.iconOnly).buttonStyle(.borderless).help("Connect a repository")
                    // The header is wider than the rows. This is where their glyphs stand.
                    .padding(.trailing, 15)
            }
        }
    }

    /// A short list is always open. A long one can be closed, so that Setup comes nearer.
    private var canClose: Bool { store.repos.count > 6 }
    private var isOpen: Bool { !canClose || store.preferences.showsRepositories }

    /// Not `Section(isExpanded:)`: its chevron would stand on the plus button, and only while the pointer is there.
    private var title: some View {
        Button {
            withAnimation(reduceMotion ? nil : .easeOut(duration: 0.2)) { store.preferences.showsRepositories.toggle() }
        } label: {
            HStack(spacing: 5) {
                Text(Route.Section.repos.title)
                Image(systemName: "chevron.right")
                    .font(.system(size: 8, weight: .bold))
                    .rotationEffect(.degrees(isOpen ? 90 : 0))
                    .accessibilityHidden(true)
                // A closed list must not hide a problem.
                if !isOpen, let glyph = store.mostSevereGlyph { GlyphView(glyph: glyph, size: 11) }
            }
            .contentShape(Rectangle())
        }
        .buttonStyle(.plain)
        .help(isOpen ? "Hide the repositories" : "Show the repositories")
        .accessibilityValue(isOpen ? "Expanded" : "Collapsed")
    }
}

private struct SidebarRepository: View {
    @Environment(AppStore.self) private var store
    let repo: RepoRow

    var body: some View {
        HStack(spacing: 4) {
            Label(repo.slug, systemImage: "folder").lineLimit(1).truncationMode(.middle)
            Spacer(minLength: 0)
            if let glyph = store.glyph(of: repo) {
                GlyphView(glyph: glyph, size: 12)
            } else if repo.hasSwitches {
                Text("\(store.enabledCount(in: repo)) on").font(.detail).monospacedDigit().foregroundStyle(SidebarDetail())
            } else if repo.isReadOnly {
                Image(systemName: "lock").accessibilityLabel("Read only")
            }
        }
        .accessibilityElement(children: .combine)
        .help("\(repo.slug)\n\(repo.shortPath)")
        .contextMenu {
            RepositoryFolderItems(store: store, repo: repo)
            if !repo.isReadOnly, !repo.isMissing { TestConnectionsButton(store: store, repo: repo) }
            Divider()
            Button("Disconnect…") { store.askToDisconnect(repo.slug, removingFiles: false) }.disabled(store.isPending(.repo(repo.slug)))
        }
    }
}

/// The state of the service at the foot of the sidebar.
private struct ServiceLine: View {
    @Environment(AppStore.self) private var store

    var body: some View {
        let line = store.serviceLine
        Button { store.section = .health } label: {
            HStack(spacing: 6) {
                // The symbols are not equally wide, and the text must not move.
                GlyphView(glyph: line.glyph, size: 12).frame(width: 14).accessibilityHidden(true)
                Text(line.text).font(.detail).foregroundStyle(SidebarDetail())
                Spacer(minLength: 0)
            }
            .padding(.horizontal, 16)
            .padding(.vertical, 10)
            .contentShape(Rectangle())
        }
        .buttonStyle(.plain)
        .help(line.help)
    }
}
