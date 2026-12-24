import Foundation
import Observation

/// The choices that belong to this app and not to MCPScope, kept in `UserDefaults`.
///
/// Change them only through this object. A view that writes the same key with `@AppStorage`
/// would not update the views that read it here.
@MainActor
@Observable
public final class AppPreferences {
    /// The keys in `UserDefaults`, for `defaults read dev.brandonwie.mcpscope`.
    public enum Key {
        public static let showsMenuBarIcon = "menuBar.showsIcon"
        public static let lastOpenedRepo = "lastOpenedRepo"
        public static let lastOpenedServer = "lastOpenedServer"
        public static let windowSection = "window.section"
    }

    /// The menu bar icon is there. On by default. Without it, opening the app again shows the window, so the
    /// user can always come back to this choice.
    public var showsMenuBarIcon: Bool {
        didSet { defaults.set(showsMenuBarIcon, forKey: Key.showsMenuBarIcon) }
    }
    /// The slug of the repo that the user looked at last, in the panel or in the window.
    public var lastOpenedRepo: String? {
        didSet { defaults.set(lastOpenedRepo, forKey: Key.lastOpenedRepo) }
    }
    /// The name of the server that the user looked at last in the window.
    public var lastOpenedServer: String? {
        didSet { defaults.set(lastOpenedServer, forKey: Key.lastOpenedServer) }
    }
    /// The section that the window shows when it opens again.
    public var windowSection: Route.Section {
        didSet { defaults.set(windowSection.rawValue, forKey: Key.windowSection) }
    }

    @ObservationIgnored private let defaults: UserDefaults

    /// Tests pass their own suite, so that they never touch the settings of the user.
    public init(defaults: UserDefaults = .standard) {
        self.defaults = defaults
        showsMenuBarIcon = defaults.object(forKey: Key.showsMenuBarIcon) as? Bool ?? true
        lastOpenedRepo = defaults.string(forKey: Key.lastOpenedRepo)
        lastOpenedServer = defaults.string(forKey: Key.lastOpenedServer)
        windowSection = defaults.string(forKey: Key.windowSection).flatMap(Route.Section.init) ?? .overview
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
