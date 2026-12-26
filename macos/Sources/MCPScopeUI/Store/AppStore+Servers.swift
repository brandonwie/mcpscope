import Foundation
import MCPScopeCore

// MARK: - A server in one repo

extension AppStore {
    /// Turns a server on or off for the agents in one repo. The switch moves at once.
    ///
    /// Also use it to add a server that the repo does not have yet (`availableServers(for:)`), and to
    /// change how the repo gets the server:
    ///
    /// - `exposure: nil` keeps what the repo has. A new server starts in new sessions.
    /// - `.gateway` makes it live in sessions that already run. Ask `canRunLive(_:in:)` first. For a
    ///   command on this Mac that MCPScope may not run yet, the store shows the command and asks for
    ///   approval first. Nothing changes until the user accepts.
    /// - `.native` writes it to the agents' config files, for new sessions.
    ///
    /// `lastSwitch` offers Undo, and `waitsForNewSession(_:in:)` says when running sessions do not see the
    /// change.
    @discardableResult
    public func setServer(_ server: String, in repo: String, on: Bool, exposure: Exposure? = nil) -> Task<Void, Never> {
        setServer(server, in: repo, on: on, exposure: exposure, since: nil)
    }

    /// - Parameter seen: What the user has switched before, for Undo. Nothing changes when something else has the name now.
    @discardableResult
    func setServer(_ server: String, in repo: String, on: Bool, exposure: Exposure?, since seen: Seen?) -> Task<Void, Never> {
        if exposure == .gateway, askToRun(server, in: repo, on: on) { return Task {} }
        return setServer(server, in: repo, on: on, exposure: exposure, since: seen, isApproved: false)
    }

    /// Asks before MCPScope may run the command of a local server. Returns false when nobody has to allow it, and when the
    /// server cannot run live: then the tool says why.
    private func askToRun(_ server: String, in repo: String, on: Bool, after news: String? = nil) -> Bool {
        guard let row = repoServer(server, in: repo), !row.isRemote, row.allowDaemonStdio != true, canRunLive(server, in: repo) else { return false }
        let item = PendingItem.serverInRepo(server: server, repo: repo), seen = seen(item)
        let names = self.server(server)?.envNames ?? []
        let environment = names.isEmpty ? "" : " MCPScope also sets \(names.inWords) in its environment."
        ask("Let MCPScope run \(server)?",
            "MCPScope will run this command on your Mac in the folder of \(repo).\(environment) "
                + "Permission applies to \(server) in every repository and worktree until you withdraw it in Servers. "
                + "Allow it only when you know this command.",
            after: news, command: row.commandPreview.isEmpty ? "(command unavailable)" : row.commandPreview,
            button: on ? "Allow and Turn On" : "Allow", about: item) { [self] in
            setServer(server, in: repo, on: on, exposure: .gateway, since: seen, isApproved: true)
        }
        return true
    }

    /// - Parameter isApproved: The user has allowed the command that he has seen.
    @discardableResult
    private func setServer(_ server: String, in repo: String, on: Bool, exposure: Exposure?, since seen: Seen?,
                           isApproved: Bool) -> Task<Void, Never> {
        let item = PendingItem.serverInRepo(server: server, repo: repo), key = ServerInRepo(server: server, repo: repo)
        let before = self.repo(repo)?.servers.first { $0.name == server }
        let isOnlyMode = before?.enabled == on && exposure != nil
        let isPin = exposure == nil && (before?.inherited == true && before?.enabled == on
            || before == nil && !on && self.server(server)?.defaultEnabled != nil)
        var after = self.seen(item)
        let resetsMode = before == nil || before?.inherited == true
        after.expected = .init(enabled: on, mode: exposure ?? (resetsMode ? .native : nil))
        let text: String
        if isPin {
            text = "\(repo) will keep \(server) \(on ? "on" : "off")"
        } else if isOnlyMode {
            text = "\(server) is \(exposure == .gateway ? "live" : "for new sessions") in \(repo)"
        } else {
            text = "\(server) is \(on ? "on" : "off") in \(repo)"
        }
        let undo = SwitchUndo(
            text: text,
            item: item,
            before: .server(server, repo: repo, wasOn: previousOverride(before, for: server),
                            exposure: exposure == nil ? nil : before?.exposure.flatMap(Exposure.init)),
            seen: after
        )
        remember(undo)
        let outcome = SwitchTiming()
        return change(item, failure: "Could not turn \(server) \(on ? "on" : "off") in \(repo)", edit: {
            $0.snapshot?.setServer(server, in: repo, on: on, exposure: exposure)
            $0.newSessionSwitches.remove(key)
            if outcome.isForNewSessions { $0.newSessionSwitches.insert(key) }
        }) { [self] in
            do {
                if let seen, let news = try await whatChanged(since: seen) {
                    if !isApproved || !askToRun(server, in: repo, on: on, after: news) { post(.warning, news, about: item) }
                    throw CancellationError()
                }
                let result = try await backend.toggle(repo: repo, server: server, enabled: on, exposure: exposure?.rawValue,
                                                      approveStdio: isApproved)
                outcome.isForNewSessions = recordSwitch(result, for: undo, isPin: isPin, isOnlyMode: isOnlyMode)
            } catch {
                forget(undo)
                throw error
            }
        }
    }

