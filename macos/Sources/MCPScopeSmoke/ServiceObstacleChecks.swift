import Foundation
import MCPScopeCore
import MCPScopeUI

// What keeps the service from starting, and what each page says and offers then. The words are those of the command line tool.
@MainActor
extension MCPScopeSmoke {
    static func checkServiceObstacles() async throws {
        try await checkServiceWords()
        try await checkDamagedKeyStore()
        try await checkServiceWithoutKeyStore()
        try await checkKeyStoreThatSavesNothing()
        try await checkNewerSettings()
        try await checkLostProgram()
    }

    /// A page store with one problem, after every check has ended once.
    private static func store(_ cli: PageBackend, daemon: FakeDaemon? = nil) async -> AppStore {
        let store = await makePageStore(cli, daemon: daemon)
        await store.loadHealth().value
        await store.loadAudit().value
        return store
    }

    /// Every place that names the state of the service says the same.
    private static func checkServiceWords() async throws {
        let cli = PageBackend(), new = AppStore(backend: cli, preferences: AppPreferences(defaults: MemoryDefaults()))
        try expect(new.serviceState == .reading && new.serviceObstacle == "MCPScope still reads its state.", "nothing yet: \(new.serviceState)")

        func offline(_ more: [String: String] = [:]) -> [String: String] {
            ["code": "service_offline", "title": "The MCPScope service is not running", "action": "start_service"].merging(more) { $1 }
        }
        let ended = "It ended with this error: the port is in use."
        let noSocket = "Agents cannot use the servers that go through MCPScope, because the path of the control socket is too long."
        let states: [(problem: [String: String]?, isRunning: Bool, state: ServiceState, settings: ServiceNote.Repair?, text: String)] = [
            (nil, true, .running, nil, "The service stops when you quit MCPScope. A change restarts it."),
            (["code": "service_outdated", "severity": "warning", "action": "restart_service"], true, .needsRestart, .restart,
             "The service needs a restart. It runs a different version of MCPScope."),
            (offline(), false, .notRunning, .start, "The service is not running."),
            // A reason that only a newer tool knows.
            (["code": "something_new"], false, .cannotStart, .showDetails, "The service cannot start. x."),
            (offline(["title": "The MCPScope service does not answer", "action": "restart_service"]), false, .notAnswering, .restart,
             "The service does not answer."),
            (offline(["title": "The MCPScope service cannot start", "detail": ended]), false, .cannotStart, .start, "The service cannot start. \(ended)"),
            // Nothing that MCPScope can do helps.
            (offline(["title": "The MCPScope service cannot start", "detail": noSocket, "action": ""]), false, .cannotStart, .showDetails,
             "The service cannot start. \(noSocket)"),
            (["code": "settings_damaged", "title": "MCPScope cannot use its settings file"], false, .cannotStart, .showDetails,
             "The service cannot start. MCPScope cannot use its settings file."),
            // The system does not let MCPScope ask, so the service may well run.
            (offline(["severity": "warning", "action": ""]), false, .unknown, .showDetails,
             "MCPScope cannot read its state, so it does not know if the service runs."),
        ]
        let store = await makePageStore(cli)
        for wanted in states {
            (cli.problem, cli.state.isRunning) = (wanted.problem, wanted.isRunning)
            cli.state.revision += 1
            await store.refresh().value
            let state = store.serviceState, service = store.overviewFacts[0]
            try expect(state == wanted.state && store.serviceLine.text == state.label && service.value == state.fact, "\(wanted.state), not \(state)")
            try expect(store.serviceObstacle == (wanted.isRunning ? nil : "\(state.title)."), "why a control does nothing: \(store.serviceObstacle ?? "nothing")")
            if let code = wanted.problem?["code"] {
                let panel = store.panelLines[0].title, window = store.overviewAnswer.headline.title
                try expect(panel == window && (window == state.title || !code.hasPrefix("service") || state == .unknown), "one title: \(panel) and \(window)")
            }
            if wanted.problem?["code"] == "service_offline" {
                try expect(store.canUseSettings && !store.repos.isEmpty, "a service that does not run leaves the settings: \(store.settingsObstacle ?? "nothing")")
            }
            let note = ServiceNote(try await cli.serviceStatus(), state: state, problem: store.startObstacle ?? store.serviceProblem)
            try expect(note.repair == wanted.settings && note.text == wanted.text && note.isCritical == (service.glyph == .critical), "the settings: \(note)")
        }
        cli.problem = nil
        cli.broken = ["status"]
        await store.refresh().value
        try expect(store.serviceState == .unknown && store.serviceObstacle == "MCPScope cannot read its state.", "a state that nobody can read")
        cli.broken = []
        (cli.state.isRunning, cli.state.hasLegacyHome) = (false, true)
        await store.refresh().value
        let note = ServiceNote(nil, state: store.serviceState, problem: store.serviceProblem, hasOldData: store.hasLegacyHome)
        try expect(store.serviceState == .cannotStart && note.repair == .moveData && note.isCritical, "old data that must move first: \(note)")
        cli.problem = ["code": "old_data", "title": "Your settings are still in the folders of an older version", "action": "move_data"]
        cli.state.revision += 1
        await store.refresh().value
        let panel = store.panelLines[0], window = store.overviewAnswer.headline
        try expect(panel.title == window.title && note.text.hasPrefix("\(window.title). ") && window.button == panel.button, "one title: \(panel) and \(window)")

        // Every state has its own words, and none of them is about something that this app does not call by this name.
        for words in [ServiceState.allCases.map(\.title), ServiceState.allCases.map(\.label), ServiceState.allCases.map(\.fact)] {
            try expect(Set(words).count == words.count && words.allSatisfy { !$0.hasSuffix(".") }, "one text for each state: \(words)")
        }
    }

