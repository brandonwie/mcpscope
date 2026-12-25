import Foundation
import MCPScopeCore

// What the panel says and offers. Every fact comes from the store.

extension AppStore {
    /// The lines of `answer()` in the words of the panel.
    package var panelLines: [PanelLine] {
        let lines = answer().lines, problems = lines.filter { $0.problem != nil && $0.glyph != .paused }.count
        let all = lines.map { shortened($0, isOnlyProblem: problems == 1) }
        guard let unreadable else { return all }
        // The list still shows the last state. Its problems may still exist, but nobody can say now that everything works.
        return [unreadable] + all.filter { $0.problem != nil }
    }

    /// Says that the state cannot be read any more. Nil before the first state, because then `answer()` says it.
    private var unreadable: PanelLine? {
        guard snapshot != nil, !isServiceStarting, let loadError, let lastUpdated else { return nil }
        let day: Date.FormatStyle.DateStyle = Calendar.current.isDateInToday(lastUpdated) ? .omitted : .abbreviated
        // The age comes first, because a long reason is cut.
        return PanelLine(id: PanelLine.unreadable, glyph: .critical, title: "MCPScope cannot read its state",
                         detail: "You see the state from \(lastUpdated.formatted(date: day, time: .shortened)). \(loadError)", button: "Show Details")
    }

    /// The panel is narrow, and a name can be long. So most lines have words of their own here, which are short enough
    /// to say what is wrong. The tooltip has the words of the command line tool.
    private func shortened(_ line: Answer.Line, isOnlyProblem: Bool) -> PanelLine {
        var words = PanelLine(id: line.problem.map(subject) ?? line.id, glyph: line.glyph, title: line.title,
                              detail: line.detail, problem: line.problem, button: line.button)
        switch (line.problem?.code ?? line.id, line.problem?.action) {
        case (PanelLine.noRepository, _):
            (words.glyph, words.title, words.detail) = (nil, "No repository yet", "Connect one to choose its servers.")
        case (PanelLine.unreadable, _):
            words.button = "Show Details"
        case ("settings_damaged", _):
            words.title = "The settings file is damaged"
        case ("old_data", _):
            (words.title, words.detail) = ("Your data must move once", "Then the service can start.")
        case ("service_offline", .startService?):
            (words.title, words.detail) = ("The service is stopped", "Agents can’t reach your servers.")
        case ("service_offline", .restartService?):
            (words.title, words.detail) = ("The service does not answer", "Agents can’t reach your servers.")
        case ("service_outdated", _):
            (words.title, words.detail) = ("The service needs a restart", "It runs a different version of MCPScope.")
        case ("repo_missing", _):
            guard let slug = line.problem?.repo else { break }
            words.title = "\(slug) is missing"
            if let repo = repo(slug) { words.detail = "\(repo.shortPath) was moved or deleted." }
        default:
            guard line.glyph == .problem, let problem = line.problem, let server = problem.server else { break }
            words.title = title(for: problem, of: server) ?? words.title
            // Without a click that repairs it, the reason is worth more than who misses the server.
            guard let action = problem.action else { break }
            words.detail = "\(names(ofReposUsing: server)) can’t use it" + (action == .restartService ? " until the service restarts." : ".")
            if isOnlyProblem { words.addition = "Everything else works." }
        }
        return words
    }

    private func title(for problem: AttentionItem, of server: String) -> String? {
        switch (problem.code, problem.action) {
        case ("header_missing", _): return "\(server) needs its key"
        case ("server_error", .setHeader?): return "\(server) rejects its key"
        case ("server_error", .restartService?): return "\(server) is not loaded"
        case ("server_error", nil): return "\(server) is not working"
        default: return nil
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
        line.problem?.pendingItems.compactMap { failure(of: $0) }.first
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
