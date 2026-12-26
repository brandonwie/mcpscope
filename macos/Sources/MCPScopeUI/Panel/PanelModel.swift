import MCPScopeCore
import Observation

/// A row that the arrow keys can reach.
package enum PanelRow: Hashable {
    case repo(String)
    case server(String, repo: String)
}

/// What only the panel knows: the search, the highlight, and what the user saw when it opened. The facts stay
/// in the store. Each opening of the panel gets a new one.
@MainActor
@Observable
package final class PanelModel {
    // public, not package: Xcode 16.2's @Observable expands stored package properties to "private package var".
    /// The text in the search field, also letters that an input method has not finished yet.
    public var query: String {
        didSet {
            guard query != oldValue else { return }
            highlight = nil
            lastTyping = TypedText(date: .now, isEmpty: query.isEmpty)
        }
    }
    /// Nil while the search is as it was when the panel opened.
    private var lastTyping: TypedText?
    /// The keys for Undo take back the last switch. Typing that is newer goes first, and that is the work of the main menu.
    package var undoesSwitch: Bool { store.undoStep(text: lastTyping) == .lastSwitch }
    public var isPointerInside = false
    /// A button has the keyboard, and not the search field. With "Keyboard navigation" on in the System Settings, the
    /// Tab key brings it there.
    public var isKeyboardOnButton = false
    /// The row that the arrow keys have reached. Read `current` instead.
    var highlight: PanelRow?
    /// The user has closed the repository that would be open.
    private var isRepoClosed = false
    /// The rows when the panel opened. Nil while there is nothing to see yet.
    private var order: PanelOrder?
    /// The lines at the top as the user saw them last.
    private var shown: [HeldLine] = []

    @ObservationIgnored let store: AppStore

    package init(store: AppStore, query: String = "") {
        self.store = store
        self.query = query
    }

    /// Fixes the places of the rows as soon as there are rows. Until then a new row can stand anywhere.
    package func holdRows() {
        guard order == nil, !store.repos.isEmpty else { return }
        order = initialOrder
    }

    private var initialOrder: PanelOrder {
        PanelOrder(store.repos, first: store.preferences.lastOpenedRepo, catalog: store.servers.map(\.name))
    }

    var places: PanelOrder { order ?? initialOrder }

    // MARK: The lines at the top

    /// Every line, the headline first.
    package var lines: [HeldLine] {
        HeldLine.next(store.panelLines, after: shown, isHeld: isPointerInside, isExpected: { line in
            guard line.glyph == .paused, let server = line.problem?.server else { return false }
            return self.store.lastSwitch?.item == .server(server)
        }, solved: store.solved)
    }

    package func remember(_ lines: [HeldLine]) {
        if shown != lines { shown = lines }
    }

    /// The lines below the headline. When a lot is wrong at once, the rest is only a number, because the list
    /// needs the room.
    package var furtherLines: [HeldLine] {
        let further = lines.dropFirst()
        return Array(further.count > 5 ? further.prefix(4) : further)
    }
    package var hiddenLines: Int { lines.count - 1 - furtherLines.count }

    /// Failed actions that belong to no line and to no row that the user sees now.
    package var otherFailures: [Notice] {
        let visible = lines.prefix(1) + furtherLines, rows = Set(rows)
        let known = Set(visible.compactMap { store.failure(of: $0.line)?.id })
        return store.notices.filter { notice in
            guard notice.isBadNews, !known.contains(notice.id) else { return false }
            switch notice.item {
            case let .serverInRepo(server, repo)?: return !rows.contains(.server(server, repo: repo))
            // Without an item it is about the changes that the app could not write before it had to quit.
            case .server?, .global(.service)?, .global(.migration)?, nil: return true
            default: return false
            }
        }
    }

    // MARK: The list

    /// What stands between the header and the footer.
    package enum Content: Equatable {
        /// The first state is not here yet.
        case reading
        /// The state cannot be read, so there is nothing to show.
        case nothing
        case noRepository
        case list
    }

    package var content: Content {
        guard store.snapshot != nil else { return store.loadError == nil ? .reading : .nothing }
        guard store.repos.isEmpty else { return .list }
        // Without the service somebody can still connect a repository. With damaged settings or old data
        // folders the repositories exist, and only MCPScope does not know them.
        return obstacle?.leavesSettings == false ? .nothing : .noRepository
    }

    /// Nothing in the list can work now.
    package var isDimmed: Bool { content == .list && obstacle != nil }

    private var obstacle: AttentionItem? {
        store.isServiceStarting ? nil : store.attention.first { $0.severity == .critical }
    }

    package var repos: [RepoRow] { places.arrange(store.repos) }

    /// At most one repository is open: the one that the user opened last, here or in the window.
    package var openRepo: RepoRow? {
        guard !isRepoClosed else { return nil }
        return store.preferences.lastOpenedRepo.flatMap(store.repo) ?? repos.first
    }

    /// Keep small catalogs one click away. In a large catalog the search and the add menu
    /// reach the remaining servers without burying all other repositories.
    package func servers(of repo: RepoRow) -> [RepoServerRow] {
        let order = places
        guard order.showsCatalog && repo.hasSwitches else { return order.servers(of: repo) }
        var visible = repo
        visible.servers = store.switchRows(in: repo)
        return order.servers(of: visible)
    }

    package func toggle(_ slug: String) {
        if openRepo?.slug == slug {
            isRepoClosed = true
        } else {
            store.preferences.lastOpenedRepo = slug
            isRepoClosed = false
        }
    }
}
