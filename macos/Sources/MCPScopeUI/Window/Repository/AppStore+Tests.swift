import Foundation
import MCPScopeCore

extension AppStore {
    /// The result of the last test. Nil before the first one, and as soon as something has changed since.
    public func testResult(of server: String, in repo: String) -> TestResult? {
        TestResult(connectionTest(of: server, in: repo))
    }

    public func isTesting(_ repo: RepoRow) -> Bool {
        repo.servers.contains { connectionTest(of: $0.name, in: repo.slug).isLoading }
    }

    /// When the results on the page were made, such as "Tested at 10:31". The oldest one counts, so that no
    /// result looks newer than it is. Nil without results.
    public func testedText(of repo: RepoRow, now: Date = Date()) -> String? {
        let results = repo.servers.map { connectionTest(of: $0.name, in: repo.slug) }.filter { $0.value != nil || $0.error != nil }
        guard let date = results.compactMap(\.loadedAt).min() else { return nil }
        return Calendar.current.isDate(date, inSameDayAs: now)
            ? "Tested at \(date.formatted(date: .omitted, time: .shortened))"
            : "Tested on \(date.formatted(date: .abbreviated, time: .shortened))"
    }

    /// Why a test of this server cannot pass now. Nil when a test makes sense.
    public func whyNotTested(_ server: RepoServerRow) -> String? {
        if let reason = whyServiceCannotTest { return reason }
        if server.signIn == .byAgent { return "Each agent signs in to \(server.name) on its own, so MCPScope cannot test it." }
        if !server.enabled { return "\(server.name) is off here." }
        if server.isPaused { return "\(server.name) is paused everywhere." }
        if server.signIn == .required { return "\(server.name) is signed out." }
        if server.signIn == .secretMissing { return "The key of \(server.name) is missing." }
        return server.canTestConnection ? nil : "Agents start \(server.name) on their own, so MCPScope cannot test it."
    }

    /// Why nothing in this repository can be tested now.
    public func whyNothingToTest(in repo: RepoRow) -> String? {
        if let reason = whyServiceCannotTest { return reason }
        if repo.servers.contains(where: { whyNotTested($0) == nil }) { return nil }
        return repo.servers.contains(where: \.enabled) ? "None of the servers that are on here can be tested." : "No server is on here."
    }

    private var whyServiceCannotTest: String? {
        if isServiceStarting { return "The service is starting." }
        return snapshot?.brokerReachable == true ? nil : "The service is not running."
    }

    /// Tests the servers of a repository that can be tested, or only those with these names.
    @discardableResult
    public func testConnections(in slug: String, of names: [String]? = nil) -> Task<Void, Never> {
        let servers = (repo(slug)?.servers ?? []).filter { whyNotTested($0) == nil && names?.contains($0.name) != false }.map(\.name)
        // Each row shows at once that its test comes, also when it must wait for its turn.
        for server in servers { self[test: ServerInRepo(server: server, repo: slug)].isLoading = true }
        return Task {
            // Four at a time, because each test starts a process.
            await withTaskGroup(of: Void.self) { group in
                var waiting = servers.makeIterator()
                for _ in 0..<4 {
                    if let server = waiting.next() { group.addTask { await self.testInTurn(server, slug) } }
                }
                while await group.next() != nil {
                    if let server = waiting.next() { group.addTask { await self.testInTurn(server, slug) } }
                }
            }
        }
    }

    /// The user can turn a server off while its test still waits.
    private func testInTurn(_ server: String, _ slug: String) async {
        if let row = repo(slug)?.servers.first(where: { $0.name == server }), whyNotTested(row) == nil {
            await testConnection(of: server, in: slug).value
        } else {
            self[test: ServerInRepo(server: server, repo: slug)].isLoading = false
        }
    }

    /// Repairs what a test has found. A repair makes the old results worthless, so the tests run again after it.
    public func repair(_ repair: TestProblem.Repair, for server: String, in slug: String) {
        let tested = (repo(slug)?.servers ?? []).map(\.name).filter { testResult(of: $0, in: slug) != nil }
        let work: Task<Void, Never>
        switch repair {
        case .rewriteFiles: work = rewriteConfigFiles(of: slug)
        case .startService: work = startService()
        case .restartService: work = restartService()
        case .resume: work = setPaused(false, server: server)
        case .tryAgain:
            testConnection(of: server, in: slug)
            return
        case .signIn:
            signIn(to: server)
            return
        case .enterKey:
            keyRequest = server
            show(.servers(server))
            return
        case .review:
            if let repo = repo(slug) { review(repo) }
            return
        }
        Task {
            await work.value
            testConnections(in: slug, of: tested)
        }
    }

    /// The repair has begun, so a second click makes no sense.
    public func isRepairing(_ repair: TestProblem.Repair, for server: String, in slug: String) -> Bool {
        switch repair {
        case .rewriteFiles: return isPending(.global(.configFiles))
        case .startService, .restartService: return isPending(.global(.service))
        case .resume, .signIn: return isPending(.server(server)) || isSigningIn(to: server)
        case .tryAgain: return connectionTest(of: server, in: slug).isLoading
        case .enterKey, .review: return false
        }
    }
}