    /// A missing folder may have missed a default grant. Undo must restore its effective Off state.
    func previousOverride(_ row: RepoServerRow?, for name: String) -> Bool? {
        guard let row else { return server(name)?.defaultEnabled == true ? false : nil }
        return row.inherited == true ? nil : row.enabled
    }

    final class SwitchTiming { var isForNewSessions = false }

    func recordSwitch(_ result: ToggleResult, for undo: SwitchUndo, isPin: Bool, isOnlyMode: Bool = false) -> Bool {
        recordSwitchRender(result, in: result.repo)
        warn(undo.text, about: undo.item, after: result)
        guard !isPin, result.problem == nil, result.appliesTo != "live",
              result.render?.files.contains(where: \.stillStarts) != true else { return false }
        if !isOnlyMode, let place = switches.firstIndex(where: { $0.id == undo.id }) { switches[place].text += " from the next session" }
        return true
    }

    /// The catalog servers that this repo does not have, for an Add menu.
    public func availableServers(for repo: String) -> [CatalogServerRow] {
        let present = Set(self.repo(repo)?.servers.map(\.name) ?? [])
        return servers.filter { !present.contains($0.name) }
    }

    /// Whether this server can reach sessions of this repo that already run (`Exposure.gateway`).
    public func canRunLive(_ server: String, in repo: String) -> Bool {
        guard let row = repoServer(server, in: repo), let repo = self.repo(repo) else { return false }
        // The gateway serves every agent of the repo.
        return (repo.isGatewayEnabled || row.isGateway) && (!row.isRemote || row.isDaemonProxied) && repo.agents(without: row).isEmpty
    }

    /// The row of the repo, or the row that the server would get there.
    private func repoServer(_ name: String, in repo: String) -> RepoServerRow? {
        self.repo(repo)?.servers.first { $0.name == name }
            ?? server(name).map { RepoServerRow($0, enabled: false, exposure: nil) }
    }
}

// MARK: - Connection test

extension AppStore {
    /// Tests the whole way from the agents' config files through the service to the server. Read the
    /// result with `connectionTest(of:in:)`.
    ///
    /// With `includingPause` the test also pauses the server for a moment and checks that its tools
    /// disappear and come back. Every repo notices that, so ask the user before.
    @discardableResult
    public func testConnection(of server: String, in repo: String, includingPause: Bool = false) -> Task<Void, Never> {
        let key = ServerInRepo(server: server, repo: repo)
        beginTest(key)
        guard includingPause else {
            return load(\.[test: key]) { [backend] in
                try await backend.verify(repo: repo, server: server, killTest: false)
            }
        }
        // It finds out everything that a test on its way would.
        cancelLoad(\.[test: key])
        self[test: key].isLoading = true
        let place = connectionTests[key]?.state?.place
        return change(.serverInRepo(server: server, repo: repo), failure: "Could not test \(server) in \(repo)") { [self] in
            defer { (self[test: key].isLoading, self[test: key].loadedAt) = (false, Date()) }
            let answer: Result<VerifyReport, Error>
            do {
                answer = .success(try await backend.verify(repo: repo, server: server, killTest: true))
            } catch {
                answer = .failure(error)
            }
            // A look during the pause forgets the old test. Both a result and an error belong to the state after it,
            // unless the name now belongs to a different server or repository.
            await reload().value
            guard let state = testedState(of: key), state.place == place else { return }
            connectionTests[key]?.state = state
            switch answer {
            case let .success(report):
                self[test: key].value = report
                self[test: key].error = nil
            case let .failure(error):
                self[test: key].error = describe(error)
                throw error
            }
        }
    }

