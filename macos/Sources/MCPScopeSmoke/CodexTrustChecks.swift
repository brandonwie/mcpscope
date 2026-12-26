import Foundation
import MCPScopeCore
import MCPScopeUI

// Codex ignores the settings in a folder that it does not trust. The app can let Codex use them, but only after a question.
@MainActor
extension MCPScopeSmoke {
    static func checkCodexTrust() async throws {
        try await checkCodexQuestion()
        try await checkOldCodexQuestion()
        try await checkCodexAnswer()
        try await checkCodexAnswersWithoutChange()
        try await checkCodexError()
        try await checkCodexAfterConnect()
        try await checkYesInCodex()
    }

    private static let explanation = "Codex then uses all settings in the .codex folder of this repository, not only the ones of MCPScope."
    private static let refusal = "You told Codex before not to trust this folder."

    private static func makeStore(_ cli: FakeBackend, _ host: FakeHost? = nil) async -> AppStore {
        cli.signedOut = []
        let store = AppStore(backend: cli, host: host, preferences: AppPreferences(defaults: MemoryDefaults()))
        await store.refresh().value
        return store
    }

    private static func row(_ store: AppStore) throws -> AttentionItem {
        try value(of: store.attention.first { $0.code == "codex_not_trusted" })
    }

    private static func namesCodex(_ store: AppStore) -> Bool { store.healthSummary.findings.contains { $0.title.contains("Codex") } }

    /// Clicks the button of the row and the button of the question.
    private static func letCodexUse(_ item: AttentionItem, _ store: AppStore) throws {
        store.fix(item)
        store.accept(try value(of: store.confirmation))
    }

    /// Every place with the row has the button, and a click on it only asks.
    private static func checkCodexQuestion() async throws {
        let cli = FakeBackend(), host = FakeHost()
        cli.codexTrust = ["web-app": "not_trusted", "docs-site": "trusted"]
        let store = await makeStore(cli, host)
        let button = "Let Codex Use It…"
        let overview = store.answer().lines, page = store.answer(for: .repo("web-app")).lines, panel = store.panelLines
        let health = store.healthSummary.findings.filter { $0.title.contains("Codex") }
        try expect(overview.map(\.button) == [nil, button] && page.map(\.button) == [nil, button], "the button in the window: \(overview) \(page)")
        try expect(panel.map(\.button) == [nil, button] && health.map(\.button) == [button], "the button in the panel and in Health: \(panel) \(health)")
        try expect(store.answer(for: .repo("docs-site")).lines.count == 1, "nothing about a folder that Codex trusts")

        store.fixFromPanel(panel[1])
        let question = try value(of: store.confirmation)
        // The window shows the folder like a command that MCPScope may run: in a sheet, where Return does not say yes.
        try expect(question.title == "Let Codex use the settings of web-app?" && question.message == explanation && question.command == "/tmp/web-app"
            && question.button == "Let Codex Use It" && !question.isDestructive, "the question: \(question)")
        try expect(host.opened == ["window", "no panel"] && store.route == .repos("web-app"), "a question needs the window: \(host.opened)")
        store.cancelConfirmation()

        cli.codexTrust["web-app"] = "refused"
        await store.refresh().value
        store.fix(try row(store))
        try expect(store.confirmation?.message == "\(explanation)\n\n\(refusal)", "what the user told Codex: \(String(describing: store.confirmation))")
        store.cancelConfirmation()
        try expect(!cli.calls.contains { $0.hasPrefix("trust") }, "nothing without the second click")
    }

    /// The yes counts for the folder that the question names, and for what the user has told Codex until then.
    private static func checkOldCodexQuestion() async throws {
        let cli = FakeBackend()
        cli.codexTrust = ["web-app": "not_trusted"]
        let store = await makeStore(cli)
        store.fix(try row(store))
        let first = try value(of: store.confirmation)
        // Codex hears a no while the question is open.
        cli.codexTrust["web-app"] = "refused"
        await store.refresh().value
        store.accept(first)
        try await eventually("the question again") { store.confirmation != nil }
        let second = try value(of: store.confirmation)
        try expect(second.id != first.id && second.message.hasSuffix(refusal), "a question that knows about the no: \(second)")
        // Another folder gets the name.
        cli.repoFacts["web-app"] = ["path": "/tmp/two/web-app"]
        await store.refresh().value
        store.accept(second)
        try await eventually("the question about the other folder") { store.confirmation != nil }
        let third = try value(of: store.confirmation)
        try expect(third.id != second.id && third.command == "/tmp/two/web-app" && !cli.calls.contains { $0.hasPrefix("trust") },
                   "a question about the other folder, and no change: \(third)")
        // It happens again, this time after the last look at the state.
        cli.held = ["trust"]
        store.accept(third)
        try await eventually("the command") { cli.count("trust /tmp/two/web-app") == 1 }
        cli.repoFacts["web-app"] = nil
        cli.release()
        try await eventually("the answer") { !store.notices.isEmpty }
        try expect(store.notices.last?.detail == "/tmp/two/web-app is not inside a connected repository"
            && cli.codexTrust == ["web-app": "refused"], "the command names the folder of the question: \(store.notices)")
    }

