import MCPScopeCore

// What the connection tests say about one server.
extension AppStore {
    /// The last test of a server in a repository. Nil before the first one, while the server is off there, and when a
    /// newer state shows that the test says nothing any more: somebody has signed in since then, or has paused the server.
    public func testSummary(of server: CatalogServerRow, in repo: RepoRow) -> TestSummary? {
        let test = connectionTest(of: server.name, in: repo.slug)
        // After an error the value is from a test before it.
        guard let time = test.loadedAt, repo.row(for: server).enabled,
              var summary = test.error.map({ TestSummary(error: $0) }) ?? test.value.map({ TestSummary($0) }) else { return nil }
        summary.time = time
        guard let lastUpdated, lastUpdated > time else { return summary }
        if summary.works { return snapshot?.brokerReachable == true && state(of: server) == nil ? summary : nil }
        summary.reasons.removeAll { isGone($0, for: server) }
        return summary.reasons.isEmpty ? nil : summary
    }

    /// The reasons why a test failed, each with the button that stands below it. One click helps against all reasons
    /// with the same remedy, so the button is at the last of them.
    public func reasons(of summary: TestSummary, for server: CatalogServerRow) -> [(reason: TestSummary.Reason, button: TestSummary.Remedy?)] {
        summary.reasons.map { reason in
            let isLast = summary.reasons.last { $0.remedy == reason.remedy } == reason
            let isThere = reason.remedy.action.map { firstLinesOffer($0, for: server.name) } ?? false
            return (reason, isLast && !isThere ? reason.remedy : nil)
        }
    }

    /// The repositories where the last test failed.
    public func failedTests(of server: CatalogServerRow) -> [String] {
        repos.filter { testSummary(of: server, in: $0)?.works == false }.map(\.slug)
    }

    public func isTesting(_ server: CatalogServerRow) -> Bool {
        repos.contains { connectionTest(of: server.name, in: $0.slug).isLoading }
    }

    private func isGone(_ reason: TestSummary.Reason, for server: CatalogServerRow) -> Bool {
        switch reason.remedy {
        case .signIn: return server.signIn == .signedIn
        case .enterKey: return server.signIn == .secretStored
        case .resume: return !server.isPaused
        case .startService: return snapshot?.brokerReachable == true
        // The state says only of a remote server whether the service knows it.
        case .restartService: return server.isRemote && !server.isUnknownToService
        case .rewriteFiles, .openRepository, .testAgain: return false
        }
    }
}

// MARK: - Remedies

extension TestSummary.Remedy {
    public var title: String {
        switch self {
        case .rewriteFiles: return "Rewrite Config Files"
        case .startService: return "Start"
        case .restartService: return "Restart Service"
        case .resume: return "Resume"
        case .signIn: return "Sign In"
        case .enterKey: return "Enter Key…"
        case .openRepository: return "Show Repository"
        case .testAgain: return "Test Again"
        }
    }

    /// The same remedy in the list of problems.
    var action: AttentionItem.Action? {
        switch self {
        case .startService: return .startService
        case .restartService: return .restartService
        case .resume: return .resume
        case .signIn: return .signIn
        case .enterKey: return .setHeader
        case .rewriteFiles, .openRepository, .testAgain: return nil
        }
    }
}

extension AppStore {
    /// Does what helps after a failed test. Then the old result says nothing any more, so the test runs again.
    @discardableResult
    public func apply(_ remedy: TestSummary.Remedy, to server: String, in repo: String) -> Task<Void, Never> {
        let work: Task<Void, Never>?
        switch remedy {
        case .rewriteFiles: work = rewriteConfigFiles()
        case .startService: work = startService()
        case .restartService: work = restartService()
        case .resume: work = setPaused(false, server: server)
        case .testAgain: work = nil
        // The browser, the form and the page of the repository end later.
        case .signIn: return signIn(to: server)
        case .enterKey, .openRepository:
            if remedy == .enterKey { keyRequest = server } else { show(.repos(repo)) }
            return Task {}
        }
        return Task {
            await work?.value
            await testConnection(of: server, in: repo).value
        }
    }

    /// The remedy or the test after it runs already, so a second click makes no sense.
    public func isApplying(_ remedy: TestSummary.Remedy, to server: String, in repo: String) -> Bool {
        let isTesting = connectionTest(of: server, in: repo).isLoading
        switch remedy {
        case .rewriteFiles: return isTesting || isPending(.global(.configFiles))
        case .startService, .restartService: return isTesting || isPending(.global(.service))
        case .resume, .signIn, .enterKey: return isTesting || isPending(.server(server)) || isSigningIn(to: server)
        case .testAgain: return isTesting
        case .openRepository: return false
        }
    }
}
