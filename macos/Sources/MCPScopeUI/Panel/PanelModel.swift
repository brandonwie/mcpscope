import MCPScopeCore
import Observation

/// A row that the arrow keys can reach.
package enum PanelRow: Hashable {
    case repo(String)
    case server(String, repo: String)
}

/// The keys that mean something in the panel. All other keys write into the search field.
package enum PanelKey {
    case up, down, left, right, space, enter, escape
}

/// What only the panel knows: the search, the highlight, and what the user saw when it opened. The facts stay
/// in the store. Each opening of the panel gets a new one.
@MainActor
@Observable
package final class PanelModel {
    /// The text in the search field, also letters that an input method has not finished yet.
    package var query: String {
        didSet { if query != oldValue { highlight = nil } }
    }
    package var isPointerInside = false
    /// The row that the arrow keys have reached. Read `current` instead.
    private var highlight: PanelRow?
    /// The user has closed the repository that would be open.
    private var isRepoClosed = false
    /// The rows when the panel opened. Nil while there is nothing to see yet.
    private var order: PanelOrder?
    /// The lines at the top as the user saw them last.
    private var shown: [HeldLine] = []

    @ObservationIgnored private let store: AppStore

    package init(store: AppStore, query: String = "") {
        self.store = store
        self.query = query
    }

    /// Fixes the places of the rows as soon as there are rows. Until then a new row can stand anywhere.
    package func holdRows() {
        guard order == nil, !store.repos.isEmpty else { return }
        order = PanelOrder(store.repos, first: store.preferences.lastOpenedRepo)
    }

    private var places: PanelOrder { order ?? PanelOrder(store.repos, first: store.preferences.lastOpenedRepo) }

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
            guard notice.kind == .error, !known.contains(notice.id) else { return false }
            switch notice.item {
            case let .serverInRepo(server, repo)?: return !rows.contains(.server(server, repo: repo))
            case .server?, .global(.service)?, .global(.migration)?: return true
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
        return obstacle == nil || obstacle?.code == "service_offline" ? .noRepository : .nothing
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

    package func servers(of repo: RepoRow) -> [RepoServerRow] { places.servers(of: repo) }

    package func toggle(_ slug: String) {
        if openRepo?.slug == slug {
            isRepoClosed = true
        } else {
            store.preferences.lastOpenedRepo = slug
            isRepoClosed = false
        }
    }

    /// With many repositories a closed row has one line.
    var hasShortRows: Bool { store.repos.count > 6 }

    // MARK: The search

    package var isSearching: Bool { query.contains { !$0.isWhitespace } }

    /// In a long list the search field is always there. In a short one it appears with the first letter.
    package var hasLongLists: Bool {
        store.repos.count > 6 || Set(store.repos.flatMap(\.servers).map(\.name)).count > 12
    }

    /// What Return does now. Only a search needs these words, because there a row is highlighted by itself.
    package var hint: String? {
        guard isSearching else { return nil }
        guard case let .server(name, slug)? = current else { return "Escape clears the search" }
        return "Return turns \(isOn(name, in: slug) ? "off" : "on") \(name) in \(slug)"
    }

    /// The repository that the window opens with.
    package var repoToOpen: RepoRow? {
        guard isSearching else { return openRepo }
        guard case let .server(_, slug)? = current else { return nil }
        return store.repo(slug)
    }

    /// Every server in every repository where it can be switched, the best match first.
    package var results: [SearchResult] {
        guard isSearching else { return [] }
        let search = ServerSearch(query), places = places
        var found: [(result: SearchResult, rank: [Int])] = []
        for (place, repo) in repos.enumerated() where repo.hasSwitches {
            let others = store.otherServers(for: repo).map { RepoServerRow($0, enabled: false, exposure: nil) }
            for server in repo.servers.filter({ store.hasSwitch($0, in: repo) }) + others {
                guard let score = search.score(server: server.name, repo: repo.slug) else { continue }
                // Of equal results the ones in the first repository come first, because that is where the user is.
                // Only facts from the opening of the panel count, so a switch never moves a result.
                let isNew = !places.had(server.name, in: repo.slug)
                found.append((SearchResult(server: server, repo: repo), [-score, min(place, 1), isNew ? 1 : 0, place]))
            }
        }
        return found.sorted { a, b in
            a.rank == b.rank ? a.result.server.name < b.result.server.name : a.rank.lexicographicallyPrecedes(b.rank)
        }.prefix(12).map(\.result)
    }

    // MARK: The keyboard

    /// Every row that the arrow keys can reach, from top to bottom. A row without a switch is not one of them.
    package var rows: [PanelRow] {
        guard !isSearching else { return results.map(\.id) }
        let open = openRepo?.slug
        return repos.flatMap { repo -> [PanelRow] in
            guard repo.slug == open, repo.hasSwitches else { return [.repo(repo.slug)] }
            return [.repo(repo.slug)] + servers(of: repo).filter { store.hasSwitch($0, in: repo) }.map { .server($0.name, repo: repo.slug) }
        }
    }

    /// The highlighted row. A search highlights its best result by itself. The list never does, so that Return
    /// changes nothing that the user has not chosen.
    package var current: PanelRow? {
        let rows = rows
        if let highlight, rows.contains(highlight) { return highlight }
        return isSearching ? rows.first : nil
    }

    /// False when the key has no meaning now. Then the search field gets it.
    package func handle(_ key: PanelKey) -> Bool {
        switch key {
        case .up: return move(-1)
        case .down: return move(1)
        // In a text these keys do what they always do.
        case .left: return query.isEmpty && collapse()
        case .right: return query.isEmpty && expand()
        case .space:
            guard query.isEmpty else { return false }
            _ = press()
            return true
        case .enter: return press() || (!isSearching && pressMainButton())
        case .escape:
            if query.isEmpty { store.host?.closePanel() } else { query = "" }
            return true
        }
    }

    private func move(_ step: Int) -> Bool {
        let rows = rows
        guard let now = current.flatMap(rows.firstIndex) else {
            highlight = step > 0 ? rows.first : rows.last
            return !rows.isEmpty
        }
        if rows.indices.contains(now + step) {
            highlight = rows[now + step]
        } else if step < 0 {
            // Above the first row nothing is highlighted, and Return belongs to the header again.
            highlight = nil
        }
        return true
    }

    /// Opens the highlighted repository, or goes into it.
    private func expand() -> Bool {
        guard case let .repo(slug)? = current else { return false }
        if openRepo?.slug != slug { toggle(slug) } else if rows.contains(where: { $0.isServer(of: slug) }) { _ = move(1) }
        return true
    }

    /// Closes the repository of the highlighted row.
    private func collapse() -> Bool {
        switch current {
        case let .repo(slug)?:
            if openRepo?.slug == slug { toggle(slug) }
        case let .server(_, slug)?:
            toggle(slug)
            highlight = .repo(slug)
        case nil:
            return false
        }
        return true
    }

    /// Does what a click on the highlighted row does.
    private func press() -> Bool {
        switch current {
        case let .repo(slug)?: toggle(slug)
        case let .server(name, slug)?: store.setServer(name, in: slug, on: !isOn(name, in: slug))
        case nil: return false
        }
        return true
    }

    private func pressMainButton() -> Bool {
        guard let line = lines.first?.line else { return false }
        if line.id == PanelLine.noRepository {
            store.chooseFolderFromPanel()
        } else if line.button != nil, store.canFix(line) {
            store.fixFromPanel(line)
        } else {
            return false
        }
        return true
    }

    package func isOn(_ server: String, in repo: String) -> Bool {
        store.repo(repo)?.servers.first { $0.name == server }?.enabled ?? false
    }
}

private extension PanelRow {
    func isServer(of slug: String) -> Bool {
        if case .server(_, slug) = self { return true }
        return false
    }
}
