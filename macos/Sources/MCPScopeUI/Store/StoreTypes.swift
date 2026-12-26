import Foundation
import MCPScopeCore

/// A result that a view can show while a newer one loads.
///
/// Show `value` whenever there is one. Show a spinner only when there is none yet and
/// `isLoading` is true, and `error` next to an older value when a reload failed.
public struct Loadable<Value> {
    /// The newest result. It stays during a reload and after a failed one.
    public internal(set) var value: Value?
    public internal(set) var isLoading = false
    /// Why the last load failed. Nil after a load that worked.
    public internal(set) var error: String?
    /// When the last load ended, with a result or with an error.
    public internal(set) var loadedAt: Date?

    public init(value: Value? = nil, isLoading: Bool = false, error: String? = nil) {
        self.value = value
        self.isLoading = isLoading
        self.error = error
    }
}

extension Loadable: Equatable where Value: Equatable {}
extension Loadable: Sendable where Value: Sendable {}

/// A place where the user sees the store: the menu bar panel, the main window, the settings window.
public enum Surface: String, Sendable {
    case panel, window, settings
}

/// A thing that can be busy on its own. Ask `AppStore.isPending(_:)` about it.
public enum PendingItem: Hashable, Sendable {
    /// The switch of one server in one repo.
    case serverInRepo(server: String, repo: String)
    /// A server everywhere: pause, resume, sign in, sign out.
    case server(String)
    /// A connected repo by its slug, or a found one by its folder path.
    case repo(String)
    /// Whether Codex uses the settings of the repo with this slug.
    case codexTrust(String)
    case backup(String)
    case global(Job)

    /// Work that belongs to no single server or repo.
    public enum Job: Hashable, Sendable {
        /// The refresh that the user asked for. Background refreshes never show.
        case refresh
        case service, commandLineTool, cache, importing, migration, configFiles
    }

    /// Only these change what `AppStore.service` and `AppStore.cliLink` say.
    var changesSetup: Bool {
        [.global(.service), .global(.commandLineTool), .global(.migration)].contains(self)
    }
}

/// How a server reaches the agents in a repo.
public enum Exposure: String, Sendable {
    /// In new sessions: the server is in the agents' config files.
    case native
    /// Live, through the gateway: running sessions see the change at once.
    case gateway
}

/// A message about something that has finished.
public struct Notice: Identifiable, Equatable, Sendable {
    public enum Kind: Sendable {
        case success, info, warning, error
    }

    public let id = UUID()
    public let date = Date()
    public let kind: Kind
    public let text: String
    /// More for a person who wants to know why, for example the text of the CLI error.
    public let detail: String?
    /// What the notice is about. A new action on the same item removes the notice.
    public let item: PendingItem?
    /// The backup from before the change. When there is one, offer Undo with `AppStore.askToUndo(_:)`.
    public let backupID: String?
    /// The repo whose files the user has to look at. When there is one, offer Review with `AppStore.review(_:)`.
    public var review: String?

    /// Something did not work, or it worked and something is missing, such as a config file that could not follow a switch.
    var isBadNews: Bool { kind == .error || kind == .warning }
}

/// A question that the user must answer before a risky action runs. The main window shows it.
public struct Confirmation: Identifiable {
    public let id = UUID()
    public let title: String
    public let message: String
    /// What the user gives a permission for: the exact command that MCPScope will run on this Mac, or the folder that Codex
    /// will trust. Show it in a fixed-width font. Return must not say yes to such a question.
    public let command: String?
    /// The title of the button that accepts. The other button is always Cancel.
    public let button: String
    public let isDestructive: Bool
    /// The question comes once more, because another program has changed what it is about. Return can still be down from the last
    /// answer, and must not give this one.
    public let hasNews: Bool
    /// What the question is about, for a view that shows it next to that item.
    public let item: PendingItem?
    let action: @MainActor () -> Void
}