    private static let move = "mv ~/.mcpscope/vault ~/.mcpscope/vault-damaged"

    private static func checkDamagedKeyStore() async throws {
        let cli = PageBackend()
        let reason = "The key store in ~/.mcpscope/vault is damaged, or the key beside it is another one"
        let way = "Put back a copy of it if you have one. If not, move it away, restart the service, and sign in to your servers again"
        cli.state.isRunning = false
        cli.problem = ["code": "key_store_damaged", "title": "MCPScope cannot open its key store",
                       "detail": "\(reason). The service does not start without it. \(way).", "command": move]
        cli.checks = [("vault.open", "fail", "x", "\(reason), so the service does not start.", "\(way): \(move)"),
                      ("broker.health", "warn", "x", "The service is not running.", "Open the MCPScope app, or run: mcpscope service install")]
        let store = await store(cli)
        let finding = store.healthSummary.findings
        try expect(finding.map(\.title) == ["MCPScope cannot open its key store"] && finding[0].button == nil && finding[0].command == move,
                   "the reason once, with the command, and no button that starts the service: \(finding)")
        try expect(store.startObstacle != nil && store.problemHidingServers == nil && !store.isFirstStart, "the settings are still there")

        let panel = store.panelLines
        try expect(panel.map(\.title) == ["MCPScope cannot open its key store"] && panel[0].detail == "The service needs it to start."
            && panel[0].button == "Show Details", "the panel: \(panel)")
        let note = ServiceNote(store.service, state: store.serviceState, problem: store.startObstacle)
        try expect(note.repair == .showDetails && note.text == "The service cannot start. MCPScope cannot open its key store.", "no start from the settings: \(note)")
        let can = try store.controls(of: value(of: store.server("notion")))
        try expect(can.key != nil && can.keyObstacle == "MCPScope cannot open its key store.", "no form for a key that MCPScope could not save: \(can)")

        // The service has the keys in its memory, so it still runs. Only the check has looked at the file.
        (cli.state.isRunning, cli.problem) = (true, nil)
        cli.state.signedOut = []
        cli.state.revision += 1
        await store.refresh().value
        try expect(try store.controls(of: value(of: store.server("notion"))).keyObstacle == nil, "a key again")
        let found = store.healthSummary.findings
        try expect(found.map(\.title) == ["MCPScope cannot open its key store"] && found[0].glyph == .critical && found[0].command == move
            && found[0].detail == "\(reason), so the service does not start.\n\(way): \(move)", "the same words from the check: \(found)")
    }

