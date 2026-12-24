import MCPScopeCore

// What the panel says and offers. Every fact comes from the store.

extension AppStore {
    /// The lines of `answer()` in the words of the panel. It is narrow, so it says the same in fewer words.
    package var panelLines: [PanelLine] {
        let lines = answer().lines, problems = lines.filter { $0.problem != nil && $0.glyph != .paused }.count
        return lines.map { line in
            var words = PanelLine(id: line.problem.map(subject) ?? line.id, glyph: line.glyph, title: line.title,
                                  detail: line.detail, problem: line.problem, button: line.button)
            switch line.problem?.code ?? line.id {
            case PanelLine.noRepository:
                (words.glyph, words.title, words.detail) = (nil, "No repository yet", "Connect one to choose its servers.")
            case "unreadable":
                words.button = "Show Details"
            case "settings_damaged":
                words.title = "The settings file is damaged"
            case "old_data":
                (words.title, words.detail) = ("Your data must move once", "Then the service can start.")
            case "service_offline":
                words.title = line.problem?.action == .restartService ? "The service does not answer" : "The service is stopped"
                words.detail = "Agents can’t reach your servers."
            case "service_outdated":
                words.detail = "Some features may not work until it restarts."
            case "repo_missing":
                if let repo = line.problem?.repo.flatMap(repo) { words.detail = "\(repo.shortPath) was moved or deleted." }
            default:
                // A server that one click repairs. Without such a click the reason is worth more than the consequence.
                guard line.glyph == .problem, let server = line.problem?.server, line.problem?.action != nil else { break }
                words.detail = "\(names(ofReposUsing: server)) can’t use it."
                if problems == 1 { words.addition = "Everything else works." }
            }
            return words
        }
    }

    /// What an item is about. The code can change while the user looks: a paused server can turn out to be
    /// signed out, and that is still the same line.
    private func subject(of item: AttentionItem) -> String {
        item.server.map { "server \($0)" } ?? item.repo.map { "repo \($0)" } ?? item.code
    }

    /// The words for a line whose problem has just gone away. Nil when it only went away for a moment, because
    /// the change failed.
    package func solved(_ line: PanelLine) -> PanelLine? {
        guard let problem = line.problem, failure(of: line) == nil else { return nil }
        var words = line
        (words.glyph, words.detail, words.addition, words.button) = (.fine, nil, nil, nil)
        if let name = problem.server {
            if server(name) == nil {
                words.title = "\(name) was removed"
            } else if repos(using: name).isEmpty {
                words.title = "\(name) is off everywhere"
            } else {
                (words.title, words.detail) = ("\(name) works again", "Agents can use it now.")
            }
        } else if let slug = problem.repo {
            words.title = repo(slug) == nil ? "\(slug) is disconnected" : "The folder of \(slug) is back"
        } else {
            words.title = "The service works again"
        }
        return words
    }

    /// The repositories where agents miss the server when it does not work.
    private func repos(using server: String) -> [RepoRow] {
        repos.filter { $0.hasSwitches && $0.servers.contains { $0.name == server && $0.enabled } }
    }

    private func names(ofReposUsing server: String) -> String {
        let slugs = repos(using: server).map(\.slug)
        switch slugs.count {
        case 0: return "Agents"
        case 1: return slugs[0]
        case 2: return "\(slugs[0]) and \(slugs[1])"
        default: return "\(slugs.count) repositories"
        }
    }

    /// The servers that somebody uses or that are paused already. Only these are worth a pause everywhere.
    package var serversToPause: [CatalogServerRow] {
        servers.filter { ($0.isPaused || !repos(using: $0.name).isEmpty) && canPause($0.name) }
    }

    /// The servers for the menu "Turn On Another Server".
    package func otherServers(for repo: RepoRow) -> [CatalogServerRow] {
        availableServers(for: repo.slug).filter { hasSwitch($0, in: repo) }
    }

    /// Whether the user can have the last switch in sessions that already run, instead of in the next one.
    package func canUseNow(_ server: RepoServerRow, in repo: RepoRow) -> Bool {
        server.enabled && waitsForNewSession(server.name, in: repo.slug) && canRunLive(server.name, in: repo.slug)
    }
}

