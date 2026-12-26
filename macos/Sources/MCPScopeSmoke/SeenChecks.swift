import Foundation
import MCPScopeCore
import MCPScopeUI

// Another program changes something while a question, a form or a sign-in page about it is open. Then the answer of the user is
// about something else, and MCPScope must not act on it.
@MainActor
extension MCPScopeSmoke {
    static func checkChangesInTheMeantime() async throws {
        try await checkQuestionsAboutSomethingElse()
        try await checkQuestionsWithoutObject()
        try await checkRestoreOfSomethingElse()
        try await checkOtherAnswerOfCodex()
        try await checkKeyForAnotherServer()
        try await checkEndedSignIns()
        try await checkEndsThatNoStatusTells()
    }

    private static let old = "https://notion.example/mcp", new = "https://other.example/mcp"
    private static let otherAddress = "notion got another address in the meantime, \(new) in place of \(old), so nothing changed."

    private static func backend() -> FakeBackend {
        let cli = FakeBackend()
        cli.signedOut = []
        cli.serverFacts = ["notion": ["url": old], "sentry": ["url": "https://sentry.example/mcp", "auth_tier": "vaulted_header",
                                                               "oauth_status": "vaulted_header", "key_headers": ["X-Api-Key"]]]
        return cli
    }

    private static func store(_ cli: any Backend, host: FakeHost? = nil) async -> AppStore {
        let store = AppStore(backend: cli, host: host, preferences: AppPreferences(defaults: MemoryDefaults()))
        await store.refresh().value
        return store
    }

    /// One question, and what another program does while it is open.
    private struct Case {
        let ask: @MainActor (AppStore) -> Void
        let change: @MainActor (FakeBackend) -> Void
        /// What the question says when it comes again.
        let news: String
        /// What the app may send only after the second answer.
        let call: String
        var command: String?
    }

    private static func move(_ cli: FakeBackend) { cli.serverFacts["notion"]?["url"] = new }
    private static func moveFolder(_ cli: FakeBackend) { cli.repoFacts["web-app"] = ["path": "/tmp/other"] }

    /// Nothing is sent, and the question comes again with the new state.
    private static func checkQuestionsAboutSomethingElse() async throws {
        let otherFolder = "web-app got another folder in the meantime, /tmp/other in place of /tmp/web-app, so nothing changed."
        let cases: [Case] = [
            Case(ask: { $0.askToSignOut(of: "notion") }, change: move, news: otherAddress, call: "logout notion-id"),
            Case(ask: { $0.askToRemoveServer("notion") }, change: move, news: otherAddress, call: "remove notion"),
            Case(ask: { $0.askToTestPause(of: "notion", in: "web-app") }, change: move, news: otherAddress, call: "verify web-app notion kill-test"),
            Case(ask: { $0.askToRemoveKey(of: "sentry") }, change: { $0.serverFacts["sentry"]?["url"] = new },
                 news: "sentry got another address in the meantime, \(new) in place of https://sentry.example/mcp, so nothing changed.", call: "no-key sentry"),
            Case(ask: { $0.askToDisconnect("web-app", removingFiles: false) }, change: moveFolder, news: otherFolder, call: "remove-repo web-app"),
            Case(ask: { $0.askToDisconnect("web-app", removingFiles: true) }, change: moveFolder, news: otherFolder, call: "remove-repo web-app clean"),
            Case(ask: { $0.setServer("playwright", in: "web-app", on: true, exposure: .gateway) },
                 change: { $0.serverFacts["playwright"] = ["args": ["@playwright/other"]] },
                 news: "playwright got another command in the meantime, so nothing changed.", call: "toggle web-app playwright on gateway approved",
                 command: "npx @playwright/other"),
        ]
        for wanted in cases {
            let cli = backend(), store = await store(cli)
            wanted.ask(store)
            let first = try value(of: store.confirmation)
            wanted.change(cli)
            store.accept(first)
            try await eventually("the question “\(first.title)” again") { store.confirmation != nil }
            let second = try value(of: store.confirmation)
            try expect(cli.calls.allSatisfy { $0 == "status" } && store.notices.isEmpty && store.lastSwitch == nil, "nothing sent: \(cli.calls) \(store.notices)")
            try expect(second.message == "\(wanted.news)\n\n\(first.message)" && second.command == wanted.command, "one sentence and the new state: \(second)")
            try expect(second.title == first.title && second.button == first.button && second.isDestructive == first.isDestructive, "the same question: \(second)")
            try expect(!first.hasNews && second.hasNews, "Return is not a yes to the second one")
            store.accept(second)
            try await eventually("the change after the second answer") { cli.count(wanted.call) == 1 }
        }
    }