    /// The service has the keys in its memory, so it still works. But it cannot save new ones, and a restart would end it.
    private static func checkServiceWithoutKeyStore() async throws {
        let cli = PageBackend(), daemon = FakeDaemon(cli.state), title = "MCPScope cannot open its key store"
        cli.state.signedOut = []
        cli.problem = ["code": "key_store_damaged", "severity": "warning", "title": title, "command": move,
                       "detail": "The service goes on with the sign-ins and keys that it has in memory, but it cannot save new ones or start again."]
        cli.checks = [("broker.servers", "warn", "x", "The service does not know notion.", "Restart it with: mcpscope service restart")]
        let store = await store(cli, daemon: daemon)
        try expect(store.overall == .needsAttention(1) && store.serviceProblem == nil && store.panelLines.first?.detail == "The service can’t save sign-ins or keys.",
                   "no service that has stopped: \(store.panelLines)")
        try expect(try store.controls(of: value(of: store.server("notion"))).keyObstacle == title + "." && store.keyObstacle == title + ".",
                   "no key that MCPScope could not save")
        try expect(store.answer().headline.title == title && store.answer(for: .server("linear")).headline.glyph == .fine
            && store.answer(for: .repo("web-app")).headline.glyph == .fine, "servers and repositories that still work: \(store.answer(for: .server("linear")))")
        let note = ServiceNote(store.service, state: store.serviceState, problem: store.startObstacle)
        try expect(note.repair == .showDetails && !note.isCritical && note.text == "The service still works, but it could not start again. \(title).", "the settings: \(note)")
        try expect(store.healthSummary.findings.allSatisfy { $0.button == nil }, "no restart on Health: \(store.healthSummary.findings)")
        let lost = "The service stops with the app, and your agents lose these tools."
        try expect(store.quitQuestion.text == "\(lost) It could not start again. \(title)." && !store.quitQuestion.offersToKeepService
                   && store.quitQuestion.isDestructive, "a question that promises nothing: \(store.quitQuestion)")

        // The service would open the browser, and the sign-in would fail there at its end.
        await store.signIn(to: "linear").value
        try expect(store.notices.last?.text == "Could not start the sign-in to linear." && store.notices.last?.detail == title + ".", "no sign-in: \(store.notices)")
        store.askToSignOut(of: "linear")
        store.accept(try value(of: store.confirmation))
        try await eventually("no sign-out") { store.notices.last?.text == "Could not sign out of linear." && store.notices.last?.detail == title + "." }

        // A button that does not know this must not end the service.
        cli.state.calls = []
        let reason = "\(title). The service still works, but it could not start again."
        await store.restartService().value
        try expect(store.notices.last?.text == "Could not restart the service." && store.notices.last?.detail == reason, "no restart: \(store.notices)")
        await store.setKeepsRunning(true).value
        try expect(store.notices.last?.text == "Could not keep the service running in the background." && store.notices.last?.detail == reason,
                   "no other service: \(store.notices)")
        try expect(cli.state.isRunning && Set(cli.state.calls).isDisjoint(with: ["stopForHandoff", "install", "restart"]), "a service that goes on: \(cli.state.calls)")

        // Somebody has repaired it in the terminal, and this page does not know it yet.
        cli.problem = nil
        await store.restartService().value
        try expect(cli.state.calls.contains("stopForHandoff") && cli.state.isRunning && store.startObstacle == nil, "a restart again: \(cli.state.calls)")
        try expect(store.quitQuestion.text == lost && store.quitQuestion.offersToKeepService && !store.quitQuestion.isDestructive,
                   "a service that can go on: \(store.quitQuestion)")
        daemon.supportsLaunchAgent = false
        try expect(!store.quitQuestion.offersToKeepService && !store.quitQuestion.isDestructive, "no offer without a background service")
        daemon.supportsLaunchAgent = true

        // And the other way round: a mistake in the settings file, made a moment ago.
        cli.state.calls = []
        cli.problem = ["code": "settings_damaged", "title": "MCPScope cannot use its settings file", "command": "mcpscope doctor",
                       "detail": "Line 1: a name in double quotes is missing. Until it is repaired, nothing can be changed, and the service cannot start again."]
        await store.restartService().value
        try expect(store.notices.last?.detail == "MCPScope cannot use its settings file. The service still works, but it could not start again.",
                   "the page has not known it: \(store.notices)")
        try expect(cli.state.isRunning && !cli.state.calls.contains("stopForHandoff"), "a service that goes on: \(cli.state.calls)")
    }

