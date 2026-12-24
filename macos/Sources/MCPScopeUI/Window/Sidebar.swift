import MCPScopeCore
import SwiftUI

/// The places of the window. Repositories stand here by name, because they are what people look for.
struct Sidebar: View {
    @Environment(AppStore.self) private var store

    private enum Item: Hashable {
        case section(Route.Section)
        case repo(String)
    }

    var body: some View {
        List(selection: selection) {
            Label("Overview", systemImage: "gauge.with.dots.needle.50percent")
                .badge(problems).tag(Item.section(.overview))
            Label("Servers", systemImage: "server.rack").tag(Item.section(.servers))
            Label("Activity", systemImage: "list.bullet.rectangle").tag(Item.section(.activity))
            Section {
                ForEach(store.repos) { repo in
                    SidebarRepo(repo: repo).tag(Item.repo(repo.slug))
                }
            } header: {
                HStack {
                    Text("Repositories")
                    Spacer()
                    Button("Connect Repository…", systemImage: "plus") { store.show(.connect) }
                        .labelStyle(.iconOnly).buttonStyle(.borderless).help("Connect a repository")
                }
            }
            Section("Setup") {
                Label("Connect", systemImage: "plus.circle").tag(Item.section(.connect))
                Label("Health", systemImage: "stethoscope").tag(Item.section(.health))
                Label("Backups", systemImage: "clock.arrow.circlepath").tag(Item.section(.backups))
            }
        }
        .safeAreaInset(edge: .bottom, spacing: 0) { ServiceLine() }
        .dropDestination(for: URL.self) { folders, _ in
            guard let folder = folders.first(where: \.hasDirectoryPath) else { return false }
            store.show(.connect)
            store.scan(folder: folder)
            return true
        }
    }

    private var problems: Int {
        store.attention.filter { $0.severity != .info }.count
    }

    private var selection: Binding<Item?> {
        Binding {
            if case let .repos(slug) = store.route { return (slug ?? store.repos.first?.slug).map(Item.repo) }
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

private struct SidebarRepo: View {
    @Environment(AppStore.self) private var store
    let repo: RepoRow

    var body: some View {
        HStack {
            Label(repo.slug, systemImage: "folder").lineLimit(1).truncationMode(.middle)
            Spacer(minLength: 4)
            if needsAttention { GlyphView(glyph: .problem, size: 12) }
        }
        .help(repo.shortPath)
        .contextMenu {
            FolderMenuItems(path: repo.fullPath)
            CopyCommandButton(store.command(for: .repo(repo.slug)))
            Divider()
            Button("Disconnect…") { store.askToDisconnect(repo.slug, removingFiles: false) }
        }
    }

    private var needsAttention: Bool {
        store.attention.contains { item in
            item.severity != .info && (item.repo == repo.slug
                || repo.servers.contains { $0.enabled && $0.name == item.server })
        }
    }
}

/// The state of the service at the foot of the sidebar.
private struct ServiceLine: View {
    @Environment(AppStore.self) private var store

    var body: some View {
        HStack(spacing: 6) {
            GlyphView(glyph: glyph, size: 12)
            Text(words).font(.detail).foregroundStyle(.detail)
            Spacer()
        }
        .padding(.horizontal, 16)
        .padding(.vertical, 10)
        .accessibilityElement(children: .combine)
    }

    private var glyph: StateGlyph {
        switch store.overall {
        case .starting: return .working
        case .stopped: return .critical
        case .fine, .needsAttention: return .fine
        }
    }

    private var words: String {
        switch store.overall {
        case .starting: return "Service is starting"
        case .stopped: return "Service is stopped"
        case .fine, .needsAttention: return "Service is running"
        }
    }
}