    /// The state is new after the change, the older check is gone, and Undo brings back what was there before.
    private static func checkCodexAnswer() async throws {
        let cli = FakeBackend()
        cli.codexTrust = ["web-app": "refused"]
        let store = await makeStore(cli), item = try row(store)
        await store.loadHealth().value
        await store.loadAudit().value
        await store.testConnections(in: "web-app", of: ["notion"]).value
        try expect(namesCodex(store) && !store.healthSummary.isChecking && store.health.value?.checks.map(\.name) == ["codex.trust"]
            && !store.isFixing(item), "a line in Health")
        // The test has found it too, but the row says it already, and better.
        let test = try value(of: store.testResult(of: "notion", in: "web-app")), page = store.answer(for: .repo("web-app")).lines
        try expect(store.connectionTest(of: "notion", in: "web-app").value?.conflicts?.map(\.code) == ["codex_missing_trust_row"]
            && test.notes.isEmpty && page.filter { $0.title.contains("Codex") }.count == 1, "the page says it once: \(test) \(page)")

        cli.held = ["trust", "doctor"]
        try letCodexUse(item, store)
        try await eventually("the command") { cli.count("trust /tmp/web-app") == 1 }
        try expect(store.isFixing(item) && !store.isPending(.repo("web-app")), "only this button is busy")
        cli.release(keeping: ["doctor"])
        try await eventually("the new state") { !store.isFixing(item) }
        try expect(store.attention.isEmpty && store.answer().headline.title == "Everything works", "no row: \(store.attention)")
        try expect(store.health.isLoading && !namesCodex(store), "no old check while the new one runs: \(store.healthSummary.findings)")
        try expect(store.testResult(of: "notion", in: "web-app") == test, "the test was not about Codex, so it stays")
        cli.release()
        try await eventually("the new checks") { !store.health.isLoading }
        try expect(cli.count("doctor") == 2, "the checks run once more: \(cli.calls)")

        let notice = try value(of: store.notices.last)
        try expect(store.notices.count == 1 && notice.kind == .success && notice.backupID == "backup-7"
            && notice.text == "Codex trusts web-app now, and uses its settings from the next chat on.", "a message with Undo: \(notice)")
        await store.askToUndo(notice).value
        store.accept(try value(of: store.confirmation))
        try await eventually("the undo") { store.attention.contains { $0.detail.hasPrefix("You told Codex") } }
        try expect(cli.count("restore backup-7") == 1, "the backup of this change")
    }

    /// Somebody can have changed the settings of Codex since the status was read. Then there is nothing to undo.
    private static func checkCodexAnswersWithoutChange() async throws {
        let answers = [
            ("trusted", "Codex uses the settings of web-app already, so nothing changed."),
            ("unknown", "Codex has no settings on this Mac yet, so nothing changed."),
            ("a_new_answer", "Nothing changed."),
        ]
        for (answer, text) in answers {
            let cli = FakeBackend()
            cli.codexTrust = ["web-app": "not_trusted"]
            let store = await makeStore(cli), item = try row(store)
            cli.codexTrust["web-app"] = answer
            try letCodexUse(item, store)
            try await eventually("an answer to \(answer)") { !store.isFixing(item) && !store.notices.isEmpty }
            let notice = try value(of: store.notices.last)
            try expect(notice.kind == .info && notice.text == text && notice.backupID == nil, "\(answer): \(notice)")
        }
    }