    /// When the question is not about the new state any more, a notice says what has changed.
    private static func checkQuestionsWithoutObject() async throws {
        let key: [String: Any] = ["url": old, "auth_tier": "vaulted_header", "oauth_status": "vaulted_header"]
        let cases: [Case] = [
            Case(ask: { $0.askToSignOut(of: "notion") }, change: { $0.serverFacts["notion"] = key }, news: "notion uses a key now, so nothing changed.",
                 call: "logout"),
            Case(ask: { $0.askToRemoveKey(of: "sentry") }, change: { $0.serverFacts["sentry"]?["auth_tier"] = "broker" },
                 news: "sentry uses a sign-in now, so nothing changed.", call: "no-key"),
            Case(ask: { $0.setServer("playwright", in: "web-app", on: true, exposure: .gateway) },
                 change: { $0.serverFacts["playwright"] = ["transport": "http", "url": new] },
                 news: "playwright got another address in the meantime, \(new) in place of npx @playwright/mcp, so nothing changed.", call: "toggle"),
        ]
        for wanted in cases {
            let cli = backend(), store = await store(cli)
            wanted.ask(store)
            wanted.change(cli)
            store.accept(try value(of: store.confirmation))
            try await eventually("the sentence “\(wanted.news)”") { store.notices.map(\.text) == [wanted.news] }
            try expect(store.notices[0].kind == .warning && store.confirmation == nil && cli.calls.allSatisfy { !$0.hasPrefix(wanted.call) },
                       "no question and nothing sent: \(cli.calls)")
        }

        // Nobody knows what is there now.
        let cli = backend(), store = await store(cli)
        store.askToSignOut(of: "notion")
        cli.failures["status"] = "permission denied"
        store.accept(try value(of: store.confirmation))
        try await eventually("no sign-out") { store.notices.last?.text == "Could not sign out of notion." && store.notices.last?.detail == "permission denied" }
        try expect(cli.count("logout notion-id") == 0, "nothing sent: \(cli.calls)")

        // The server is gone. There the tool has the words.
        cli.failures = ["remove": "there is no server linear"]
        store.askToRemoveServer("linear")
        cli.on = ["web-app": ["notion": true]]
        store.accept(try value(of: store.confirmation))
        try await eventually("the words of the tool") { store.notices.last?.detail == "There is no server linear" }
    }

    private static func checkRestoreOfSomethingElse() async throws {
        let cli = PageBackend()
        cli.records = [["id": "backup-1", "kind": "connect", "created_at": "2026-01-02T03:04:05Z", "completed_at": "2026-01-02T03:04:06Z",
                        "repo_slug": "web-app", "repo_path": "/tmp/web-app"]]
        let store = await makePageStore(cli)
        await store.loadBackups().value
        store.askToRestore(try value(of: store.backups.value?.first))
        let first = try value(of: store.confirmation)
        moveFolder(cli.state)
        store.accept(first)
        try await eventually("the question again") { store.confirmation != nil }
        let second = try value(of: store.confirmation)
        try expect(second.message.hasPrefix("web-app got another folder in the meantime, /tmp/other in place of /tmp/web-app, so nothing changed.\n\n")
            && second.message.hasSuffix(first.message) && !cli.calls.contains("restore backup-1"), "nothing restored: \(second) \(cli.calls)")
        store.accept(second)
        try await eventually("the restore after the second answer") { cli.calls.contains("restore backup-1") }
    }

