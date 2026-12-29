import Foundation
import MCPScopeCore

extension AppStore {
    /// The result of the last test. Nil before the first one, and as soon as something has changed since.
    public func testResult(of server: String, in repo: String) -> TestResult? {
        TestResult(connectionTest(of: server, in: repo), refused: filesThatStay(in: repo))
    }

    /// What the last rewrite has left alone, or what the next one would, when it has no other file to write. The page has looked
    /// at the files, so it knows before the first click that this would change nothing.
    func filesThatStay(in slug: String) -> [ConfigFile] {
        if let refused = refusedFiles[slug] { return refused }
        guard configFiles.error == nil, let files = configFiles.value?.files.filter({ $0.repo == slug }) else { return [] }
        return files.contains { $0.state == .outOfDate } ? [] : files.filter(\.isLeftAlone)
    }

    /// The servers whose last test has found this problem.
    private func servers(with problem: TestProblem, in slug: String) -> [String] {
        (repo(slug)?.servers ?? []).map(\.name).filter { testResult(of: $0, in: slug)?.problems.contains(problem) == true }
    }

    /// The problem whose button is the prominent one of the page. Nil while the first line has another problem.
    public func firstTestProblem(in repo: RepoRow) -> TestProblem? {
        guard answer(for: .repo(repo.slug)).headline.id == Answer.Line.failedTests else { return nil }
        let results = repo.servers.compactMap { testResult(of: $0.name, in: repo.slug) }
        return SharedFindings(results).problems.first ?? results.compactMap(\.problems.first).first
    }

    public func isTesting(_ repo: RepoRow) -> Bool {
        repo.servers.contains { connectionTest(of: $0.name, in: repo.slug).isLoading }
    }

    public func isTesting(_ server: CatalogServerRow) -> Bool {
        repos.contains { connectionTest(of: server.name, in: $0.slug).isLoading }
    }

    /// The repositories where the last test of a server failed.
    public func failedTests(of server: CatalogServerRow) -> [String] {
        repos.map(\.slug).filter { testResult(of: server.name, in: $0)?.problems.isEmpty == false }
    }

    /// When the results on the page were made, such as "Tested at 10:31". The oldest one counts, so that no
    /// result looks newer than it is. Nil without results.
    public func testedText(of repo: RepoRow, now: Date = Date()) -> String? {
        let results = repo.servers.map { connectionTest(of: $0.name, in: repo.slug) }.filter { $0.value != nil || $0.error != nil }
        return results.compactMap(\.loadedAt).min().map { TestResult.when($0, now: now) }
    }

    /// Why a test of this server cannot pass now. Nil when a test makes sense.
    public func whyNotTested(_ server: RepoServerRow) -> String? {
        if server.isGlobalCovered { return "This server uses Global. A project test would use a different connection." }
        if let serviceObstacle { return serviceObstacle }
        if server.signIn == .byAgent { return "Each agent signs in to \(server.name) on its own, so MCPScope cannot test it." }
        if !server.enabled { return "\(server.name) is off here." }
        if server.isPaused { return "\(server.name) is paused \(server.pauseScope)." }
        if server.signIn == .required { return "\(server.name) is signed out." }
        if server.signIn == .secretMissing { return "The key of \(server.name) is missing." }
        return server.canTestConnection ? nil : "Agents start \(server.name) on their own, so MCPScope cannot test it."
    }

    /// Why nothing in this repository can be tested now.
    public func whyNothingToTest(in repo: RepoRow) -> String? {
        if let serviceObstacle { return serviceObstacle }
        if repo.servers.contains(where: { whyNotTested($0) == nil }) { return nil }
        return repo.servers.contains(where: \.enabled) ? "None of the servers that are on here can be tested." : "No server is on here."
    }

    /// Tests the servers of a repository that can be tested, or only those with these names.
    @discardableResult
    public func testConnections(in slug: String, of names: [String]? = nil) -> Task<Void, Never> {
        let servers = (repo(slug)?.servers ?? []).filter { whyNotTested($0) == nil && names?.contains($0.name) != false }.map(\.name)
        // Each row shows at once that its test comes, also when it must wait for its turn.
        for server in servers { self[test: ServerInRepo(server: server, repo: slug)].isLoading = true }
        // The user may have repaired a config file since somebody has looked.
        if configFiles.hasEnded, !configFiles.isLoading { loadConfigFiles() }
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
            // The user has repaired the refused files. When the problem comes back, it has another cause.
            if !servers.isEmpty, let files = refusedFiles[slug], self.servers(with: .refused(files), in: slug).isEmpty { refusedFiles[slug] = nil }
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

    /// Work that makes the results of a repository worthless. The same tests run again after it.
    @discardableResult
    func repeatTests(in slug: String, after work: @autoclosure () -> Task<Void, Never>) -> Task<Void, Never> {
        // First, because the results can go away as soon as the work begins.
        let tested = (repo(slug)?.servers ?? []).map(\.name).filter { testResult(of: $0, in: slug) != nil }
        let work = work()
        return Task {
            await work.value
            await testConnections(in: slug, of: tested).value
        }
    }

    /// Repairs what a test has found, for every server with this problem.
    public func repair(_ problem: TestProblem, in slug: String) {
        let servers = servers(with: problem, in: slug)
        guard let server = servers.first else { return }
        switch problem.repair {
        case .rewriteFiles: rewriteConfigFiles(of: slug)
        case .startService: repeatTests(in: slug, after: startService())
        case .restartService: repeatTests(in: slug, after: restartService())
        case .resume: repeatTests(in: slug, after: setPaused(false, server: server))
        case .signIn: signIn(to: server)
        case .enterKey: enterKey(of: server)
        case .review: if let repo = repo(slug) { review(repo) }
        case .tryAgain: testConnections(in: slug, of: servers)
        }
    }

    /// The repair has begun, so a second click makes no sense.
    public func isRepairing(_ problem: TestProblem, in slug: String) -> Bool {
        switch problem.repair {
        case .rewriteFiles: return isPending(.global(.configFiles))
        case .startService, .restartService: return isPending(.global(.service))
        case .resume, .signIn: return servers(with: problem, in: slug).contains { isPending(.server($0)) || isSigningIn(to: $0) }
        case .tryAgain: return servers(with: problem, in: slug).contains { connectionTest(of: $0, in: slug).isLoading }
        case .enterKey, .review: return false
        }
    }
}
