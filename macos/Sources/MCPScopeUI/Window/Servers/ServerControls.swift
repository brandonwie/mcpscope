import MCPScopeCore

/// What a person can do with one server.
///
/// A control that can never work for this kind of server is missing. A control that only cannot work now is there,
/// and an obstacle says why.
public struct ServerControls: Equatable, Sendable {
    public enum Key: Equatable, Sendable { case enter, replace, insteadOfSignIn }

    /// Why the service cannot do anything now. It stops a pause, a test and the clearing of the cache.
    public let serviceObstacle: String?
    /// True where MCPScope can stop the server for all agents. It also resumes.
    public let canPause: Bool

    /// True when the requests go through MCPScope. So it can test the server, and it has a cache for it. A test goes the
    /// way of an agent, so it needs a repository.
    public let canTest: Bool
    public let canClearCache: Bool
    /// The repositories where the server is on, for a test.
    public let testRepos: [String]
    /// Why no test can pass now.
    public let testObstacle: String?

    /// The form for a key. A remote server that uses a sign-in can use a key instead. It works without the service too.
    public let key: Key?
    /// Why MCPScope can neither save nor remove a key or a sign-in now. A damaged key store stops this as it stops the service.
    public let keyObstacle: String?
    /// MCPScope may run the command of this local server, and the user can take that back.
    public let canWithdrawPermission: Bool
    /// The repositories where the server could run live, after the user has allowed its command.
    public let permissionRepos: [String]
}

extension AppStore {
    /// Why MCPScope can neither save nor remove a key or a sign-in now.
    package var keyObstacle: String? { startObstacle.map { "\($0.title)." } }

    public func controls(of server: CatalogServerRow) -> ServerControls {
        let rows = repos.compactMap { repo in repo.servers.first { $0.name == server.name }.map { (repo: repo.slug, server: $0) } }
        let writable = Set(repos.filter { !$0.isReadOnly && !$0.isMissing }.map(\.slug))
        let testable = rows.filter { !$0.server.isGlobalCovered && $0.server.canTestConnection && writable.contains($0.repo) }
        let isAllowed = server.allowDaemonStdio == true
        let isProxied = server.isRemote
            ? server.isDaemonProxied
            : isAllowed && (server.effectiveStdioMode == "daemon_managed" || rows.contains { $0.server.isGateway })
        let testRepos = testable.filter(\.server.enabled).map(\.repo)
        let whyNoRepo = use(of: server.name).all.isEmpty ? "It is off in every repository." : "No agent gets it from MCPScope."

        return ServerControls(
            serviceObstacle: serviceObstacle,
            canPause: canPause(server.name),
            canTest: isProxied && (!server.isGlobal || !testRepos.isEmpty),
            canClearCache: isProxied,
            testRepos: testRepos,
            testObstacle: serviceObstacle ?? accountObstacle(of: server) ?? (testRepos.isEmpty ? whyNoRepo : nil),
            key: key(of: server),
            keyObstacle: keyObstacle,
            canWithdrawPermission: !server.isRemote && isAllowed,
            permissionRepos: server.isRemote || isAllowed
                ? [] : repos.map(\.slug).filter { writable.contains($0) && canRunLive(server.name, in: $0) }
        )
    }

    private func key(of server: CatalogServerRow) -> ServerControls.Key? {
        switch server.authTier {
        case "vaulted_header" where server.isRemote: return server.signIn == .secretStored ? .replace : .enter
        case "broker" where server.isRemote: return .insteadOfSignIn
        default: return nil
        }
    }

    private func accountObstacle(of server: CatalogServerRow) -> String? {
        if server.isPaused { return "It is paused." }
        if server.isUnknownToService { return isServiceNew ? "The service is still loading it." : "The service has not loaded it." }
        switch server.signIn {
        case .required: return "It is signed out."
        case .secretMissing: return "Its key is missing."
        default: return nil
        }
    }

    /// Asks before the pause test, because every repository notices it.
    public func askToTestPause(of server: String, in repo: String, after news: String? = nil) {
        let item = PendingItem.serverInRepo(server: server, repo: repo), seen = seen(item)
        ask("Test the pause of \(server)?",
            "MCPScope pauses \(server) in every repository for a few seconds and then turns it on again. Agents that use it "
                + "at that moment get an error.",
            after: news, button: "Run Test", about: .server(server)) { [self] in
            change(item, failure: "Could not test \(server) in \(repo)") { [self] in
                if let news = try await whatChanged(since: seen) { return askToTestPause(of: server, in: repo, after: news) }
                testConnection(of: server, in: repo, includingPause: true)
            }
        }
    }
}
