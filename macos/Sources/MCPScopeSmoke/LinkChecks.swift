import Foundation
import MCPScopeCore
import MCPScopeUI

// What the app gives to the command line tool, and what it makes of the answer.
@MainActor
extension MCPScopeSmoke {
    static func checkLinkToTool() async throws {
        try await checkWordsBehindFlags()
        try await checkAnswersThatSayNothing()
        try await checkAnswersNextToErrors()
        try await checkSettingsAheadOfFiles()
        try await checkSettingsAheadOfService()
        try await checkOlderTool()
        try await checkNamesThatAreIDs()
        try await checkClosedAgents()
        try await checkMissingSettings()
    }

    // MARK: The command line

    /// The commands that take a word from a person or a file, all with the same word.
    private static func commands(_ cli: CLIRunner, _ word: String) -> [(name: String, run: () async throws -> Void)] {
        [
            ("toggle", { _ = try await cli.toggle(repo: word, server: word, enabled: true, exposure: "gateway", approveStdio: true) }),
            ("kill", { _ = try await cli.setKill(server: word, killed: true) }),
            ("login", { try await cli.loginBroker(server: word) }),
            ("logout", { try await cli.logoutBroker(server: word) }),
            ("verify", { _ = try await cli.verify(repo: word, server: word, killTest: false) }),
            ("pause test", { _ = try await cli.verify(repo: word, server: word, killTest: true) }),
            ("scan", { _ = try await cli.scan(rootPath: word) }),
            ("adopt", { _ = try await cli.adopt(repoPath: word, agents: ["claude"], confirm: ["worktree"], dryRun: true) }),
            ("remove-repo", { _ = try await cli.removeRepo(slug: word, clean: true) }),
            ("trust", { _ = try await cli.trustCodex(repoPath: word) }),
            ("restore", { _ = try await cli.restore(backupID: word) }),
            ("add a remote server", { try await cli.addServer(NewServer(name: word, address: .remote(url: word, keyHeader: "X-Api-Key"), key: "example")) }),
            ("add a local server", { try await cli.addServer(NewServer(name: word, address: .local(command: [word], environment: ["LEVEL": "1"]))) }),
            ("remove", { _ = try await cli.removeServer(name: word) }),
            ("off --remove", { _ = try await cli.takeOff(server: word, repo: "web-app") }),
            ("agents", { _ = try await cli.setAgents(repo: "web-app", agents: [word]) }),
            ("disallow", { _ = try await cli.disallow(server: word) }),
            ("set-header", { try await cli.storeKey(server: word, header: word, key: "example", replacesSignIn: true) }),
            ("clear-headers", { try await cli.removeKeys(of: word) }),
            ("backups delete", { _ = try await cli.deleteBackups(ids: [word]) }),
        ]
    }

    /// Among the flags, a header with the name -h asks for the help of the command. That ends well and changes nothing.
    private static func checkWordsBehindFlags() async throws {
        try await withFolder { folder in
            let log = folder.appendingPathComponent("arguments").path
            let cli = try CLIRunner(binaryURL: script("printf '%s\\n' \"$@\" > '\(log)'", in: folder), manifestPath: "/tmp/manifest.json")
            for command in commands(cli, "-h") {
                _ = try? await command.run()
                let arguments = try String(contentsOfFile: log, encoding: .utf8).split(separator: "\n").map(String.init)
                guard let end = arguments.firstIndex(of: "--") else { throw Failure(description: "\(command.name) has no end of its flags: \(arguments)") }
                try expect(!arguments[..<end].contains("-h") && arguments[end...].contains("-h")
                    && !arguments[(end + 1)...].contains { $0.hasPrefix("--") && $0 != "--" }, "\(command.name) with its flags first: \(arguments)")
            }
        }
    }

