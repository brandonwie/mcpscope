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
    }

    /// The headline, then one line for each further problem, then one for each pause. Never empty.
    public let lines: [Line]
    public var headline: Line { lines[0] }
}

extension AppStore {
    public func answer(for scope: Answer.Scope = .everything) -> Answer {
        guard snapshot != nil else {
            guard let loadError else { return Answer(lines: [.init(id: "reading", glyph: .working, title: "Reading the state…")]) }
            return Answer(lines: [.init(id: "unreadable", glyph: .critical, title: "MCPScope cannot read its state", detail: loadError)])
        }
        if isServiceStarting {
            return Answer(lines: [.init(id: "starting", glyph: .working, title: "Starting the service…",
                                        detail: "Your servers are ready in a moment.")])
        }
        let items = attention.filter { concerns($0, scope) }
        let problems = items.filter { $0.severity != .info }.map(line)
        let choices = items.filter { $0.severity == .info }.map(line)
        if case .server = scope, problems.isEmpty, !choices.isEmpty { return Answer(lines: choices) }
        return Answer(lines: (problems.isEmpty ? [fine(scope)] : problems) + choices)
    }

    /// A stopped service concerns every place. A server concerns each repo where it is on.
    private func concerns(_ item: AttentionItem, _ scope: Answer.Scope) -> Bool {
        switch scope {
        case .everything:
            return true
        case let .repo(slug):
            guard let name = item.server else { return item.repo == nil || item.repo == slug }
            return repo(slug)?.servers.contains { $0.name == name && $0.enabled } ?? false
        case let .server(name):
            return item.server == name || (item.server == nil && item.repo == nil)
        }
    }

    private func line(_ item: AttentionItem) -> Answer.Line {
        if let server = item.server, isSigningIn(to: server) {
            return .init(id: item.id, glyph: .working, title: "Signing in to \(server)",
                         detail: "Finish the sign-in in your browser.", problem: item, button: "Open Again")
        }
        let glyph: StateGlyph
        switch item.severity {
        case .critical: glyph = .critical
        case .warning: glyph = .problem
        case .info: glyph = .paused
        }
        return .init(id: item.id, glyph: glyph, title: item.title, detail: item.detail.isEmpty ? nil : item.detail,
                     problem: item, button: item.buttonTitle)
    }

    private func fine(_ scope: Answer.Scope) -> Answer.Line {
        let title: String, detail: String
        switch scope {
        case .everything:
            let used = repos.filter { !$0.isReadOnly && $0.servers.contains(where: \.enabled) }
            let ready = Set(used.flatMap(\.servers).filter { $0.enabled && !$0.isPaused }.map(\.name)).count
            guard !repos.isEmpty else {
                return .init(id: "empty", glyph: .fine, title: "MCPScope is ready", detail: "Connect a repository to choose its servers.")
            }
            title = "Everything works"
            detail = used.isEmpty
                ? "No server is on yet."
                : "\(count(ready, "server")) ready in \(count(used.count, "repository", "repositories"))"
        case let .repo(slug):
            let ready = repo(slug)?.servers.filter { $0.enabled && !$0.isPaused }.count ?? 0
            title = "Everything works"
            detail = ready == 0 ? "No server is on here." : "\(count(ready, "server")) ready for your agents"
        case let .server(name):
            let usedBy = server(name)?.usedBy ?? []
            if usedBy.isEmpty, let state = server(name).flatMap(state(of:)), let glyph = state.glyph {
                // `attention` is only about servers that somebody uses.
                return .init(id: "unused", glyph: glyph, title: state.word, detail: "It is off in every repository, so no agent misses it.")
            }
            title = usedBy.isEmpty ? "Not in use" : "Works"
            detail = usedBy.isEmpty ? "It is off in every repository." : "On in \(usedBy.formatted())"
        }
        return .init(id: "fine", glyph: .fine, title: title, detail: detail)
    }

    private func count(_ n: Int, _ one: String, _ many: String? = nil) -> String {
        "\(n) \(n == 1 ? one : many ?? one + "s")"
    }
}
