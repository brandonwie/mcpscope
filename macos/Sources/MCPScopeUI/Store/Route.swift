import Foundation

/// A place in the app: a section of the main window with an item in it, or the settings window.
///
/// Links such as `mcpscope://show/repos/web-app` name the same places. Any web page can open
/// such a link, so a route only says where to go. It never changes anything.
public enum Route: Hashable, Sendable {
    case overview
    /// The global servers screen, optionally highlighting one server by name.
    case global(String? = nil)
    /// The connected repos, with one of them selected by its slug.
    case repos(String? = nil)
    /// The catalog, with one server selected by its name.
    case servers(String? = nil)
    /// The live requests, of one catalog server when a name is given. Compare the name with
    /// `AppStore.serverName(for:)`, because an event names its server by the broker ID.
    case activity(String? = nil)
    case connect
    case health
    /// The backups, with one of them selected by its ID.
    case backups(String? = nil)
    case settings

    /// The raw values are the words in links.
    public enum Section: String, CaseIterable, Identifiable, Sendable {
        case overview, global, servers, activity, repos, connect, health, backups, settings
        public var id: String { rawValue }
        /// The sections of the main window in the order of its sidebar. The settings have their own window.
        public static let sidebar = allCases.filter { $0 != .settings }
        /// The name in the sidebar, in the View menu and at the top of the page.
        public var title: String { self == .repos ? "Repositories" : rawValue.capitalized }
    }

    /// Sections without items ignore `name`.
    public init(_ section: Section, name: String? = nil) {
        switch section {
        case .overview: self = .overview
        case .global: self = .global(name)
        case .repos: self = .repos(name)
        case .servers: self = .servers(name)
        case .activity: self = .activity(name)
        case .connect: self = .connect
        case .health: self = .health
        case .backups: self = .backups(name)
        case .settings: self = .settings
        }
    }

    /// Reads `mcpscope://show/<section>[/<name>]`. Nil for everything else, also for a name that
    /// no server or repo can have and for a name on a section that has no items.
    public init?(link: URL) {
        guard let parts = URLComponents(url: link, resolvingAgainstBaseURL: false),
              parts.scheme?.lowercased() == "mcpscope", parts.host?.lowercased() == "show",
              parts.user == nil, parts.password == nil, parts.port == nil else { return nil }
        let path = parts.percentEncodedPath.split(separator: "/").map(String.init)
        guard (1...2).contains(path.count), let section = Section(rawValue: path[0]) else { return nil }
        guard path.count == 2 else {
            self.init(section)
            return
        }
        // The rule of the manifest for the names of servers and repos.
        guard path[1].wholeMatch(of: #/[A-Za-z0-9][A-Za-z0-9._-]{0,63}/#) != nil else { return nil }
        self.init(section, name: path[1])
        guard name != nil else { return nil }
    }

    public var section: Section {
        switch self {
        case .overview: return .overview
        case .global: return .global
        case .repos: return .repos
        case .servers: return .servers
        case .activity: return .activity
        case .connect: return .connect
        case .health: return .health
        case .backups: return .backups
        case .settings: return .settings
        }
    }

    /// The selected item of the section.
    public var name: String? {
        switch self {
        case let .global(name), let .repos(name), let .servers(name), let .activity(name), let .backups(name): return name
        case .overview, .connect, .health, .settings: return nil
        }
    }
}