    /// The last test of this server in this repo. `value.ok` says if it works, `value.failures` why not.
    /// A test that could not run at all has an `error`. The result goes away when the switch, a pause, the
    /// sign-in, the agents, the config files or the service change after the test.
    public func connectionTest(of server: String, in repo: String) -> Loadable<VerifyReport> {
        guard let test = connectionTests[ServerInRepo(server: server, repo: repo)],
              test.state != nil || test.result.isLoading else { return Loadable() }
        return test.result
    }

    subscript(test key: ServerInRepo) -> Loadable<VerifyReport> {
        get { connectionTests[key]?.result ?? Loadable() }
        set { connectionTests[key, default: ConnectionTest()].result = newValue }
    }

    private func beginTest(_ key: ServerInRepo) {
        connectionTests[key, default: ConnectionTest()].state = testedState(of: key)
    }

    private func testedState(of key: ServerInRepo) -> TestedState? {
        guard let repo = repo(key.repo), let server = repo.servers.first(where: { $0.name == key.server }) else { return nil }
        return TestedState(
            service: snapshot?.brokerReachable == true ? snapshot?.instanceID ?? "" : nil,
            agents: Set(repo.vendors), isMissing: repo.isMissing, isOn: server.enabled, isLive: server.isGateway,
            isPaused: server.isPaused, isSignedOut: [.required, .secretMissing].contains(server.signIn),
            isUnknown: server.isUnknownToService,
            fileProblems: attention.filter { $0.repo == key.repo && ($0.isAboutConfigFiles || $0.missesConfigFiles) },
            command: "\(server.effectiveStdioMode) \(server.commandPreview)",
            place: seen(.serverInRepo(server: key.server, repo: key.repo))
        )
    }

    /// Drops the results whose state is gone. The old state can come back, for example after Undo, but the
    /// test did not see what happened in between.
    func forgetOldTests() {
        for (key, test) in connectionTests where test.state != testedState(of: key) { forgetTest(key) }
    }

    /// Drops the results that a change makes old although the status does not show the change, such as a new
    /// key or new config files.
    package func forgetTests(after change: PendingItem) {
        for key in connectionTests.keys {
            switch change {
            case let .repo(id) where isRepo(key.repo, id): forgetTest(key)
            case .server(key.server), .backup, .global(.configFiles), .global(.importing), .global(.migration), .global(.service):
                forgetTest(key)
            default: break
            }
        }
        switch change {
        case let .repo(id):
            refusedFiles = refusedFiles.filter { !isRepo($0.key, id) }
            toggleStarts = toggleStarts.filter { !isRepo($0.key, id) }
        case .backup, .global(.migration):
            refusedFiles = [:]
            toggleStarts = [:]
        default: break
        }
    }

    /// A repo that the user connects again goes by its folder.
    private func isRepo(_ slug: String, _ id: String) -> Bool {
        id == slug || id == repo(slug)?.fullPath
    }

    /// Also ends a test that still runs, because its answer would be about the old state. Only the pause test
    /// goes on: it changes something and must take that back.
    private func forgetTest(_ key: ServerInRepo) {
        guard let test = connectionTests[key] else { return }
        cancelLoad(\.[test: key])
        guard self[test: key].isLoading else { return connectionTests[key] = nil }
        if test.state != nil { connectionTests[key] = ConnectionTest(result: Loadable(isLoading: true)) }
    }
}