    /// The user has told Codex no while the question of the app was open.
    private static func checkOtherAnswerOfCodex() async throws {
        let news = "The settings of Codex changed while the question was open, so nothing changed here.\n\n"
        let cli = backend()
        cli.codexTrust = ["web-app": "not_trusted", "api-server": "not_trusted"]
        cli.repoFacts = ["api-server": ["vendors": ["claude", "codex"]]]
        let store = await store(cli)
        store.fix(try value(of: store.attention.first { $0.repo == "web-app" }))
        cli.codexTrust["web-app"] = "refused"
        store.accept(try value(of: store.confirmation))
        try await eventually("the question again") { store.confirmation != nil }
        let again = try value(of: store.confirmation)
        try expect(again.message.hasPrefix(news) && again.message.hasSuffix("You told Codex before not to trust this folder.")
            && !cli.calls.contains { $0.hasPrefix("trust") }, "what the user told Codex: \(again) \(cli.calls)")
        store.accept(again)
        try await eventually("the change after the second answer") { cli.count("trust /tmp/web-app") == 1 }

        // On the Connect page no server is on yet, and only a look at the folder knows the answer.
        await store.scan(folder: URL(fileURLWithPath: "/tmp/dev")).value
        func found() throws -> FoundRepo { try value(of: store.scan.value?.repos.first { $0.name == "api-server" }) }
        await store.connect(try found()).value
        cli.on["api-server"] = ["linear": false]
        await store.refresh().value
        store.fix(try value(of: store.rowAboutCodex(in: found())))
        cli.codexTrust["api-server"] = "refused"
        store.accept(try value(of: store.confirmation))
        try await eventually("the question on the Connect page again") { store.confirmation?.message.hasPrefix(news) == true }
        try expect(cli.calls.filter { $0.hasPrefix("trust") } == ["trust /tmp/web-app"], "nothing sent: \(cli.calls)")
    }

    /// The key is for the server that the form showed.
    private static func checkKeyForAnotherServer() async throws {
        let cli = backend(), store = await store(cli)
        var updates = 0
        func save(_ seen: Seen) async -> Bool {
            await store.storeKey("example", header: "X-Api-Key", for: "sentry", seen: seen) { updates += 1 }.value
        }
        let form = store.seen(.server("sentry"))
        try expect(form.address == "https://sentry.example/mcp", "the address in the form: \(form)")
        cli.serverFacts["sentry"]?["url"] = new
        var works = await save(form)
        try expect(!works && updates == 1 && cli.calls.allSatisfy { $0 == "status" }, "no key for an address that nobody saw: \(cli.calls)")
        try expect(store.notices.map(\.text) == ["sentry got another address in the meantime, \(new) in place of https://sentry.example/mcp, so nothing changed. "
            + "If the key is for the new one, save it again."] && store.notices[0].kind == .error, "the words in the form: \(store.notices)")

        // The form shows the new address now, and the user presses the button again.
        let next = store.seen(.server("sentry"))
        works = await save(next)
        try expect(next.address == new && works && updates == 1 && cli.count("key sentry X-Api-Key example") == 1, "the key for the new address: \(cli.calls)")

        // A key would take the place of a sign-in now, and nobody has agreed to that.
        cli.serverFacts["sentry"]?["auth_tier"] = "broker"
        works = await save(next)
        try expect(!works && updates == 2 && store.notices.map(\.text) == ["sentry uses a sign-in now, so nothing changed."]
            && cli.count("key sentry X-Api-Key example") == 1, "no key in the place of a sign-in: \(store.notices)")
    }

    /// The page for linear is open in the browser, because the server does not accept the old account any more.
    private static func signingIn() async throws -> (FakeBackend, AppStore) {
        let cli = FakeBackend(), store = await store(cli, host: FakeHost())
        cli.serverFacts["linear"] = ["url": old, "token_expires_at": "2026-01-02T03:04:05Z"]
        await store.signIn(to: "linear").value
        try expect(store.isSigningIn(to: "linear") && store.notices.map(\.text) == ["Finish the sign-in to linear in your browser."],
                   "an open page: \(store.notices)")
        return (cli, store)
    }

