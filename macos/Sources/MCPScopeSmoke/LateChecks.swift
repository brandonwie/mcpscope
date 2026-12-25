import Foundation
import MCPScopeCore
import MCPScopeUI

// Answers that come late, or not at all: while a form or a question is open, while somebody types, while the page still shows
// the state from before.
@MainActor
extension MCPScopeSmoke {
    static func checkLateAnswers() async throws {
        let checks: [@MainActor () async throws -> Void] = [checkUnknownService]
        for check in checks { try await check() }
    }

    private static func store(_ cli: any Backend, daemon: FakeDaemon? = nil, host: FakeHost? = nil) async -> AppStore {
        let store = AppStore(backend: cli, daemon: daemon, host: host, preferences: AppPreferences(defaults: MemoryDefaults()))
        await store.refresh().value
        return store
    }

    /// The first look at the installed service can fail. Then nobody knows who runs the service, and that is no "the app does".
    private static func checkUnknownService() async throws {
        let cli = FakeBackend(), daemon = FakeDaemon(cli)
        (cli.isInstalled, cli.signedOut, cli.failures) = (true, [], ["service": "launchd does not answer"])
        let store = await store(cli, daemon: daemon)
        try expect(store.service == nil && store.canKeepRunning && store.overall == .fine, "a service that nobody has looked at")

        cli.calls = []
        await store.restartService().value
        let notice = store.notices.last
        try expect(notice?.text == "Could not restart the service." && notice?.detail == "launchd does not answer", "a restart that says why: \(store.notices)")
        try expect(!cli.calls.contains("stopForHandoff") && !cli.calls.contains("restart") && cli.isRunning, "no restart on a guess: \(cli.calls)")

        // The next answer comes while the person has clicked already.
        (cli.failures, cli.calls) = ([:], [])
        await store.restartService().value
        try expect(cli.calls.contains("restart") && !cli.calls.contains("stopForHandoff") && store.keepsRunning && store.notices.isEmpty,
                   "only launchd restarts its service: \(cli.calls), \(store.notices)")

        // The same for Start: launchd starts its service, and the app waits for it.
        let other = FakeBackend(), waiting = FakeDaemon(other)
        (other.isInstalled, other.isRunning, other.failures, waiting.canStart) = (true, false, ["service": "launchd does not answer"], false)
        let page = await Self.store(other, daemon: waiting)
        other.failures = [:]
        await page.startService().value
        try expect(other.calls.contains("restart") && other.isRunning && page.notices.isEmpty, "a start through launchd: \(other.calls), \(page.notices)")
    }}
