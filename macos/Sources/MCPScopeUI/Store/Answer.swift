import Foundation
import MCPScopeCore

/// The first lines of a place. They answer "is everything fine?", and if not, what to do about it.
public struct Answer: Equatable, Sendable {
    public enum Scope: Hashable, Sendable {
        case everything
        case repo(String)
        case server(String)
    }

    public struct Line: Equatable, Identifiable, Sendable {
        public let id: String
        public let glyph: StateGlyph
        public let title: String
        public var detail: String?
        /// What is behind the line. `AppStore.fix(_:)` repairs it.
        public var problem: AttentionItem?
        /// The title of the button that repairs it.
        public var button: String?
        /// What the button does where `fix(_:)` would only open the page that the user is on.
        package var repair: TestProblem.Repair?
        /// The answer block shows the whole explanation beside Copy Command, even when a review is also possible.
        package var commandToCopy: String? {
            guard let problem, !problem.command.isEmpty, button == nil || repair != nil && problem.effect != nil else { return nil }
            return problem.command
        }
        /// False when nobody can say whether it works, or when there is nothing yet that could. Then the line has no symbol.
        public var showsGlyph = true

        /// The ID of the line that says why nobody can read the state.
        static let unreadable = "unreadable"
    }

    /// The headline, then one line for each further problem, then one for each pause and for each notice. Never empty.
    public let lines: [Line]
    public var headline: Line { lines[0] }
}

extension AppStore {
    public func answer(for scope: Answer.Scope = .everything) -> Answer {
        guard snapshot != nil else {
            return Answer(lines: unreadable.isEmpty ? [.init(id: "reading", glyph: .working, title: "Reading the state…")] : unreadable)
        }
        if isServiceStarting {
            return Answer(lines: [.init(id: "starting", glyph: .working, title: "Starting the service…",
                                        detail: "Your servers are ready in a moment.")])
        }
        let items = attention.filter { concerns($0, scope) }
        let problems = unreadable + items.filter { $0.severity != .info }.map { line($0, in: scope) } + findings(in: scope, besides: items)
        let pauses = items.filter(\.isPause).map(line), notices = items.filter(\.isNotice).map { line($0, in: scope) }
        // While everything that is on is paused, nothing works. Then the pause is the answer.
        if problems.isEmpty, !pauses.isEmpty, !hasReadyServer(in: scope) { return Answer(lines: pauses + notices) }
        return Answer(lines: (problems.isEmpty ? [fine(scope, besides: items)] : problems) + pauses + notices)
    }

    /// Why the last read of the state failed, or nothing. An older state stays on the page, but nobody knows if it is
    /// still true.
    private var unreadable: [Answer.Line] {
        guard let loadError else { return [] }
        let older = snapshot == nil ? nil : lastUpdated.map { date in
            "You see the state from \(date.formatted(date: Calendar.current.isDateInToday(date) ? .omitted : .abbreviated, time: .shortened)).\n"
        }
        let state = ServiceState.unknown
        return [.init(id: Answer.Line.unreadable, glyph: state.glyph, title: state.title, detail: (older ?? "") + loadError, button: "Try Again")]
    }

    /// A stopped service concerns every place. With a mere warning about it the servers still work, and then each repo and
    /// each server answers for itself. A server concerns each repo where agents get it from MCPScope.
    func concerns(_ item: AttentionItem, _ scope: Answer.Scope) -> Bool {
        switch scope {
        case .everything:
            return true
        case _ where item.server == nil && item.repo == nil:
            return item.severity == .critical || snapshot?.brokerReachable == false
        case let .repo(slug):
            if let repos = item.repos { return repos.contains(slug) }
            guard let name = item.server else { return item.repo == slug }
            guard let repo = repo(slug), repo.hasSwitches else { return false }
            return repo.servers.contains { $0.name == name && $0.enabled && !repo.isCutOff($0) }
        case let .server(name):
            if item.server == name { return true }
            return item.code == "gateway_off" && item.repo.map(use(of: name).cutOff.contains) == true
        }
    }