    /// Only the JSON of a command says that it has worked. Its help does not, and neither does an empty answer.
    private static func checkAnswersThatSayNothing() async throws {
        try await withFolder { folder in
            for text in ["", "echo 'Usage: mcpscope vault set-header <server> <header>'", "echo '{}'"] {
                for command in commands(try CLIRunner(binaryURL: script(text, in: folder)), "notion") where command.name != "login" {
                    // An object without the list says that no backup is deleted, and the page keeps them all.
                    if command.name == "backups delete", text.contains("{}") { continue }
                    var worked = true
                    do { try await command.run() } catch { worked = false }
                    try expect(!worked, "no success of \(command.name) after “\(text)”")
                }
            }
            func signOut(_ answer: String) async throws { try await CLIRunner(binaryURL: script("echo '\(answer)'", in: folder)).logoutBroker(server: "notion") }
            try await signOut(#"{"server": "notion", "logged_out": true}"#)
            do {
                try await signOut(#"{"server": "notion", "logged_out": false}"#)
                try expect(false, "no success without a sign-in")
            } catch let error as LocalizedError {
                try expect(error.errorDescription == "notion has no sign-in here.", "why nothing changed: \(error)")
            }
        }
    }

    // MARK: An answer and an error

    /// Some commands print their answer and also end with an error. When the answer looks fine, only stderr has the reason.
    private static func checkAnswersNextToErrors() async throws {
        try await withFolder { folder in
            func cli(_ answer: String) throws -> CLIRunner {
                try CLIRunner(binaryURL: script("echo '\(answer)'; echo 'mcpscope: permission denied' >&2; exit 1", in: folder))
            }
            func says(_ what: String, _ run: () async throws -> Void) async throws {
                do {
                    try await run()
                    try expect(false, "an error of \(what)")
                } catch let CLIRunnerError.executionFailed(code, stderr) {
                    try expect(code == 1 && stderr.contains("permission denied"), "the reason of \(what), not: \(stderr)")
                }
            }
            func file(_ status: String) -> String { #"{"repo": "web-app", "vendor": "claude", "path": "/tmp/web-app/.mcp.json", "status": "\#(status)"}"# }

            let fine = try cli(#"{"actions": [\#(file("unchanged"))], "refused": false}"#)
            try await says("a rewrite") { _ = try await fine.renderAll() }
            try await says("a look at the files") { _ = try await fine.checkConfigFiles() }
            try await says("a rewrite of one repository") { try await fine.render(repo: "web-app") }
            for status in ["refused_drift", "drift"] {
                let report = try cli(#"{"actions": [\#(file(status))]}"#)
                let files = try await report.renderAll().files + report.checkConfigFiles().files
                try expect(files.map(\.status) == [status, status], "a report that names the problem: \(files)")
            }
            // It wrote some files, left one alone, and could not write the next one.
            let stopped = try cli(#"{"actions": [\#(file("refused_drift"))], "error": "docs-site: permission denied"}"#)
            let partial = try await stopped.renderAll()
            try expect(partial.error == "docs-site: permission denied" && partial.files.count == 1, "both parts of the answer: \(partial)")
            try await says("a look that has not seen all files") { _ = try await stopped.checkConfigFiles() }

            let checks = try cli(#"{"ok": true, "checks": []}"#)
            try await says("the health checks") { _ = try await checks.doctor() }
            let unknown = try await cli(#"{"ok": false, "checks": []}"#).doctor()
            try expect(!unknown.ok, "checks that name the problem")

            let refused = try cli(#"{"repo": "web-app", "server": "linear", "enabled": true, "exposure": "", "render": {"refused": true}}"#)
            try await says("a switch that changed nothing") { _ = try await refused.toggle(repo: "web-app", server: "linear", enabled: true) }
            let kept = try cli(#"{"server": "playwright", "allowed": false, "changed_repos": [], "left": [], "notes": []}"#)
            try await says("a tool that does not say what follows later") { _ = try await kept.disallow(server: "playwright") }
        }
    }

    /// The tool saves the settings first. When a config file or the service does not follow, the change has still happened: the
    /// app may not say that it could not do it, and it says what is missing.
    private static func checkSettingsAheadOfFiles() async throws {
        let reason = "the settings changed, but not every config file did: web-app: permission denied. Try the rest again with: mcpscope render"
        let sentence = "The settings changed, but not every config file did: web-app: permission denied. Try the rest again."
        try await withFolder { folder in
            func cli(_ answer: String) throws -> CLIRunner {
                try CLIRunner(binaryURL: script("echo '\(answer)'; echo 'mcpscope: \(reason)' >&2; exit 1", in: folder))
            }
            let changed = try cli(#"{"repo": "web-app", "server": "linear", "enabled": false, "exposure": "native", "applies_to": "live", "outdated": "\#(reason)"}"#)
            let off = try await changed.toggle(repo: "web-app", server: "linear", enabled: false), gone = try await changed.takeOff(server: "linear", repo: "web-app")
            try expect(off.outdated == reason && gone == off, "a switch that a file does not have: \(off)")
            let withdrawn = try await cli(#"{"server": "playwright", "changed_repos": ["web-app"], "outdated": "\#(reason)"}"#).disallow(server: "playwright")
            try expect(withdrawn.changedRepos == ["web-app"] && withdrawn.outdated == reason, "a permission that is gone: \(withdrawn)")
            let late = try await cli(#"{"server": "playwright", "changed_repos": [], "still_runs": "\#(reason)"}"#).disallow(server: "playwright")
            try expect(late.stillRuns == reason, "a command that can still run: \(late)")
        }

        let cli = FakeBackend(), store = AppStore(backend: cli, preferences: AppPreferences(defaults: MemoryDefaults()))
        await store.refresh().value
        cli.outdated = reason
        await store.setServer("notion", in: "docs-site", on: true).value
        try expect(store.notices.last?.kind == .warning && store.notices.last?.detail == sentence
            && store.notices.last?.text == "notion is on in docs-site, but not every config file is up to date.", "the switch: \(store.notices)")
        try expect(store.lastSwitch?.text.hasPrefix("notion is on in docs-site") == true, "a way back: \(String(describing: store.lastSwitch))")
        await store.takeOff("notion", from: "docs-site").value
        try expect(store.notices.last?.text == "notion is no longer in docs-site, but not every config file is up to date."
            && store.lastSwitch?.text == "notion is no longer in docs-site", "a server that is off the list: \(store.notices)")
        await store.disallowCommand(of: "playwright").value
        try expect(store.notices.last?.kind == .warning && store.notices.last?.text == "MCPScope no longer runs the command of playwright."
            && store.notices.last?.detail?.hasSuffix(sentence) == true, "the permission: \(store.notices)")
        (cli.outdated, cli.stillRuns) = (nil, "the command of playwright can still run, because the MCPScope service does not answer")
        await store.disallowCommand(of: "playwright").value
        try expect(store.notices.last?.kind == .warning
            && store.notices.last?.text == "The permission of playwright is gone, but its command can still run."
            && store.notices.last?.detail?.hasPrefix("The command of playwright can still run, because the MCPScope service does not answer") == true,
                   "a service that does not have the change: \(store.notices)")
    }

    private static func checkSettingsAheadOfService() async throws {
        // A service which has not taken the new settings is a different problem, and both can happen at once.
        let service = "the service did not accept the settings"
        for late in [false, true] {
            let file = late ? #", "outdated": "permission denied""# : ""
            let answer = #"{"repo":"web-app","server":"notion","enabled":false,"applies_to":"new_sessions","problem":"\#(service)"\#(file)}"#
            try await withFolder { folder in
                let tool = try CLIRunner(binaryURL: script("echo 'warning before the answer' >&2; echo '\(answer)'; exit \(late ? 1 : 0)", in: folder))
                let result = try await tool.toggle(repo: "web-app", server: "notion", enabled: false)
                let fields = try JSONSerialization.jsonObject(with: JSONEncoder().encode(result)) as? [String: Any]
                try expect(fields?["problem"] as? String == service, "the reason a service did not follow the switch")
            }
        }

        let cli = FakeBackend(), store = AppStore(backend: cli, preferences: AppPreferences(defaults: MemoryDefaults()))
        await store.refresh().value
        cli.switchProblem = service
        await store.setServer("notion", in: "web-app", on: false).value
        let item = PendingItem.serverInRepo(server: "notion", repo: "web-app")
        try expect(store.failure(of: item)?.detail == "The service did not accept the settings"
            && store.lastSwitch?.text == "notion is off in web-app" && !store.waitsForNewSession("notion", in: "web-app"),
                   "the saved switch, with Undo but no promise about the next session: \(store.notices)")
        cli.outdated = "the config file is missing"
        await store.takeOff("notion", from: "web-app").value
        try expect(store.failure(of: item)?.detail == "The service did not accept the settings\nThe config file is missing"
            && store.lastSwitch?.text == "notion is no longer in web-app", "both reasons: \(store.notices)")
    }

    /// The app can work with a tool that is on this Mac already. One before 0.4 does not list what is wrong.
    private static func checkOlderTool() async throws {
        try await withFolder { folder in
            @MainActor func answer(_ more: String) async throws -> Answer {
                let notion = #""name": "notion", "transport": "http", "auth_tier": "shared_oauth", "broker_alive": false, "killed": false"#
                let status = """
                    {"version": "0.3.0", "manifest_path": "/tmp/manifest.json", "broker_transport": "offline", "broker_url": "", \(more), \
                    "catalog": [{\(notion), "oauth_status": "daemon_offline"}], "repos": [{"slug": "web-app", "path": "/tmp/web-app", \
                    "vendors": ["claude"], "servers": [{\(notion), "oauth_status": "daemon_offline", "enabled": true}]}]}
                    """
                let store = AppStore(backend: try CLIRunner(binaryURL: script("[ \"$1\" = status ] && echo '\(status)'", in: folder)),
                                     preferences: AppPreferences(defaults: MemoryDefaults()))
                await store.refresh().value
                try expect(store.loadError == nil, "the state of an older tool: \(store.loadError ?? "")")
                return store.answer()
            }
            let stopped = try await answer(#""broker_reachable": false"#)
            try expect(stopped.headline.title == "The service is not running" && stopped.headline.problem?.action == .startService,
                       "a service that does not run: \(stopped)")
            let running = try await answer(#""broker_reachable": true"#)
            try expect(running.lines.allSatisfy { $0.problem == nil }, "a service that runs: \(running)")
            let newer = try await answer(#""broker_reachable": false, "cli_version": "0.4.0", "attention": []"#)
            try expect(newer.lines.allSatisfy { $0.problem == nil }, "a tool that says itself what is wrong: \(newer)")
        }
    }

    // MARK: Names

    /// The ID of one server can be the name of another one. The tool looks for a name first, so the app gives it the name.
    private static func checkNamesThatAreIDs() async throws {
        let cli = FakeBackend()
        cli.serverFacts = ["notion": ["broker_id": "linear"], "linear": ["broker_id": "linear-2"], "playwright": ["broker_id": "browser-live"]]
        cli.signedOut = []
        let store = AppStore(backend: cli, host: FakeHost(), preferences: AppPreferences(defaults: MemoryDefaults()))
        await store.refresh().value
        cli.calls = []
        store.askToSignOut(of: "notion")
        store.confirmation.map(store.accept)
        try await eventually("a sign-out") { store.notices.last?.text == "Signed out of notion." }
        await store.signIn(to: "notion").value
        await store.clearCache(of: "notion").value
        let sent = cli.calls.filter { !["status", "activity"].contains($0) }
        try expect(sent == ["logout notion", "login notion", "clear notion"], "the server that the person has chosen, not: \(sent)")
        cli.cliVersion = nil
        cli.revision += 1
        await store.refresh().value
        await store.clearCache(of: "notion").value
        try expect(cli.calls.last { $0.hasPrefix("clear") } == "clear linear", "a tool before 0.4 gets the ID, not: \(cli.calls)")

        // A request has the ID, also one to a command on this Mac.
        let events: [ActivityEvent] = try ["linear", "browser-live"].map {
            try decode(#"{"timestamp": "2026-01-02T03:04:05Z", "server": "\#($0)", "method": "tools/list"}"#)
        }
        try expect(events.map(store.serverName) == ["notion", "playwright"], "the names of the servers: \(events.map(store.serverName))")
        // MCPScope writes an entry about the files of a repository too, and a server can have the name of that repository.
        let update: ActivityEvent = try decode(#"{"timestamp": "2026-01-02T03:04:05Z", "server": "browser-live", "repo": "browser-live", "method": "worktree/sync"}"#)
        try expect(store.requests(events + [update], to: "playwright") == [events[1]] && store.requests(events, to: "linear").isEmpty,
                   "the requests to one server")
    }

    // MARK: Agents that may not use a server

    /// The gateway serves every agent of a repository. So the tool refuses Live for a server that one of them may not use.
    private static func checkClosedAgents() async throws {
        let cli = FakeBackend()
        cli.repoFacts = ["web-app": ["vendors": ["claude", "opencode"]]]
        let store = AppStore(backend: cli, preferences: AppPreferences(defaults: MemoryDefaults()))
        func playwright(for agents: [String]?) async throws -> (canRunLive: Bool, explanation: String?) {
            cli.serverFacts["playwright"] = agents.map { ["vendors": $0] }
            cli.revision += 1
            await store.refresh().value
            let repo = try value(of: store.repo("web-app")), row = try value(of: repo.servers.first { $0.name == "playwright" })
            return (store.canRunLive("playwright", in: "web-app"), store.mode(of: row, in: repo)?.explanation)
        }
        for agents in [nil, ["claude", "opencode"], ["claude", "codex", "opencode"]] {
            let open = try await playwright(for: agents)
            try expect(open.canRunLive && open.explanation?.contains("OpenCode") == false, "Live for a server of all agents: \(open)")
        }
        let closed = try await playwright(for: ["claude"])
        try expect(!closed.canRunLive && closed.explanation?.contains("OpenCode") == true, "no Live, and the agent that stops it: \(closed)")
        await store.setServer("playwright", in: "web-app", on: true, exposure: .gateway).value
        try expect(store.confirmation == nil, "no question about a command that would not run: \(String(describing: store.confirmation?.title))")
        let server = try value(of: store.server("playwright"))
        try expect(store.controls(of: server).permissionRepos == ["docs-site"], "a permission only where it helps: \(store.controls(of: server).permissionRepos)")

        // A switch of this server would do nothing here, because no agent of the repository may use it.
        cli.serverFacts["sentry"] = ["vendors": ["codex"]]
        cli.revision += 1
        await store.refresh().value
        let repo = try value(of: store.repo("web-app"))
        try expect(!store.addableServers(for: repo).contains { $0.name == "sentry" }, "no server that nobody gets: \(store.addableServers(for: repo).map(\.name))")
    }

    // MARK: The first start

    /// The app makes the settings by itself. When it cannot, "there are no settings" does not help.
    private static func checkMissingSettings() async throws {
        let cli = FakeBackend(), store = AppStore(backend: cli, preferences: AppPreferences(defaults: MemoryDefaults()))
        (cli.hasManifest, cli.failures) = (false, ["init": "cannot create /tmp/manifest.json: permission denied"])
        await store.refresh().value
        try expect(store.loadError == "Cannot create /tmp/manifest.json: permission denied", "why there are no settings, not: \(store.loadError ?? "nothing")")
        cli.failures = [:]
        await store.refresh().value
        try expect(store.loadError == nil && store.snapshot != nil, "settings after the next try: \(store.loadError ?? "")")
        try await withFolder { folder in
            do {
                try await CLIRunner(binaryURL: script("echo 'mcpscope: permission denied' >&2; exit 1", in: folder)).ensureInitialized()
                try expect(false, "an error when nobody can make the settings")
            } catch let CLIRunnerError.executionFailed(_, stderr) {
                try expect(stderr.contains("permission denied"), "the reason: \(stderr)")
            }
        }
    }
}
