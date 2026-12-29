import Foundation
import MCPScopeCore

// What the panel says and offers. Every fact comes from the store.

extension AppStore {
    /// The lines of `answer()` in the words of the panel.
    package var panelLines: [PanelLine] {
        var lines = answer().lines
        let started = snapshot == nil || isServiceStarting ? [] : stillStartedProblems().map(line)
        if !started.isEmpty {
            lines.removeAll { $0.glyph == .fine }
            lines.insert(contentsOf: started, at: lines.firstIndex { $0.problem?.severity == .info } ?? lines.count)
        }
        let problems = lines.filter { $0.problem.map { $0.severity != .info } ?? false }.count
        return lines.map { shortened($0, isOnlyProblem: problems == 1) }
    }

    /// The panel is narrow, and a name can be long. So most lines have words of their own here, which are short enough
    /// to say what is wrong. The tooltip has the words of the command line tool.
    private func shortened(_ line: Answer.Line, isOnlyProblem: Bool) -> PanelLine {
        var words = PanelLine(id: line.problem.map(subject) ?? line.id, glyph: line.showsGlyph ? line.glyph : nil, title: line.title,
                              detail: line.detail, problem: line.problem, button: line.button)
        switch (line.problem?.code ?? line.id, line.problem?.action) {
        case (Answer.Line.unreadable, _):
            // The age of the state comes first, because a long reason is cut.
            (words.detail, words.button) = (line.detail?.replacingOccurrences(of: "\n", with: " "), "Show Details")
        case ("settings_newer", _):
            words.detail = "Open the newer one, or update this one."
        case ("key_store_damaged", _):
            words.detail = line.problem?.severity == .critical ? "The service needs it to start." : "The service can’t save sign-ins or keys."
        case ("old_data", _):
            words.detail = "Then the service can start."
        case ("service_offline", nil) where line.problem?.detail.contains("the path of the control socket is too long") == true:
            words.detail = "The path of the control socket is too long."
        case ("service_offline", _):
            // The error of a service that cannot start helps more than a click on Start.
            guard let state = line.problem?.serviceState, ![.unknown, .cannotStart].contains(state) else { break }
            words.detail = "Agents can’t reach your servers."
        case ("service_outdated", _):
            words.detail = "It runs a different version of MCPScope."
        case ("repo_missing", _):
            guard let slug = line.problem?.repo else { break }
            words.title = "\(slug) is missing"
            if let repo = repo(slug) { words.detail = "\(repo.shortPath) was moved or deleted." }
        case ("files_not_written", _):
            guard let slug = line.problem?.repo else { break }
            (words.title, words.detail) = ("\(slug) misses config files", "Agents there may miss servers.")
        case ("files_old", _):
            let isGone = line.title.hasSuffix(" is gone") || line.title.hasSuffix(" are gone")
                || line.title.contains(" is gone or ") || line.title.contains(" are gone or ")
            words.detail = isGone ? "Agents there may miss servers." : "Agents there may not get the right servers."
        case ("file_changed", _):
            let isOne = line.title.hasPrefix("A ") || line.title.hasPrefix("1 ")
            words.detail = "MCPScope leaves \(isOne ? "it" : "them") alone. Agents there may not follow the switches."
        case ("git_sees_token", _):
            if let slug = line.problem?.repo { words.title = "Git sees the access token in \(slug)" }
            words.detail = "Whoever gets a commit with it gets the token too."
        case ("codex_does_not_start", _):
            words.detail = "Codex does not start in \(names(ofReposIn: line.problem))."
        case ("own_key_in_codex", _):
            guard let server = line.problem?.server else { break }
            words.detail = "Codex cannot use \(server) in \(names(ofReposIn: line.problem))."
        case ("off_in_codex", _):
            words.detail = "Codex leaves it out in \(names(ofReposIn: line.problem))."
        case ("gateway_off", _):
            words.detail = "The gateway is off."
        default:
            guard line.glyph == .problem, let problem = line.problem, let server = problem.server else { break }
            words.title = title(for: problem, of: server) ?? words.title
            // Without a click that repairs it, the reason is worth more than who misses the server.
            guard let action = problem.action else { break }
            words.detail = "\(names(ofReposIn: problem, fallback: "Agents")) can’t use it" + (action == .restartService ? " until the service restarts." : ".")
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
    /// signed out, and that is still the same line. A remark has a line of its own.
    private func subject(of item: AttentionItem) -> String {
        if item.isRemark { return item.id }
        if item.code == "server_still_starts" { return item.repo.map { "starts \($0)" } ?? item.code }
        if item.isAboutConfigFiles { return item.repo.map { "files \($0)" } ?? item.code }
        return item.server.map { "server \($0)" } ?? item.repo.map { "repo \($0)" } ?? item.code
    }

    /// The words for a line whose problem has just gone away. Nil when it only went away for a moment, because
    /// the change failed.
    package func solved(_ line: PanelLine) -> PanelLine? {
        guard let problem = line.problem, !problem.isNotice, failure(of: line) == nil, let news = news(after: problem) else { return nil }
        var words = line
        (words.glyph, words.addition, words.button) = (.fine, nil, nil)
        (words.title, words.detail) = news
        return words
    }

    /// Nil when nobody can say what is better now: agents could use the server all the time, or only a newer tool knows.
    private func news(after problem: AttentionItem) -> (title: String, detail: String?)? {
        guard !problem.isRemark else { return nil }
        if let name = problem.server {
            guard let server = server(name) else { return ("\(name) was removed", nil) }
            let use = use(of: name)
            guard server.isGlobal || !use.active.isEmpty else { return use.all.isEmpty ? ("\(name) is off everywhere", nil) : nil }
            let isNewSignIn = problem.code == "sign_in_required" && server.signIn == .signedIn
            return (isNewSignIn ? "\(name) is signed in" : "\(name) works again", "Agents can use it now.")
        }
        guard let slug = problem.repo else {
            return problem.isAboutConfigFiles || problem.code == "server_still_starts" ? ("Config files are up to date", nil) : ("The service works again", nil)
        }
        if repo(slug) == nil { return ("\(slug) is disconnected", nil) }
        if problem.missesConfigFiles || problem.isAboutConfigFiles || problem.code == "server_still_starts" {
            return ("\(slug) has its config files", nil)
        }
        return problem.action == .removeRepo ? ("The folder of \(slug) is back", nil) : nil
    }

    /// The repositories that the status names, or those that use the server.
    private func names(ofReposIn problem: AttentionItem?, fallback: String = "your repositories") -> String {
        let slugs = problem?.repos ?? problem?.server.map { use(of: $0).active } ?? []
        return slugs.isEmpty ? fallback : slugs.count > 2 ? "\(slugs.count) repositories" : slugs.inWords
    }

    /// The servers that somebody uses or that are paused already. Only these are worth a pause everywhere.
    package var serversToPause: [CatalogServerRow] {
        servers.filter { ($0.isGlobal || $0.isPaused || !use(of: $0.name).active.isEmpty) && canPause($0.name) }
    }

    /// Whether the user can have the last switch in sessions that already run, instead of in the next one.
    package func canUseNow(_ server: RepoServerRow, in repo: RepoRow) -> Bool {
        server.enabled && waitsForNewSession(server.name, in: repo.slug) && canRunLive(server.name, in: repo.slug)
    }
}

// MARK: - Failures

extension AppStore {
    /// Why the last try failed, or what is missing after it. The panel says so at the place where the user clicked.
    package func failure(of item: PendingItem) -> Notice? {
        notices.last { $0.isBadNews && $0.item == item }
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
        let kept = repo.servers.filter { !$0.enabled && !stillStartedFiles(of: $0.name, in: repo.slug).isEmpty }
        let shown = on + kept
        if shown.isEmpty { return RepoSummary(note: "Nothing is on") }
        let names = shown.map { RepoSummary.Name(name: $0.name, glyph: state(of: $0, in: repo)?.glyph) }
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
        case let .serverInRepo(_, slug)?, let .repo(slug)?, let .codexTrust(slug)?: return .repos(slug)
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