    /// The words of the tool stand beside the button that has failed. Its explanation was in the question already.
    private static func checkCodexError() async throws {
        let cli = FakeBackend()
        let files = ["code": "files_not_written", "severity": "warning", "title": "MCPScope could not write all config files of web-app", "repo": "web-app"]
        cli.attention = [files, ["code": "codex_not_trusted", "severity": "info", "title": "Codex does not use the servers of web-app", "repo": "web-app"]]
        let store = await makeStore(cli), item = try row(store)
        let reason = "nothing was changed, because the change failed and was rolled back: cannot change ~/.codex/config.toml: permission denied"
        cli.failures["trust"] = reason
        try letCodexUse(item, store)
        try await eventually("the error") { !store.isFixing(item) && !store.notices.isEmpty }
        let notice = try value(of: store.notices.last)
        try expect(notice.kind == .error && notice.text == "Could not let Codex use the settings of web-app." && notice.detail == "N" + reason.dropFirst(),
                   "the reason, and nothing else: \(notice)")
        try expect(store.panelLines.map { store.failure(of: $0) != nil } == [false, true] && store.place(of: notice) == .repos("web-app"),
                   "the error belongs to this row: \(store.panelLines)")
        // The user says yes in Codex itself.
        cli.attention = [files]
        await store.refresh().value
        try expect(store.notices.isEmpty, "nobody needs the old error: \(store.notices)")
    }

    /// The end of the Connect page has the same row, also when the status has none because no server is on yet.
    private static func checkCodexAfterConnect() async throws {
        let cli = FakeBackend()
        cli.codexTrust = ["api-server": "not_trusted", "mobile-app": "not_trusted"]
        cli.repoFacts = ["api-server": ["vendors": ["claude", "codex"]], "mobile-app": ["vendors": ["claude"]]]
        cli.worktrees = ["api-server": ["api-server-login"]]
        let store = await makeStore(cli)
        await store.scan(folder: URL(fileURLWithPath: "/tmp/dev")).value
        func found(_ name: String) throws -> FoundRepo { try value(of: store.scan.value?.repos.first { $0.name == name }) }
        try expect(try store.rowAboutCodex(in: found("api-server")) == nil, "no question before the repository is connected")
        for name in ["api-server", "mobile-app"] { await store.connect(try found(name)).value }
        let row = try value(of: store.rowAboutCodex(in: found("api-server")))
        try expect(store.attention.contains(row) && row.repo == "api-server", "the row of the status: \(row)")
        /// The notes of the page that say the same as the row.
        func notes(_ name: String) throws -> [String] {
            ConnectReview(try found(name), connected: store.repos).notes.filter { $0.contains("Codex does not trust") }
        }
        try expect(try notes("api-server").isEmpty, "nothing twice")
        try expect(try store.rowAboutCodex(in: found("mobile-app")) == nil && notes("mobile-app").count == 1, "Codex is not one of its agents, so a note is enough")
        // The user says yes in Codex itself. The status knows it first, and the page must not go back to its older check.
        cli.held = ["audit"]
        cli.codexTrust["api-server"] = "trusted"
        await store.refresh().value
        try expect(try store.rowAboutCodex(in: found("api-server")) == nil && notes("api-server").isEmpty, "no old answer")
        cli.release()
        try await eventually("a new check") { (try? found("api-server").plan?.codexTrust) == .trusted }

        // While no server is on, the status has no such row, and only a new check knows what Codex has heard.
        cli.codexTrust["api-server"] = "not_trusted"
        cli.on["api-server"] = ["linear": false]
        await store.refresh().value
        await store.checkAgain(try found("api-server")).value
        let own = try value(of: store.rowAboutCodex(in: found("api-server")))
        try expect(!store.attention.contains(own) && own == row, "the same words without the status: \(own)")
        try expect(try notes("api-server").isEmpty, "nothing twice")
        cli.codexTrust["api-server"] = "trusted"
        await store.checkChangedRepos()
        try expect(try store.rowAboutCodex(in: found("api-server")) == nil, "the user has said yes in Codex and comes back")
        let checks = cli.count("audit /tmp/dev/api-server")
        await store.checkChangedRepos()
        try expect(cli.count("audit /tmp/dev/api-server") == checks, "no check without a reason")
        cli.codexTrust["api-server"] = "refused"
        await store.checkAgain(try found("api-server")).value
        let refused = try value(of: store.rowAboutCodex(in: found("api-server")))
        store.fix(refused)
        try expect(store.confirmation?.message.hasSuffix(refusal) == true && refused.detail.hasPrefix("You told Codex not to"), "what the user told Codex: \(refused)")
        store.accept(try value(of: store.confirmation))
        try await eventually("the change") { !store.isFixing(refused) }
        try expect(try store.rowAboutCodex(in: found("api-server")) == nil && notes("api-server").isEmpty, "Codex uses the settings now")

        // The user has told Codex something else about a worktree. Only the check of the folder knows that.
        cli.codexTrust["api-server-login"] = "refused"
        await store.checkAgain(try found("api-server")).value
        try expect(try store.rowAboutCodex(in: found("api-server")) == nil
            && notes("api-server") == ["Codex does not trust the settings in api-server-login, so it ignores them."], "the name of the worktree")
        cli.codexTrust["api-server-login"] = nil
        await store.checkChangedRepos()
        try expect(try notes("api-server").isEmpty, "the user has changed that and comes back")
    }