    /// The key store opens, but nobody can save in it. Health has one row about it, no matter who knows it.
    private static func checkKeyStoreThatSavesNothing() async throws {
        let cli = PageBackend(), title = "MCPScope cannot save into its key store", command = "chmod -R u+rwX ~/.mcpscope/vault/"
        let reason = "MCPScope may not write into its key store in ~/.mcpscope/vault", way = "Give your user the right to do that"
        cli.state.signedOut = []
        cli.checks = [("vault.open", "ok", "x", "MCPScope can open its key store.", ""),
                      ("vault.save", "warn", "x", "\(reason), so nobody can sign in or save a key.", "\(way): \(command)")]
        let store = await store(cli)
        var health = store.healthSummary
        try expect(health.findings.map(\.title) == [title] && health.findings[0].glyph == .problem && health.findings[0].command == command
            && health.findings[0].detail == "\(reason), so nobody can sign in or save a key.\n\(way): \(command)", "from the check alone: \(health)")
        try expect(health.fine.contains("MCPScope can open its key store."), "a store that opens: \(health.fine)")

        cli.problem = ["code": "key_store_damaged", "severity": "warning", "title": title, "command": command,
                       "detail": "\(reason). The service works, but it saves no new sign-in and no key, and a sign-in that it renews is lost when it ends. \(way)."]
        cli.state.revision += 1
        await store.refresh().value
        health = store.healthSummary
        try expect(health.findings.map(\.title) == [title] && health.findings[0].detail?.hasPrefix("\(reason). The service works") == true,
                   "one row, with the words of the status: \(health.findings)")
        try expect(store.keyObstacle == title + ".", "no key that MCPScope could not save")
        // This service could start again, but it has sign-ins only in its memory.
        let note = ServiceNote(store.service, state: store.serviceState, problem: store.startObstacle)
        try expect(note.text == "The service still works, but a new one could miss sign-ins. \(title)." && !note.isCritical, "the settings: \(note)")
        try expect(store.quitQuestion.text.hasSuffix(" A new one could miss sign-ins. \(title).") && store.quitQuestion.isDestructive,
                   "the question before the app quits: \(store.quitQuestion)")
        await store.restartService().value
        try expect(store.notices.last?.detail == "\(title). The service still works, but a new one could miss sign-ins."
            && !cli.state.calls.contains("restart"), "no restart, as in the tool: \(store.notices)")

        // Only this program is kept away from the store. The status does not blame it then.
        cli.problem = nil
        cli.checks = [("vault.open", "warn", "x", "The system keeps this program away from the key store in ~/.mcpscope/vault, as it does in a sandbox.",
                       "Unlock the folder if it is locked, or look in a normal terminal: mcpscope doctor")]
        cli.state.revision += 1
        await store.refresh().value
        await store.loadHealth().value
        health = store.healthSummary
        try expect(health.findings.map(\.title) == ["MCPScope cannot open its key store"] && health.findings[0].glyph == .problem,
                   "no alarm, because the store can be fine: \(health.findings)")
    }

    private static func checkNewerSettings() async throws {
        let cli = PageBackend()
        (cli.state.isRunning, cli.state.on) = (false, [:])
        cli.problem = ["code": "settings_newer", "title": "These settings are from a newer MCPScope", "detail": "Open the newer one again, or update this one."]
        cli.checks = [("manifest.validate", "fail", "x", "MCPScope's settings file ~/.mcpscope/manifest.json is from a newer MCPScope.",
                       "Open the newer one again, or update this one. Nothing is lost.")]
        let store = await store(cli)
        let finding = store.healthSummary.findings
        try expect(finding.map(\.title) == ["These settings are from a newer MCPScope"] && finding[0].button == nil && finding[0].command?.isEmpty != false,
                   "one line, and nothing to click, because only another version helps: \(finding)")
        try expect(!store.isFirstStart && store.startObstacle != nil, "a newer MCPScope has the repositories")
        try expect(store.panelLines.map(\.title) == ["These settings are from a newer MCPScope"], "the same words in the panel: \(store.panelLines)")
    }

    /// The service still runs, but it could not start again.
    private static func checkLostProgram() async throws {
        let cli = PageBackend(), daemon = FakeDaemon(cli.state)
        cli.state.signedOut = []
        cli.checks = [("service.program", "warn", "missing: /tmp/mcpscope",
                       "The service does not start again after a restart of this computer, because its program is gone: /tmp/mcpscope.",
                       "Repair it with: mcpscope service install")]
        let store = await store(cli, daemon: daemon)
        let finding = store.healthSummary.findings
        try expect(finding.map(\.button) == ["Repair"] && finding[0].detail == "/tmp/mcpscope" && finding[0].command == "mcpscope service install", "a repair: \(finding)")
        cli.checks = []
        cli.state.calls = []
        await store.repairService().value
        try await eventually("a page without the problem") { store.healthSummary.findings.isEmpty }
        try expect(cli.state.calls.contains("install"), "the entry of the service with the program of this app: \(cli.state.calls)")

        // Without a service of its own the app can only say what helps.
        daemon.supportsLaunchAgent = false
        cli.checks = [("service.program", "warn", "missing: /tmp/mcpscope", "Its program is gone: /tmp/mcpscope.", "Repair it with: mcpscope service install")]
        await store.loadHealth().value
        let words = store.healthSummary.findings
        try expect(words.map(\.button) == [nil] && words[0].command == "mcpscope service install", "a command instead of the button: \(words)")
    }
}