    func line(_ item: AttentionItem) -> Answer.Line {
        if let server = item.server, !item.isRemark, isSigningIn(to: server) {
            return .init(id: item.id, glyph: .working, title: "Signing in to \(server)",
                         detail: "Finish the sign-in in your browser.", problem: item, button: "Open Again")
        }
        let glyph: StateGlyph
        switch item.severity {
        case .critical: glyph = .critical
        case .warning: glyph = .problem
        case .info: glyph = item.isPause ? .paused : .note
        }
        return .init(id: item.id, glyph: glyph, title: item.heading, detail: item.explanation.isEmpty ? nil : item.explanation,
                     problem: item, button: item.buttonTitle)
    }

    private func fine(_ scope: Answer.Scope, besides items: [AttentionItem]) -> Answer.Line {
        // The words of the command line tool. A pause alone is no exception, because its line says enough.
        let hasNotice = items.contains(where: \.isNotice), exceptions = items.filter { $0.isNotice || $0.isPause }.count
        let title = "Everything works" + (hasNotice ? " except for \(count(exceptions, "thing"))" : "")
        let detail: String
        switch scope {
        case .everything:
            let used = repos.filter { !$0.isReadOnly && $0.servers.contains(where: \.enabled) }
            let ready = Set(used.flatMap(\.readyServers).map(\.name)).count
            let global = servers.filter { $0.isGlobal && !$0.isPaused }
            if !global.isEmpty && used.isEmpty {
                return .init(id: "global-ready", glyph: .fine, title: title,
                             detail: "\(count(global.count, "server")) available in every folder")
            }
            guard !repos.isEmpty else {
                return .init(id: "empty", glyph: .fine, title: "No repository yet", detail: "Connect one to choose its servers.", showsGlyph: false)
            }
            detail = used.isEmpty
                ? "No server is on yet."
                : "\(count(ready, "server")) ready in \(count(used.count, "repository", "repositories"))"
        case let .repo(slug):
            detail = repo(slug).map(whatIsReady) ?? ""
        case let .server(name):
            return standing(of: name)
        }
        return .init(id: "fine", glyph: .fine, title: title, detail: detail)
    }

    private func whatIsReady(in repo: RepoRow) -> String {
        let on = repo.servers.filter(\.enabled), ready = repo.readyServers.count
        if ready > 0 { return "\(count(ready, "server")) ready for your agents" }
        if on.isEmpty { return "No server is on here." }
        // The line about a new pause comes in a moment.
        if on.contains(where: \.isPaused) { return on.count == 1 ? "\(on[0].name) is paused." : "The servers that are on are paused." }
        return "Each agent signs in to \(on.count == 1 ? on[0].name : "these servers") on its own."
    }

    private func hasReadyServer(in scope: Answer.Scope) -> Bool {
        switch scope {
        case .everything: return servers.contains { $0.isGlobal && !$0.isPaused } || repos.contains { !$0.isReadOnly && !$0.readyServers.isEmpty }
        case let .repo(slug): return repo(slug)?.readyServers.isEmpty == false
        case let .server(name): return server(name)?.isPaused == false
        }
    }

    private func count(_ n: Int, _ one: String, _ many: String? = nil) -> String {
        "\(n) \(n == 1 ? one : many ?? one + "s")"
    }
}

extension RepoRow {
    /// The servers that agents can use here. MCPScope cannot promise anything about a server that each agent signs in
    /// to on its own. No agent gets one that the service does not know yet.
    var readyServers: [RepoServerRow] {
        servers.filter { $0.enabled && !$0.isPaused && !$0.isUnknownToService && $0.signIn != .byAgent && !isCutOff($0) }
    }

    /// A paused server already has its own notice. Agents handle their own sign-ins without the gateway.
    func isCutOff(_ server: RepoServerRow) -> Bool {
        server.isGateway && !isGatewayEnabled && !server.isPaused && server.signIn != .byAgent
    }
}
