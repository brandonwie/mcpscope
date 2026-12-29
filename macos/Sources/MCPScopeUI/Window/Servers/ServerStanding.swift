import MCPScopeCore

/// Where a server is on.
public struct ServerUse: Equatable, Sendable {
    /// Agents here get it from MCPScope, so they miss it when it fails.
    public internal(set) var active: [String] = []
    /// Agents here use their own settings.
    public internal(set) var readOnly: [String] = []
    /// The folder is gone, and no agent works there.
    public internal(set) var missing: [String] = []
    /// Agents here would only get it through the gateway, and that is off.
    public internal(set) var cutOff: [String] = []

    public var all: [String] { (active + readOnly + missing + cutOff).sorted() }

    /// Such as "On in web-app", or "On only in docs-site (read only)" when no agent gets it from MCPScope.
    var sentence: String {
        if all.isEmpty { return "Off in every repository" }
        guard active.isEmpty else { return "On in \(active.count > 4 ? "\(active.count) repositories" : active.inWords)" }
        let others = readOnly.map { "\($0) (read only)" } + missing.map { "\($0) (folder missing)" } + cutOff.map { "\($0) (gateway off)" }
        return "On only in \(others.inWords)"
    }
}

/// The ID of a line about failed connection tests.
private let failedTest = "failed-test"

extension AppStore {
    /// The rows of the repositories say it. The list `usedBy` of a server can leave some of them out.
    public func use(of server: String) -> ServerUse {
        var use = ServerUse()
        for repo in repos {
            guard let row = repo.servers.first(where: { $0.name == server }), row.enabled else { continue }
            if repo.isReadOnly {
                use.readOnly.append(repo.slug)
            } else if repo.isMissing {
                use.missing.append(repo.slug)
            } else if repo.isCutOff(row) {
                use.cutOff.append(repo.slug)
            } else {
                use.active.append(repo.slug)
            }
        }
        return use
    }

    /// The first line about a server that `attention` says nothing about. That list is only about servers that an
    /// agent misses, so silence there does not mean that the server works.
    func standing(of name: String) -> Answer.Line {
        func line(_ title: String, _ detail: String, _ glyph: StateGlyph? = nil, id: String = "standing") -> Answer.Line {
            .init(id: id, glyph: glyph ?? .fine, title: title, detail: detail, showsGlyph: glyph != nil)
        }
        let use = use(of: name)
        guard let server = server(name) else { return line("Not in use", use.sentence + ".") }
        if let state = state(of: server) {
            if state.glyph == .working { return line("Signing in to \(name)", "Finish the sign-in in your browser.", .working) }
            if !use.cutOff.isEmpty, trouble(with: server) == nil {
                return line("No agent gets \(name) in \(use.cutOff.inWords)",
                            "The gateway is off. Agents need it for live servers. Choose In New Sessions below.", .problem)
            }
            if server.isGlobal {
                return line(state.word, "Global is on for \(server.globalAgents.map(Agent.name(of:)).inWords).", state.glyph)
            }
            let isMissed = !use.active.isEmpty || !use.cutOff.isEmpty
            return line(state.word, isMissed ? use.sentence : "\(use.sentence), so no agent misses it.", state.glyph)
        }
        let failed = failedTests(of: server)
        if let repo = failed.first {
            return line(failed.count == 1 ? "The connection test in \(repo) failed" : "\(failed.count) connection tests failed",
                        "The list below says why.", .problem, id: failedTest)
        }
        if server.isGlobal {
            return line("On globally", "Available in every folder for \(server.globalAgents.map(Agent.name(of:)).inWords).", .fine)
        }
        if use.all.isEmpty { return line("Not in use", use.sentence + ".") }
        if use.active.isEmpty { return line(use.sentence, "No agent gets it from MCPScope.") }
        return hasWorked(server) ? line("Works", use.sentence, .fine) : line(use.sentence, whyUnknown(server))
    }

    /// The repository whose failed test the first line is about. Its button is the prominent one of the inspector.
    public func repoOfFirstLine(about server: CatalogServerRow) -> String? {
        answer(for: .server(server.name)).headline.id == failedTest ? failedTests(of: server).first : nil
    }

    /// Whether the first lines about a server have the button for this. It need not be there twice.
    public func firstLinesOffer(_ action: AttentionItem.Action, for server: String) -> Bool {
        answer(for: .server(server)).lines.contains { $0.problem?.action == action }
    }

    /// The same for all repairs that a connection test can ask for.
    package func repairsInFirstLines(about server: String) -> Set<TestProblem.Repair> {
        Set(TestProblem.Repair.allCases.filter { repair in repair.action.map { firstLinesOffer($0, for: server) } ?? false })
    }

    /// The service has a connection and knows the tools, or a test has passed.
    private func hasWorked(_ server: CatalogServerRow) -> Bool {
        if server.isConnected, let tools = server.toolCount, tools > 0 { return true }
        return repos.contains { testResult(of: server.name, in: $0.slug)?.success != nil }
    }

    /// Why nobody can say yet if a server works.
    private func whyUnknown(_ server: CatalogServerRow) -> String {
        // After a restart of the service, an agent that still runs goes on without a new look at the tools.
        if server.isConnected { return "MCPScope is connected to it, but has not seen its tools yet." }
        if server.isRemote { return "MCPScope has not connected to it yet." }
        return controls(of: server).canTest ? "MCPScope starts it when an agent needs it."
            : "Each agent starts it, so MCPScope cannot tell if it works."
    }
}