/// A connection test, and the state that it looked at.
struct ConnectionTest {
    var result = Loadable<VerifyReport>()
    /// Nil when this state is gone. Then the result says nothing any more.
    var state: TestedState?
}

/// What the status says about everything that a connection test depends on.
struct TestedState: Equatable {
    /// The run of the service, or nil while it does not answer.
    let service: String?
    let agents: Set<String>
    let isMissing, isOn, isLive, isPaused, isSignedOut, isUnknown: Bool
    let fileProblems: [AttentionItem]
    let command: String
    /// The address of the server and the folder of the repo.
    let place: Seen
}

extension RepoServerRow {
    /// Whether `AppStore.testConnection` works for this server. MCPScope can only test what goes through it.
    public var canTestConnection: Bool {
        isRemote ? isDaemonProxied : allowDaemonStdio == true && (isGateway || effectiveStdioMode == "daemon_managed")
    }
}

// MARK: - A server everywhere

extension AppStore {
    /// Pauses a server in every repo at once, or resumes it. The repos keep their own switches.
    /// - Parameter seen: What the user has paused or resumed before, for Undo.
    @discardableResult
    public func setPaused(_ paused: Bool, server: String, since seen: Seen? = nil) -> Task<Void, Never> {
        var now = self.seen(.server(server))
        // With another account it is still the same server.
        now.account = nil
        let scope = self.server(server)?.pauseScope ?? "everywhere"
        let undo = SwitchUndo(text: paused ? "\(server) is paused \(scope)" : "\(server) is no longer paused",
                              item: .server(server), before: .pause(server, wasPaused: !paused), seen: now)
        remember(undo)
        return change(.server(server), failure: "Could not \(paused ? "pause" : "resume") \(server)", edit: {
            $0.snapshot?.setPaused(paused, server: server)
        }) { [self] in
            do {
                try await checkNothingElse(since: seen)
                _ = try await backend.setKill(server: server, killed: paused)
            } catch {
                forget(undo)
                throw error
            }
            // The service has ended an open sign-in. No status shows a pause that the user takes back at once.
            if paused { stopWaiting(for: server) }
        }
    }

    /// Whether MCPScope can pause this server. It cannot when agents run a command directly.
    public func canPause(_ server: String) -> Bool {
        guard let row = self.server(server) else { return false }
        return row.isPaused || (row.isRemote ? row.isDaemonProxied : row.effectiveStdioMode != "direct")
            || repos.contains { repo in
                repo.isGatewayEnabled && repo.servers.contains {
                    $0.name == server && $0.enabled && $0.isGateway && repo.agents(without: $0).count < repo.vendors.count
                }
            }
    }

    /// Why the service can do nothing now, such as pause or test a server. Nil while it answers. Disable the
    /// controls for that, and give this as their help.
    public var serviceObstacle: String? {
        // An older state in which the service runs is the best that anybody knows.
        !isServiceStarting && snapshot?.brokerReachable == true ? nil : "\(serviceState.title)."
    }

    /// Opens the browser to sign in to a remote server. One sign-in serves every repo and every agent.
    ///
    /// `isSigningIn(to:)` is true until the user has finished in the browser. Then the server row shows
    /// the account and a notice says so.
    @discardableResult
    public func signIn(to server: String) -> Task<Void, Never> {
        change(.server(server), failure: "Could not start the sign-in to \(server)") { [self] in
            try checkKeyStore()
            let start: LoginStart
            do {
                start = try await backend.loginBroker(server: wordForTool(server))
            } catch {
                // The service ends an older sign-in before it registers a new one, so that page can be dead by now. When it is not, the
                // status still tells that the user has signed in.
                stopWaiting(for: server)
                throw error
            }
            stopWaiting(for: server)
            guard !start.isNotNeeded else { return postNoSignIn(at: server, refused: start.refusedCall) }
            if start.browserOpened == false { host?.open(try signInPage(start.authURL)) }
            waitForSignIn(to: server)
            post(.info, "Finish the sign-in to \(server) in your browser.", about: .server(server))
        }
    }