    /// The user says yes in Codex itself, and the status knows it first. The checks of Health are from before.
    private static func checkYesInCodex() async throws {
        let cli = FakeBackend()
        cli.codexTrust = ["web-app": "not_trusted"]
        let store = await makeStore(cli)
        await store.loadHealth().value
        await store.loadAudit().value
        try expect(namesCodex(store), "a line in Health")
        cli.held = ["doctor"]
        cli.codexTrust["web-app"] = "trusted"
        await store.refresh().value
        try expect(store.attention.isEmpty && !namesCodex(store) && store.health.isLoading, "no old check: \(store.healthSummary.findings)")
        cli.release()
        try await eventually("the new checks") { !store.health.isLoading }
        await store.refresh().value
        try expect(!namesCodex(store) && cli.count("doctor") == 2, "the checks run once more, and not at every look: \(cli.calls)")
    }

    /// With the real tool, and with the settings of a Codex that nobody has. `store` has connected web-app.
    static func checkCodexTrust(_ cli: CLIRunner, _ store: AppStore, in home: URL) async throws {
        let fm = FileManager.default, folder = home.appendingPathComponent(".codex"), settings = folder.appendingPathComponent("config.toml")
        try fm.createDirectory(at: folder, withIntermediateDirectories: true)
        defer { try? fm.removeItem(at: folder) }
        func content() throws -> String { try String(contentsOf: settings, encoding: .utf8) }
        func write(_ text: String) async throws {
            try text.write(to: settings, atomically: true, encoding: .utf8)
            await store.refresh().value
        }
        func answer(to item: AttentionItem) async throws -> Notice {
            try letCodexUse(item, store)
            try await eventually("an answer") { !store.isFixing(item) }
            return try value(of: store.notices.last { $0.item == .codexTrust("web-app") })
        }
        /// The row of the app itself, which must have the words of the status.
        func ownRow() async throws -> AttentionItem? {
            await store.setServer("linear", in: "web-app", on: false).value
            let found = try value(of: store.scan.value?.repos.first)
            await store.checkAgain(found).value
            try expect(!store.attention.contains { $0.code == "codex_not_trusted" }, "no row while no server is on")
            let own = try store.rowAboutCodex(in: value(of: store.scan.value?.repos.first))
            await store.setServer("linear", in: "web-app", on: true).value
            return own
        }

        let original = "model = \"gpt-5\"\n"
        try await write(original)
        let item = try row(store), own = try await ownRow()
        try expect(own == item && item.command == "mcpscope trust web-app", "the words of the tool: \(item) \(String(describing: own))")
        let done = try await answer(to: item)
        try expect(done.kind == .success && done.backupID != nil && store.attention.allSatisfy { $0.code != item.code }, "the change: \(done)")
        let trusted = try content()
        try expect(trusted.hasPrefix(original) && trusted.contains(#"trust_level = "trusted""#), "Codex trusts the folder: \(trusted)")
        let again = try await answer(to: item)
        try expect(again.kind == .info && again.text.contains("already") && again.backupID == nil, "nothing to do: \(again)")

        await store.loadBackups().value
        let backup = try value(of: store.backups.value?.first { $0.id == done.backupID })
        try expect(backup.changeTitle == "Let Codex trust web-app" && backup.files.map(\.agent) == ["Codex"], "the backup: \(backup)")
        // Each undo can be undone too, and every question must be true.
        var last = done
        for step in ["ignores", "uses", "ignores"] {
            await store.askToUndo(last).value
            let question = try value(of: store.confirmation)
            store.accept(question)
            try await eventually("the undo") { !store.isPending(.backup(last.backupID ?? "")) }
            let isIgnored = store.attention.contains { $0.code == item.code }
            try expect(question.message.hasPrefix("Codex \(step) the settings of web-app again.") && isIgnored == (step == "ignores")
                && content() == (isIgnored ? original : trusted), "\(step): \(question) \(try content())")
            last = try value(of: store.notices.last)
        }
        await store.loadBackups().value
        try expect(store.backups.value?.prefix(4).map(\.changeTitle) == [
            "Took back Codex’s trust in web-app", "Let Codex trust web-app", "Took back Codex’s trust in web-app", "Let Codex trust web-app",
        ], "the name of each undo: \(store.backups.value?.prefix(4).map(\.changeTitle) ?? [])")

        // The user says yes in Codex itself. The older checks of Health and of the Connect page must not come back.
        await store.loadHealth().value
        await store.loadAudit().value
        func oldAnswers() throws -> [String] {
            let found = try value(of: store.scan.value?.repos.first)
            return (store.healthSummary.findings.map(\.title) + ConnectReview(found, connected: store.repos).notes).filter { $0.contains("Codex") }
        }
        try expect(try oldAnswers() == [item.title], "only the row of the status: \(try oldAnswers())")
        try await write(trusted)
        try expect(try oldAnswers().isEmpty, "nothing about Codex: \(try oldAnswers())")
        try await eventually("a new check") { store.health.value?.checks.contains { $0.name == "codex.trust" } == true }
        try expect(try oldAnswers().isEmpty, "nothing about Codex after the new check: \(try oldAnswers())")

        // The user says no in Codex while the question is open.
        try await write(original)
        store.fix(try row(store))
        let early = try value(of: store.confirmation), no = trusted.replacingOccurrences(of: #""trusted""#, with: #""untrusted""#)
        try await write(no)
        store.accept(early)
        try await eventually("the question again") { store.confirmation != nil }
        let refused = try row(store)
        try expect(store.confirmation?.message.hasSuffix(refusal) == true && store.confirmation?.id != early.id, "a question that names it: \(refused)")
        store.cancelConfirmation()
        let ownRefused = try await ownRow()
        try expect(try ownRefused == refused && refused.detail != item.detail && content() == no,
                   "the words about a refusal: \(refused) \(String(describing: ownRefused))")
        try await checkOtherFolder(cli, store, in: home)
        try expect(try content() == no, "Codex trusts no folder that nobody was asked about: \(try content())")

        // The tool explains the change before it fails.
        try fm.setAttributes([.posixPermissions: 0o555], ofItemAtPath: folder.path)
        defer { try? fm.setAttributes([.posixPermissions: 0o755], ofItemAtPath: folder.path) }
        let failed = try await answer(to: refused)
        try expect(failed.kind == .error && failed.detail?.contains("permission denied") == true && failed.detail?.contains("Codex then uses") == false,
                   "only the reason: \(failed)")
        store.dismiss(failed)
        try fm.setAttributes([.posixPermissions: 0o755], ofItemAtPath: folder.path)
        try fm.removeItem(at: settings)
        await store.refresh().value
        try expect(store.attention.allSatisfy { $0.code != item.code }, "no row without Codex: \(store.attention)")
    }

    /// Another folder gets the name while the question is open, and the app has not read the state since then.
    private static func checkOtherFolder(_ cli: CLIRunner, _ store: AppStore, in home: URL) async throws {
        func connect(_ folder: String) async throws -> URL {
            let root = home.appendingPathComponent(folder)
            _ = try await CLIRunner(binaryURL: URL(fileURLWithPath: "/usr/bin/git")).runRaw(["init", "--quiet", root.path])
            _ = try await cli.runRaw(["adopt", root.path, "--json"])
            _ = try await cli.toggle(repo: "docs-site", server: "linear", enabled: true)
            return root
        }
        func disconnect() async throws { _ = try await cli.runRaw(["remove-repo", "docs-site", "--clean", "--json"]) }
        let one = try await connect("one/docs-site")
        await store.refresh().value
        let item = try value(of: store.attention.first { $0.code == "codex_not_trusted" && $0.repo == "docs-site" })
        store.fix(item)
        let question = try value(of: store.confirmation)
        try await disconnect()
        _ = try await connect("two/docs-site")
        store.accept(question)
        try await eventually("a question about the other folder") { store.confirmation != nil }
        let next = try value(of: store.confirmation)
        try expect(question.command?.hasSuffix("/one/docs-site") == true && next.command?.hasSuffix("/two/docs-site") == true
            && next.message.hasPrefix("docs-site got another folder in the meantime, "), "the folder of each question: \(question) \(next)")
        store.cancelConfirmation()
        // Between the last look of the app and the command, only the tool can notice it.
        do {
            _ = try await cli.trustCodex(repoPath: one.path)
            throw Failure(description: "a folder that is no longer connected got the trust")
        } catch CLIRunnerError.executionFailed(_, let stderr) where stderr.contains("one/docs-site") {}
        try await disconnect()
        try FileManager.default.removeItem(at: one.deletingLastPathComponent())
        try FileManager.default.removeItem(at: home.appendingPathComponent("two"))
        await store.refresh().value
    }
}
