import Foundation
import Observation

/// The choices that belong to this app and not to MCPScope, kept in `UserDefaults`.
///
/// Change them only through this object. A view that writes the same key with `@AppStorage`
/// would not update the views that read it here.
@MainActor
@Observable
public final class AppPreferences {
    /// What the number next to the menu bar icon counts.
    public enum MenuBarNumber: String, CaseIterable, Identifiable, Sendable {
        /// No number.
        case off
        /// The problems that need the user. No number when there are none.
        case attention
        /// The servers that are on, over all repos.
        case serversOn
        public var id: String { rawValue }
    }

    /// The keys in `UserDefaults`, for `defaults read dev.brandonwie.mcpscope`.
    public enum Key {
        public static let showsMenuBarIcon = "menuBar.showsIcon"
        public static let menuBarNumber = "menuBar.number"
        public static let lastOpenedRepo = "lastOpenedRepo"
        public static let showsRepositories = "sidebar.showsRepositories"
        public static let lastOpenedServer = "lastOpenedServer"
        public static let panelListHeight = "panel.listHeight"
        public static let windowSection = "window.section"
        public static let showsInspector = "window.showsInspector"
    }

    /// The menu bar icon is there. On by default. Without it, only the app icon opens the window.
    public var showsMenuBarIcon: Bool {
        didSet { defaults.set(showsMenuBarIcon, forKey: Key.showsMenuBarIcon) }
    }
    public var menuBarNumber: MenuBarNumber {
        didSet { defaults.set(menuBarNumber.rawValue, forKey: Key.menuBarNumber) }
    }
    /// The slug of the repo that the user looked at last, in the panel or in the window.
    public var lastOpenedRepo: String? {
        didSet { defaults.set(lastOpenedRepo, forKey: Key.lastOpenedRepo) }
    }
    /// The list of repositories in the sidebar is open. The user can close it when it is long.
    public var showsRepositories: Bool {
        didSet { defaults.set(showsRepositories, forKey: Key.showsRepositories) }
    }
    /// The name of the server that the user looked at last in the window.
    public var lastOpenedServer: String? {
        didSet { defaults.set(lastOpenedServer, forKey: Key.lastOpenedServer) }
    }
    /// The height of the list in the panel. At the next start the panel keeps it until the list is there.
    public var panelListHeight: Double? {
        didSet { defaults.set(panelListHeight, forKey: Key.panelListHeight) }
    }
    /// The section that the window shows when it opens again.
    public var windowSection: Route.Section {
        didSet { defaults.set(windowSection.rawValue, forKey: Key.windowSection) }
    }

    /// The details of the selected server stand at the right of the table. On by default.
    public var showsInspector: Bool {
        didSet { defaults.set(showsInspector, forKey: Key.showsInspector) }
    }

    @ObservationIgnored private let defaults: UserDefaults

    /// Tests pass their own suite, so that they never touch the settings of the user.
    public init(defaults: UserDefaults = .standard) {
        self.defaults = defaults
        showsMenuBarIcon = defaults.object(forKey: Key.showsMenuBarIcon) as? Bool ?? true
        menuBarNumber = defaults.string(forKey: Key.menuBarNumber).flatMap(MenuBarNumber.init) ?? .attention
        lastOpenedRepo = defaults.string(forKey: Key.lastOpenedRepo)
        showsRepositories = defaults.object(forKey: Key.showsRepositories) as? Bool ?? true
        lastOpenedServer = defaults.string(forKey: Key.lastOpenedServer)
        panelListHeight = defaults.object(forKey: Key.panelListHeight) as? Double
        windowSection = defaults.string(forKey: Key.windowSection).flatMap(Route.Section.init) ?? .overview
        showsInspector = defaults.object(forKey: Key.showsInspector) as? Bool ?? true
    }

    /// Where the user was last in this section.
    func lastPlace(in section: Route.Section) -> Route {
        switch section {
        case .repos: return .repos(lastOpenedRepo)
        case .servers: return .servers(lastOpenedServer)
        case .settings: return .overview
        default: return Route(section)
        }
    }

    func remember(_ route: Route) {
        windowSection = route.section
        if case let .repos(slug?) = route { lastOpenedRepo = slug }
        if case let .servers(name?) = route { lastOpenedServer = name }
    }
}
