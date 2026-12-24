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
            List(selection: selection) {
                Label("Overview", systemImage: "gauge.with.dots.needle.50percent")
                    .badge(badge).accessibilityValue(problems == 0 ? "" : "\(problems) \(problems == 1 ? "problem" : "problems")")
                    .tag(Item.section(.overview))
                Label("Servers", systemImage: "server.rack").tag(Item.section(.servers))
                Label("Activity", systemImage: "list.bullet.rectangle").tag(Item.section(.activity))
                SidebarRepositories()
                Section {
                    Label("Connect", systemImage: "plus.circle").tag(Item.section(.connect))
                    Label("Health", systemImage: "stethoscope").tag(Item.section(.health))
                    Label("Backups", systemImage: "clock.arrow.circlepath").tag(Item.section(.backups))
                } header: {
                    Text("Setup").foregroundStyle(SidebarDetail())
                }
            }
            ServiceLine()
        }
        // The whole sidebar takes a folder. Nobody has to hit the section.
        .dropDestination(for: URL.self) { items, _ in
            guard let folder = items.first(where: \.isFolder) else { return false }
            store.show(.connect)
            store.scan(folder: folder)
            return true
        } isTargeted: { isDropTarget = $0 }
        .overlay {
            if isDropTarget {
                RoundedRectangle(cornerRadius: 10).strokeBorder(.tint, lineWidth: 2).padding([.horizontal, .bottom], 5).allowsHitTesting(false)
            }
        }
    }

    private var problems: Int {
        store.attention.filter { $0.severity != .info }.count
    }

    private var badge: Text? {
        problems == 0 ? nil : Text("\(problems)").foregroundStyle(SidebarDetail())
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

/// The colour of all text here that is no name of a place. The system's own colour for titles is hard to read.
private struct SidebarDetail: ShapeStyle {
    func resolve(in environment: EnvironmentValues) -> Color {
        if environment.backgroundProminence == .increased { return .white }
        // In a window behind another one the names are dim, and nothing beside them should be brighter.
        return environment.appearsActive ? .detail : .secondary
    }
}

private struct SidebarRepositories: View {
    @Environment(AppStore.self) private var store
    @Environment(\.accessibilityReduceMotion) private var reduceMotion

    var body: some View {
        Section {
            if isOpen {
                ForEach(store.reposByName) { repo in
                    SidebarRepository(repo: repo).tag(Sidebar.Item.repo(repo.slug))
                }
            }
            if store.repos.isEmpty, store.snapshot != nil {
                // It starts where the icons of the rows start.
                Text("Drop a folder here").foregroundStyle(SidebarDetail()).padding(.leading, 4).selectionDisabled()
            }
        } header: {
            HStack(spacing: 4) {
                Group { if canClose { title } else { Text("Repositories") } }.foregroundStyle(SidebarDetail())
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
                Text("Repositories")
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
            if let glyph = store.glyph(of: repo) { GlyphView(glyph: glyph, size: 12) }
        }
        .accessibilityElement(children: .combine)
        .help("\(repo.slug)\n\(repo.shortPath)")
        .contextMenu {
            RepositoryFolderItems(store: store, repo: repo)
            if !repo.isReadOnly, !repo.isMissing { TestConnectionsButton(store: store, repo: repo) }
            Divider()
            Button("Disconnect…") { store.askToDisconnect(repo.slug, removingFiles: false) }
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
        .help("Show Health")
    }
}

private extension URL {
    var isFolder: Bool { (try? resourceValues(forKeys: [.isDirectoryKey]).isDirectory) == true }
}