    /// The service ends an open sign-in when its server is another one by now. Nobody can finish it then.
    private static func checkEndedSignIns() async throws {
        let ends: [(what: String, change: (FakeBackend) -> Void)] = [
            ("a pause", { $0.paused = ["linear"] }),
            ("a removal", { $0.on = ["web-app": ["notion": true]] }),
            ("a sign-out in a terminal", { $0.serverFacts["linear"]?["token_expires_at"] = nil }),
            ("another address", { $0.serverFacts["linear"]?["url"] = new }),
            ("a key", { $0.serverFacts["linear"]?.merge(["auth_tier": "vaulted_header", "oauth_status": "header_missing"]) { $1 } }),
            ("another account", { $0.serverFacts["linear"]?["account"] = "work" }),
            ("another run of the service", { $0.instance = "second" }),
            ("a service that has stopped", { $0.isRunning = false }),
        ]
        for (what, change) in ends {
            let (cli, store) = try await signingIn()
            change(cli)
            cli.revision += 1
            await store.refresh().value
            try expect(!store.isSigningIn(to: "linear") && store.notices.isEmpty, "no wait for the browser after \(what): \(store.notices)")
        }

        // The rest is no reason for the service to end it. A pause in the app shows at once, and one that fails has ended nothing.
        let (cli, store) = try await signingIn()
        (cli.held, cli.failures) = (["kill"], ["kill": "the service does not answer"])
        let pause = store.setPaused(true, server: "linear")
        try expect(!store.isSigningIn(to: "linear") && store.server("linear")?.isPaused == true, "a pause at once")
        try await eventually("the pause on its way") { cli.count("kill linear on") == 1 }
        cli.release()
        await pause.value
        cli.failures = [:]
        cli.on["web-app"]?["linear"] = false
        cli.paused = ["notion"]
        // An agent has just tried the old account again.
        cli.serverFacts["linear"]?["token_expires_at"] = "2026-01-02T04:04:05Z"
        cli.revision += 1
        await store.refresh().value
        try expect(store.isSigningIn(to: "linear"), "a sign-in that goes on")
        store.askToSignOut(of: "linear")
        store.accept(try value(of: store.confirmation))
        try await eventually("a sign-out in the app") { store.notices.last?.text == "Signed out of linear." }
        try expect(!store.isSigningIn(to: "linear"), "no wait after a sign-out")

        // Somebody was faster than the start.
        let ended = "MCPScope ended this sign-in, because somebody paused, changed or removed the server. Sign in again if you still want to"
        cli.failures["login"] = ended
        await store.signIn(to: "linear").value
        try expect(store.notices.last?.text == "Could not start the sign-in to linear." && store.notices.last?.detail == ended
            && !store.isSigningIn(to: "linear"), "the words of the service: \(store.notices)")
    }

    /// The service has ended the sign-in, but the server is the same as before in every status that the app gets.
    private static func checkEndsThatNoStatusTells() async throws {
        // "Open Again" fails. The service ends the older sign-in before it registers the new one.
        var (cli, store) = try await signingIn()
        cli.failures["login"] = "linear got too many requests (HTTP 429). Wait a few minutes"
        await store.signIn(to: "linear").value
        try expect(!store.isSigningIn(to: "linear") && store.notices.map(\.text) == ["Could not start the sign-in to linear."],
                   "no wait for a page without an answer: \(store.notices)")

        // The user takes a pause back at once.
        (cli, store) = try await signingIn()
        store.setPaused(true, server: "linear")
        store.undoLastSwitch()
        try await eventually("the pause and its end") { cli.count("kill linear off") == 1 && !store.isPending(.server("linear")) }
        try expect(!store.isSigningIn(to: "linear") && store.server("linear")?.isPaused == false, "no wait after a short pause")
    }
}