// MARK: - Failures

extension AppStore {
    /// Why the last try failed. The panel says so at the place where the user clicked.
    package func failure(of item: PendingItem) -> Notice? {
        notices.last { $0.kind == .error && $0.item == item }
    }

    /// Why the button of this line did not help.
    package func failure(of line: PanelLine) -> Notice? {
        guard let problem = line.problem else { return nil }
        if let server = problem.server { return failure(of: .server(server)) }
        if let slug = problem.repo { return failure(of: .repo(slug)) }
        return failure(of: .global(.service)) ?? failure(of: .global(.migration))
    }
}

// MARK: - Repositories

/// What a closed repository says about its servers.
package struct RepoSummary: Equatable {
    /// The name of a server that is on. Only a server that needs a look has a glyph.
    package struct Name: Hashable {
        package let name: String
        package let glyph: StateGlyph?
    }

    /// What there is to know before the names.
    package var note: String?
    package var glyph: StateGlyph?
    package var names: [Name] = []

    /// The words for a row in which no name fits.
    var short: String { note ?? (names.count == 1 ? "1 server" : "\(names.count) servers") }

    /// Everything as one sentence, for VoiceOver.
    var spoken: String {
        ([note] + names.map { [$0.name, $0.glyph?.label].compactMap { $0 }.joined(separator: " ") }).compactMap { $0 }.joined(separator: ", ")
    }
}

extension AppStore {
    package func summary(of repo: RepoRow) -> RepoSummary {
        if repo.isMissing { return RepoSummary(note: "The folder is missing", glyph: .problem) }
        let on = repo.servers.filter(\.enabled)
        // Agents in a read-only repository do not use MCPScope, so its state says nothing about them.
        if repo.isReadOnly { return RepoSummary(note: "Read only", names: on.map { .init(name: $0.name, glyph: nil) }) }
        if on.isEmpty { return RepoSummary(note: "Nothing is on") }
        let names = on.map { RepoSummary.Name(name: $0.name, glyph: state(of: $0, in: repo)?.glyph) }
        // First what does not work, then what the user has paused.
        return RepoSummary(names: names.filter { $0.glyph != nil && $0.glyph != .paused }
            + names.filter { $0.glyph == .paused } + names.filter { $0.glyph == nil })
    }

    /// Why an open repository has no switches. Nil when it has some.
    package func note(on repo: RepoRow) -> String? {
        if repo.isMissing { return "The folder is missing, so MCPScope cannot change anything here." }
        if repo.isReadOnly { return "Read only. MCPScope changes nothing here." }
        return servers.isEmpty ? "MCPScope has no servers yet." : nil
    }
}

extension RepoRow {
    /// A switch in a read-only repository or in a missing folder would change nothing.
    package var hasSwitches: Bool { !isReadOnly && !isMissing }
}

// MARK: - From the panel to the window

extension AppStore {
    /// Opens the window at this place. The panel has done its work then.
    package func leavePanel(for place: Route) {
        show(place)
        host?.closePanel()
    }

    /// Where the window shows more about a failed action.
    package func place(of notice: Notice) -> Route {
        switch notice.item {
        case let .serverInRepo(_, slug)?, let .repo(slug)?: return .repos(slug)
        case let .server(name)?: return .servers(name)
        default: return .health
        }
    }

    /// Whether a click on the button of this line does something now. A sign-in can start again at any time.
    func canFix(_ line: PanelLine) -> Bool {
        line.glyph == .working || line.problem.map(isFixing) != true
    }

    /// Repairs what the line is about.
    package func fixFromPanel(_ line: PanelLine) {
        guard let problem = line.problem else { return leavePanel(for: .health) }
        fix(problem)
        switch problem.action {
        case .startService?, .restartService?, .signIn?, .resume?: break
        // Everything else needs a form, an answer or more facts, and for that the window has opened.
        default: host?.closePanel()
        }
    }

    /// "Connect Repository…". The window opens with the folder picker.
    func chooseFolderFromPanel() {
        chooseFolder()
        host?.closePanel()
    }
}