    /// A server that lets everybody in can still want a key for one of its tools.
    private func postNoSignIn(at server: String, refused call: RefusedCall?) {
        guard let call else {
            let next = use(of: server).active.isEmpty ? "Turn it on in a repository to use it." : "Agents can use it already."
            return post(.info, "\(server) needs no sign-in. \(next)", about: .server(server))
        }
        let kind = call.tool == nil ? "request" : "tool", name = call.tool ?? call.method
        post(.warning, "\(server) shows its tools to everybody, but it refused the \(kind) “\(name)” (HTTP \(call.httpStatus)).",
             detail: call.offersSignIn ? "Sign in for this \(kind)." : "If this \(kind) needs an API key, save one.", about: .server(server))
    }

    /// The address comes from the service, and in the end from the remote server. macOS would also open a file, a program
    /// or a page of System Settings, so nothing but a web page may go to the browser.
    private func signInPage(_ address: String?) throws -> URL {
        guard let page = address.flatMap(URL.init(string:)), ["https", "http"].contains(page.scheme?.lowercased()),
              page.host()?.isEmpty == false else { throw NoWebPage() }
        return page
    }

    private struct NoWebPage: LocalizedError {
        var errorDescription: String? { "The address of the sign-in page is not a web address." }
    }

    /// The user has a sign-in page for this server open. Show "Waiting for your browser" and let them
    /// start again.
    public func isSigningIn(to server: String) -> Bool {
        // A pause ends the sign-in, and in the app it shows at once.
        signIns[server] != nil && self.server(server)?.isPaused == false
    }

    /// Whether to offer Sign In: the service runs and knows the server, which uses an account that is not signed in.
    public func canSignIn(to server: String) -> Bool {
        guard let row = self.server(server), row.isRemote, row.authTier == "broker", !row.isPaused, !row.isUnknownToService else { return false }
        return ![.signedIn, .notNeeded].contains(row.signIn) && snapshot?.brokerReachable == true
    }

    /// Asks if the saved sign-in of this server should be deleted. `askToRemoveKey(of:)` does the same for a key.
    public func askToSignOut(of server: String, after news: String? = nil) {
        let seen = seen(.server(server))
        ask("Sign out of \(server)?",
            // Some servers also work without an account.
            "MCPScope deletes the saved sign-in from this Mac. No repository and no agent on this Mac can use \(server) with your account "
                + "until you sign in again.",
            after: news, button: "Sign Out", isDestructive: true, about: .server(server)) { [self] in
            change(.server(server), failure: "Could not sign out of \(server)") { [self] in
                try checkKeyStore()
                if let news = try await whatChanged(since: seen) {
                    // The same command would delete a key.
                    guard self.server(server)?.authTier == "broker" else { return post(.warning, news, about: .server(server)) }
                    return askToSignOut(of: server, after: news)
                }
                try await backend.logoutBroker(server: wordForTool(server))
                stopWaiting(for: server)
                post(.success, "Signed out of \(server).", about: .server(server))
            }
        }
    }

    /// The service starts no sign-in that it cannot save, but it knows only when it tries. The status knows it before.
    private func checkKeyStore() throws {
        if let keyObstacle { throw NoKeyStore(errorDescription: keyObstacle) }
    }

    private struct NoKeyStore: LocalizedError {
        let errorDescription: String?
    }

    private func waitForSignIn(to server: String) {
        signIns[server] = OpenSignIn()
        signInTimers[server] = Task {
            try? await Task.sleep(for: timing.signIn)
            guard !Task.isCancelled else { return }
            signIns[server] = nil
        }
    }

    /// Nobody can finish the sign-in in the browser any more, or somebody has.
    private func stopWaiting(for server: String) {
        guard signIns.removeValue(forKey: server) != nil else { return }
        signInTimers.removeValue(forKey: server)?.cancel()
        // It says that the user has to finish the sign-in.
        notices.removeAll { $0.item == .server(server) && $0.kind == .info }
    }

    /// The sign-in ends in the browser, so only the status can tell that it worked. The service also ends one when somebody
    /// pauses, changes or removes the server or signs out of it, no matter where, and when it stops itself. Then the page in the
    /// browser says why.
    func finishSignIns() {
        for (name, start) in signIns {
            let row = server(name), isRunning = snapshot?.brokerReachable == true
            let now = OpenSignIn(server: seen(.server(name)), service: snapshot?.instanceID, hasOldAccount: row?.tokenExpiresAt != nil)
            if row?.signIn == .signedIn {
                stopWaiting(for: name)
                post(.success, "Signed in to \(name).", about: .server(name))
            } else if row?.isPaused != false || !isRunning || start.server != nil && start != now {
                stopWaiting(for: name)
            } else if start != now {
                signIns[name] = now
            }
        }
    }
}

/// A sign-in that the user has to finish in the browser.
struct OpenSignIn: Equatable {
    /// The server and the run of the service that it belongs to. The first status after the start tells both, because what the
    /// page showed at the click can be older.
    var server: Seen?
    var service: String?
    /// The server does not accept the saved account any more. A sign-out deletes that one.
    var hasOldAccount = false
}

extension ServerFacts {
    var pauseScope: String { effectiveStdioMode == "direct" ? "for Live sessions" : "everywhere" }
    var pauseButton: String { isPaused ? "Resume" : effectiveStdioMode == "direct" ? "Pause Live Access" : "Pause Everywhere" }
}

// MARK: - The new position of a switch

extension StatusSnapshot {
    mutating func setServer(_ name: String, in slug: String, on: Bool, exposure: Exposure?) {
        guard let r = repos.firstIndex(where: { $0.slug == slug }) else { return }
        if let s = repos[r].servers.firstIndex(where: { $0.name == name }) {
            repos[r].servers[s].enabled = on
            if repos[r].servers[s].inherited == true { repos[r].servers[s].inherited = false }
            if let exposure {
                repos[r].servers[s].exposure = exposure.rawValue
                repos[r].servers[s].killed = catalog.first { $0.name == name }?.killed ?? false
            }
        } else if let server = catalog.first(where: { $0.name == name }) {
            var row = RepoServerRow(server, enabled: on, exposure: (exposure ?? .native).rawValue)
            row.inherited = server.defaultEnabled.map { _ in false }
            repos[r].servers.insert(row, at: repos[r].servers.firstIndex { $0.name > name } ?? repos[r].servers.endIndex)
        }
        if let c = catalog.firstIndex(where: { $0.name == name }) {
            catalog[c].usedBy = (catalog[c].usedBy.filter { $0 != slug } + (on ? [slug] : [])).sorted()
        }
    }

    /// Catalog entries can share one account in the service. A pause stops all of them.
    mutating func setPaused(_ paused: Bool, server name: String) {
        guard let key = catalog.first(where: { $0.name == name })?.brokerKey else { return }
        for c in catalog.indices where catalog[c].brokerKey == key { catalog[c].killed = paused }
        for r in repos.indices {
            for s in repos[r].servers.indices where repos[r].servers[s].brokerKey == key {
                repos[r].servers[s].killed = paused
            }
        }
        guard paused else { return attention.removeAll { $0.isPause && $0.server == name } }
        // The CLI says the same in a moment, when somebody uses the server. The item stands at its place already.
        guard let server = catalog.first(where: { $0.name == name }), !server.usedBy.isEmpty else { return }
        let direct = repos.filter { repo in
            !repo.isReadOnly && repo.servers.contains { $0.name == name && $0.enabled && $0.runsDirectly }
        }.map(\.slug)
        let users = server.usedBy.filter { !direct.contains($0) }
        let exception = direct.isEmpty ? "" : " It still works in \(direct.inWords), where agents run it directly. Turn it off there and end running chats."
        attention.removeAll { $0.server == name && !$0.isRemark }
        attention.insert(
            AttentionItem(code: "server_paused", severity: .info, title: "\(name) is paused \(server.pauseScope)",
                          detail: "Agents in \(users.inWords) cannot use it until you resume it.\(exception)", server: name,
                          repos: direct.isEmpty ? nil : users,
                          action: .resume, command: "mcpscope resume \(name)"),
            at: attention.firstIndex { $0.isPause && ($0.server ?? "") > name } ?? attention.endIndex
        )
    }
}
