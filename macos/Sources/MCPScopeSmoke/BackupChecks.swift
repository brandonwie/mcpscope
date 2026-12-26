import Foundation
import MCPScopeCore
import MCPScopeUI

// The words of the Backups page, and what a restore, an undo and a deletion do.
@MainActor
extension MCPScopeSmoke {
    static func checkBackupPage() async throws {
        try checkBackupWords()
        try checkBackupKinds()
        try checkFailedChanges()
        try checkBackupFiles()
        try checkRestoreQuestions()
        try await checkRestore()
        try await checkDeletion()
        try await checkOnlyCopies()
    }

    /// Without a kind it is a backup of version 0.2 or 0.3.
    private static func backup(_ slug: String, path: String = "", _ items: [[String: String]] = [], kind: String? = nil, server: String? = nil,
                               hasKey: Bool = false, isSignedOut: Bool = false, isFinished: Bool = true, isRestored: Bool = false,
                               at time: String = "2026-01-02T03:04:05Z") throws -> BackupRecord {
        var record: [String: Any] = ["id": "backup \(time)", "created_at": time, "repo_slug": slug, "repo_path": path, "items": items]
        record["kind"] = kind
        record["server"] = server
        if hasKey { record["keys_rel"] = "saved" }
        if isSignedOut { record["signed_out"] = true }
        if isFinished { record["completed_at"] = time }
        if isRestored { record["restored_at"] = time }
        return try JSONDecoder().decode(BackupRecord.self, from: JSONSerialization.data(withJSONObject: record))
    }

    private static func item(_ kind: String, _ path: String, vendor: String = "", isNew: Bool = false) -> [String: String] {
        ["kind": kind, "original_path": path, "vendor": vendor, "entry_type": isNew ? "absent" : "file"]
    }

    private static let receipt = item("receipt", "/tmp/state/receipts/web-app.json", isNew: true)
    /// The global settings of Codex in the backup of `trust`, which has no folder of the repo.
    private static let trust = item("codex_trust", NSHomeDirectory() + "/.codex/config.toml", vendor: "codex")
    /// The same when Codex trusts the folder since the change. The tool leaves this out when Codex has no answer about it.
    private static let trustSince = trust.merging(["trust_level": "trusted"]) { $1 }

    // MARK: The list

    private static func checkBackupWords() throws {
        let done = try backup("web-app", path: "/tmp/web-app", [receipt])
        try expect(done.changeTitle == "Connected web-app" && done.note == nil && done.canRestore(among: [done]), "a finished change")
        let old = try backup("web-app", path: "/tmp/web-app", isFinished: false)
        try expect(old.outcome == .finished, "a backup of version 0.2, which never says that a change was finished")
        let restored = try backup("web-app", path: "/tmp/web-app", [receipt], isRestored: true)
        try expect(restored.note?.hasPrefix("Restored ") == true && restored.canRestore(among: [restored]), "a restored change")
        let undone = try backup("web-app", path: "/tmp/web-app", kind: "restore", isRestored: true)
        try expect(undone.changeTitle == "Restored web-app" && undone.note?.hasPrefix("Undone ") == true, "a restore that somebody took back: \(undone)")

        var calendar = Calendar(identifier: .gregorian)
        calendar.timeZone = .gmt
        let now = Date(goTimestamp: "2026-06-15T12:00:00Z")!
        let times = ["2026-06-15T11:00:00Z", "2026-06-10T11:00:00Z", "2026-06-15T11:30:00Z", "no time"]
        let days = BackupDay.days(of: try times.map { try backup("web-app", at: $0) }, now: now, calendar: calendar)
        try expect(days.count == 3 && days[0].title == "Today" && days[0].backups.map(\.createdAt) == [times[2], times[0]]
            && days[2].title == "Unknown date", "the newest day and the newest backup first: \(days.map(\.title))")
    }

    /// Every kind of change has words of its own, also when it failed.
    private static func checkBackupKinds() throws {
        let path = "/tmp/web-app"
        func titles(isFinished: Bool) throws -> [String] {
            try [
                backup("web-app", path: path, [receipt], kind: "connect", isFinished: isFinished),
                backup("web-app", path: path, kind: "read_only", isFinished: isFinished),
                backup("web-app", path: path, kind: "disconnect", isFinished: isFinished),
                backup("web-app", path: path, kind: "agents", isFinished: isFinished),
                backup("", [receipt], kind: "import", isFinished: isFinished),
                backup("home", [receipt], kind: "move", isFinished: isFinished),
                backup("", kind: "remove", server: "sentry", isFinished: isFinished),
                backup("start-over", kind: "start_over", isFinished: isFinished),
                backup("web-app", path: path, kind: "restore", isFinished: isFinished),
                backup("", kind: "restore", isFinished: isFinished),
                backup("home", kind: "restore", isFinished: isFinished),
                backup("", kind: "restore", server: "sentry", isFinished: isFinished),
                backup("start-over", kind: "restore", isFinished: isFinished),
                backup("web-app", [trustSince], kind: "trust", isFinished: isFinished),
                backup("home", [trust], kind: "restore", isFinished: isFinished),
                backup("home", [trust.merging(["trust_level": "untrusted"]) { $1 }], kind: "restore", isFinished: isFinished),
                backup("home", [trustSince], kind: "restore", isFinished: isFinished),
                backup("web-app", path: path, kind: "a_new_kind", isFinished: isFinished),
                backup("", kind: "a_new_kind", isFinished: isFinished),
            ].map(\.changeTitle)
        }
        let done = try titles(isFinished: true), failed = try titles(isFinished: false)
        try expect(done == [
            "Connected web-app", "Made web-app read only", "Disconnected web-app", "Changed agents of web-app", "Imported servers",
            "Moved the old data folders", "Removed sentry", "Started over", "Restored web-app", "Took back an import",
            "Took back the move of the old data", "Restored sentry", "Brought the old settings back", "Let Codex trust web-app",
            "Took back Codex’s trust in home", "Took back Codex’s trust in home", "Let Codex trust home", "Changed web-app", "Changed the settings",
        ], "every kind of change: \(done)")
        try expect(failed == [
            "Connecting web-app failed", "Making web-app read only failed", "Disconnecting web-app failed", "Changing agents of web-app failed",
            "Importing servers failed", "Moving the old data folders failed", "Removing sentry failed", "Starting over failed",
            "Restoring web-app failed", "Taking back an import failed", "Taking back the move of the old data failed", "Restoring sentry failed",
            "Bringing the old settings back failed", "Letting Codex trust web-app failed", "Taking back Codex’s trust in home failed",
            "Taking back Codex’s trust in home failed", "Letting Codex trust home failed", "Changing web-app failed", "Changing the settings failed",
        ], "every kind of change that failed: \(failed)")
        let old = try [backup("web-app", path: path), backup(""), backup("home"), backup("home", path: "/tmp/home")].map(\.changeTitle)
        try expect(old == ["Connected web-app", "Imported servers", "Moved the old data folders", "Connected home"], "no kind from an older CLI: \(old)")
    }

    private static func checkFailedChanges() throws {
        let path = "/tmp/mobile-app"
        let takenBack = try backup("mobile-app", path: path, [receipt], isFinished: false, isRestored: true)
        try expect(takenBack.note == "Taken back" && !takenBack.canRestore(among: [takenBack])
            && takenBack.explanation(canRestore: false).contains("nothing to restore"), "a change that went back at once: \(takenBack)")

        let failed = try backup("mobile-app", path: path, [receipt], isFinished: false, at: "2026-01-02T03:04:05Z")
        let before = try backup("mobile-app", path: path, [receipt], at: "2026-01-01T03:04:05Z")
        let other = try backup("web-app", path: "/tmp/web-app", [receipt], at: "2026-01-02T04:04:05Z")
        try expect(failed.canRestore(among: [other, failed, before]) && failed.explanation(canRestore: true).contains("disconnects mobile-app if it was not connected"),
                   "what a restore of a failed change does")
        // A restore would now disconnect a repository that works.
        let later = try backup("mobile-app", path: path, [receipt], at: "2026-01-02T03:06:05Z")
        try expect(!failed.canRestore(among: [other, later, failed, before]) && failed.explanation(canRestore: false).contains("a later one worked"),
                   "no restore of a change that has worked since then")
        let removal = try backup("", kind: "remove", server: "sentry", isFinished: false, at: "2026-01-02T03:04:05Z")
        let otherRemoval = try backup("", kind: "remove", server: "notion", at: "2026-01-02T04:04:05Z")
        try expect(removal.canRestore(among: [otherRemoval, removal]), "two servers are two things")

        // The tool knows more: the later change is taken back, and what took it back is no reason either.
        try expect(try answer(of: failed, canRestore: true).canRestore(among: [later, failed]), "a restore that the tool allows")
        let refused = try answer(of: failed, canRestore: false, why: "There is nothing to restore, because the tool says so.")
        try expect(!refused.canRestore(among: [refused]) && refused.explanation(canRestore: false) == "There is nothing to restore, because the tool says so.",
                   "the reason of the tool: \(refused.explanation(canRestore: false))")
    }

    /// The same backup with the answer of a tool that says whether it can go back.
    private static func answer(of backup: BackupRecord, canRestore: Bool, why: String? = nil) throws -> BackupRecord {
        var record = try JSONSerialization.jsonObject(with: JSONEncoder().encode(backup)) as? [String: Any] ?? [:]
        record["can_restore"] = canRestore
        record["why_not"] = why
        return try JSONDecoder().decode(BackupRecord.self, from: JSONSerialization.data(withJSONObject: record))
    }

    private static func checkBackupFiles() throws {
        let home = NSHomeDirectory()
        let files = try backup("web-app", path: "\(home)/dev/web-app", [
            receipt, item("repo_stub", "\(home)/dev/web-app/.mcp.json", vendor: "claude"),
            item("repo_stub", "/tmp/web-app-hotfix/.codex/config.toml", vendor: "codex", isNew: true),
            item("global_config", "\(home)/.claude.json"),
        ]).files
        try expect(files.map(\.group) == ["~/dev/web-app", "/tmp/web-app-hotfix", "Global Settings"]
            && files.map(\.name) == [".mcp.json", ".codex/config.toml", "~/.claude.json"]
            && files.map(\.agent) == ["Claude Code", "Codex", "Claude Code"] && files.map(\.wasNew) == [false, true, false], "the files: \(files)")

        // The backups of all other changes also name the files of agents that the repo never had.
        let two = [item("repo_stub", "/tmp/web-app/.mcp.json", vendor: "claude"), item("repo_stub", "/tmp/web-app/.codex/config.toml", vendor: "codex", isNew: true)]
        let counts = try ["connect", "disconnect", "remove", "restore"].map { try backup("web-app", path: "/tmp/web-app", two, kind: $0).files.count }
        try expect(counts == [2, 1, 1, 1], "no files that never were: \(counts)")

        let settings = try backup("web-app", [trust], kind: "trust").files
        try expect(settings.map(\.name) == ["~/.codex/config.toml"] && settings.map(\.group) == ["Global Settings"] && settings.map(\.agent) == ["Codex"],
                   "the settings of Codex: \(settings)")
    }

    // MARK: Questions

    private static func checkRestoreQuestions() throws {
        let claude = item("repo_stub", "/tmp/web-app/.mcp.json", vendor: "claude")
        let codex = item("repo_stub", "/tmp/web-app/.codex/config.toml", vendor: "codex", isNew: true)
        let global = item("global_config", "/tmp/.claude.json", vendor: "claude")
        let connect = try backup("web-app", path: "/tmp/web-app", [claude, codex, global])
        let repo = RestoreQuestion(connect)
        try expect(repo.title.hasPrefix("Take back “Connected web-app” (") && repo.title.hasSuffix(")?"), "the change in the title: \(repo.title)")
        for part in ["1 config file goes back to how it was, but later edits stay. New config files go away, unless they have other entries now.",
                     "In the global settings of Claude Code,", "web-app gets back the agents and switches that it had before",
                     "Other repositories, sign-ins and keys stay as they are now.", "You can undo this."] {
            try expect(repo.message.contains(part), "“\(part)” in: \(repo.message)")
        }
        let onlyNew = RestoreQuestion(try backup("web-app", path: "/tmp/web-app", [codex, codex])).message
        try expect(onlyNew.contains("\n\nNew config files go away") && !onlyNew.contains("goes back") && !onlyNew.contains("global settings"),
                   "only what is true: \(onlyNew)")
        let imported = RestoreQuestion(try backup("", [global]))
        try expect(imported.message.contains("except servers that a repository uses now") && imported.message.contains("sign-ins and other keys stay")
            && !imported.message.contains("later edits"), "what an import has added: \(imported)")
        let disconnected = RestoreQuestion(try backup("web-app", path: "/tmp/web-app", kind: "disconnect"))
        try expect(disconnected.message.hasPrefix("web-app is connected again, with the agents and switches that it had.\n\nOther repositories,"),
                   "no word about files when there are none: \(disconnected)")
        let moved = RestoreQuestion(try backup("home", kind: "move"))
        try expect(moved.message.contains("MCPScope stays in its new folder") && moved.done == "The config files are as they were before the move.",
                   "the settings do not move back: \(moved)")
        let undone = RestoreQuestion(try backup("web-app", path: "/tmp/web-app", kind: "restore"))
        try expect(undone.title.hasPrefix("Undo this restore (") && undone.button == "Undo" && undone.done == "The restore is undone.", "a restore: \(undone)")
        let made = RestoreQuestion(try backup("web-app", path: "/tmp/web-app", [claude, codex], kind: "restore")).message
        try expect(made.contains("later edits stay. Config files that the restore made go away,") && !undone.message.contains("the restore made"),
                   "files that nobody can count: \(made)")
        let failed = RestoreQuestion(try backup("web-app", path: "/tmp/web-app", kind: "disconnect", isFinished: false)).title
        try expect(failed.hasPrefix("Take back “Disconnecting web-app” ("), "no sentence inside the title: \(failed)")

        let trusted = RestoreQuestion(try backup("web-app", [trustSince], kind: "trust"), isUndo: true)
        try expect(trusted.title == "Undo letting Codex trust web-app?" && trusted.done == "Codex ignores the settings of web-app again."
            && trusted.message == "Codex ignores the settings of web-app again.\n\nIn the global settings of Codex, only the changes of MCPScope go back."
                + "\n\nEverything else stays as it is now. You can undo this.", "the trust of Codex: \(trusted)")
        let trustedAgain = RestoreQuestion(try backup("web-app", [trust], kind: "restore"))
        try expect(trustedAgain.title.hasPrefix("Undo this restore (") && trustedAgain.message.hasPrefix("Codex uses the settings of web-app again.\n\n"),
                   "the trust comes back: \(trustedAgain)")
        // Undo of this undo. The backups of both restores have the same kind.
        let takenBack = RestoreQuestion(try backup("web-app", [trustSince], kind: "restore"), isUndo: true)
        try expect(takenBack.title == "Undo this restore?" && takenBack.message.hasPrefix("Codex ignores the settings of web-app again.\n\n")
            && takenBack.done == "The restore is undone.", "the trust goes away again: \(takenBack)")

        // Right after a change the title names it, and the rest is the same.
        let undo = RestoreQuestion(connect, isUndo: true)
        try expect(undo.title == "Undo connecting web-app?" && undo.button == "Undo" && undo.message == repo.message && undo.done == repo.done, "Undo: \(undo)")
        let titles = try [backup("", kind: "import"), backup("", kind: "remove", server: "sentry"), backup("web-app", path: "/tmp/web-app", kind: "restore")]
            .map { RestoreQuestion($0, isUndo: true).title }
        try expect(titles == ["Undo importing servers?", "Undo removing sentry?", "Undo this restore?"], "every Undo names its change: \(titles)")
        try checkQuestionsOfNewKinds(claude)
    }

    private static func checkQuestionsOfNewKinds(_ file: [String: String]) throws {
        let last = "Other servers, sign-ins and keys stay as they are now. You can undo this."
        let removed = RestoreQuestion(try backup("", [file], kind: "remove", server: "github", hasKey: true))
        try expect(removed.title.hasPrefix("Take back “Removed github” (") && removed.message == """
            github comes back, in the repositories that used it. Its saved key comes back too.

            Their config files get its entry again, and later edits stay.

            \(last)
            """, "a server with a key: \(removed)")
        let signedOut = RestoreQuestion(try backup("", kind: "remove", server: "sentry", isSignedOut: true)).message
        try expect(signedOut == "sentry comes back, in the repositories that used it. Then sign in to it again.\n\n\(last)", "a server with an account: \(signedOut)")
        let gone = RestoreQuestion(try backup("", [file], kind: "restore", server: "sentry"))
        try expect(gone.title.hasPrefix("Undo this restore (") && gone.message.hasPrefix("sentry leaves MCPScope again, unless")
            && gone.message.contains("lose its entry again"), "a server that leaves again: \(gone)")
        let old = RestoreQuestion(try backup("start-over", kind: "start_over")), new = RestoreQuestion(try backup("start-over", kind: "restore"))
        try expect(old.title.hasPrefix("Take back “Started over” (") && old.message.hasPrefix("All old settings come back:")
            && old.message.contains("Config files, sign-ins and keys stay"), "the old settings: \(old)")
        try expect(new.title.hasPrefix("Undo this restore (") && new.message.hasPrefix("The settings from before the restore come back."), "the new settings: \(new)")
        let agents = RestoreQuestion(try backup("web-app", path: "/tmp/web-app", [file], kind: "agents"))
        try expect(agents.title.hasPrefix("Take back “Changed agents of web-app” (") && agents.message == """
            web-app gets back the agents that it had. A server that this change opened for an agent closes again, also in other \
            repositories, unless a newer repository needs it.

            The config files of web-app go back to how they were, but later edits stay.

            Everything else stays as it is now. You can undo this.
            """, "other agents: \(agents)")
        let unknown = RestoreQuestion(try backup("web-app", path: "/tmp/web-app", [file], kind: "a_new_kind")).message
        try expect(unknown == "This app does not know this kind of change, so it cannot say what comes back.\n\nYou can undo this.", "no promise: \(unknown)")
    }

    // MARK: Changes

    private static func record(_ id: String, kind: String = "connect", at time: String = "2026-01-02T03:04:05Z") -> [String: Any] {
        ["id": id, "kind": kind, "created_at": time, "completed_at": time, "repo_slug": "web-app", "repo_path": "/tmp/web-app"]
    }

    private static func checkRestore() async throws {
        let cli = PageBackend(), store = await makePageStore(cli)
        cli.records = [record("backup-7")]
        await store.loadBackups().value
        await store.loadConfigFiles().value
        store.askToRestore(try value(of: store.backups.value?.first))
        let question = try value(of: store.confirmation)
        try expect(question.button == "Restore" && !question.isDestructive && question.message.hasSuffix("You can undo this."), "a question: \(question)")
        let left = (1...6).map { "server-\($0) stays, because docs-site uses it." } + [
            "/tmp/web-app/.git/info/exclude still hides temporary files from Git.",
            "This is gone since then, and that change did not take it away, so it stays away: .mcp.json. The backup has a copy in /tmp/backup/.mcp.json.",
        ]
        (cli.undoID, cli.left) = ("backup-8", left)
        cli.records.insert(record("backup-8", kind: "restore"), at: 0)
        store.accept(question)
        try await eventually("a restore") { store.notices.last?.backupID == "backup-8" }
        try expect(cli.calls.contains("restore backup-7") && store.notices.last?.text == "Took back “Connected web-app”."
            && store.notices.last?.detail == left.joined(separator: "\n"), "what happened, and what did not: \(store.notices)")
        try await eventually("a look at the config files that are back") { cli.calls.filter { $0 == "check" }.count == 2 }

        let notice = try value(of: store.notices.last)
        await store.askToUndo(notice).value
        try expect(store.confirmation?.title == "Undo this restore?" && store.confirmation?.message.hasPrefix("web-app gets back") == true,
                   "a question that knows the change: \(String(describing: store.confirmation))")
        store.cancelConfirmation()
        // Without its backup nobody knows what the change was.
        cli.broken = ["backups"]
        let blind = await makePageStore(cli)
        await blind.askToUndo(notice).value
        try expect(blind.confirmation?.title == "Undo this change?" && blind.confirmation?.message.contains("edits") == false, "only what is always true")
        cli.broken = []
        await store.askToUndo(notice).value
        store.accept(try value(of: store.confirmation))
        try await eventually("the undo") { cli.calls.contains("restore backup-8") }

        // Somebody restores the same backup again, or only the user can take back what the change did.
        for (left, text, kind) in [([], "Nothing had to change.", Notice.Kind.info), (left, "Nothing changed.", .warning)] {
            (cli.restored, cli.left) = ([], left)
            store.askToRestore(try value(of: store.backups.value?.last))
            store.accept(try value(of: store.confirmation))
            try await eventually(text) { store.notices.last?.text == text }
            try expect(store.notices.last?.kind == kind && store.notices.last?.backupID == nil && (store.notices.last?.detail == nil) == left.isEmpty,
                       "nothing to undo: \(store.notices)")
        }
    }

    private static func checkOnlyCopies() async throws {
        let cli = PageBackend(), store = await makePageStore(cli)
        store.surfaceAppeared(.window)
        let notion = "the server notion in ~/web-app/.mcp.json", linear = "the server linear in ~/web-app/.mcp.json"
        var first = record("backup-1", kind: "agents")
        first["completed_at"] = nil
        first["later"] = "backup-2"
        first["can_restore"] = false
        first["only_copy_of"] = [notion, linear]
        cli.records = [record("backup-2"), first]
        await store.loadBackups().value
        let records = try value(of: store.backups.value), backup = records[1]
        try expect(backup.onlyCopyWarning == "This backup holds the only copy of \(notion) and \(linear)."
            && records[0].onlyCopyWarning == nil && records[0].later == nil, "only the backup with the last copy warns")
        try expect(!store.canRestore(backup) && backup.explanation(canRestore: false).contains("backup-2"), "the backup to restore first")

        store.askToDelete(records)
        let question = try value(of: store.confirmation)
        try expect(question.isDestructive && question.button == "Delete Permanently" && question.message.contains("\(notion) and \(linear) for good"),
                   "both servers before a deletion: \(question)")
        store.cancelConfirmation()
        try expect(!cli.calls.contains { $0.hasPrefix("delete") }, "Cancel leaves both backups alone")

        // An old answer cannot give up a different entry. Ask about what is there now.
        store.askToDelete(records)
        cli.records[1]["only_copy_of"] = [linear]
        store.accept(try value(of: store.confirmation))
        try await eventually("the changed list of servers") { store.confirmation?.hasNews == true && !store.isPending(.backup(backup.id)) }
        let changed = try value(of: store.confirmation)
        try expect(changed.message.contains(linear) && !changed.message.contains(notion) && cli.records.count == 2 && !cli.calls.contains { $0.hasPrefix("delete") },
                   "no permission for a changed list")
        store.cancelConfirmation()

        await store.loadBackups().value
        store.askToDelete(try value(of: store.backups.value))
        store.accept(try value(of: store.confirmation))
        try await eventually("both backups deleted") { cli.records.isEmpty }
        try expect(cli.calls.filter { $0.hasPrefix("delete") } == ["delete backup-2 backup-1 --confirm lost"],
                   "permission only for the named loss: \(cli.calls)")
    }

    private static func checkDeletion() async throws {
        let cli = PageBackend(), store = await makePageStore(cli)
        cli.records = (1...5).map { record("backup-\($0)", at: "2026-01-0\(6 - $0)T03:04:05Z") }
        // Without an open window the question would first open the page of the backup.
        store.surfaceAppeared(.window)
        await store.loadBackups().value
        func delete(_ ids: [Int], from route: Route) async throws -> Route {
            store.route = route
            store.askToDelete(store.backups.value?.filter { record in ids.contains { record.id == "backup-\($0)" } } ?? [])
            store.accept(try value(of: store.confirmation))
            try await eventually("a deletion") { store.backups.value?.contains { record in ids.contains { record.id == "backup-\($0)" } } == false }
            return store.route
        }
        try expect(try await delete([2], from: .backups("backup-2")) == .backups("backup-3"), "the next backup")
        try expect(try await delete([4], from: .backups("backup-3")) == .backups("backup-3"), "the same backup when another one goes away")
        // The page keeps a selection of several backups, and then the route has none.
        try expect(try await delete([3, 5], from: .backups()) == .backups("backup-1"), "the one before when there is no next")
        try expect(try await delete([1], from: .backups("backup-1")) == .backups(), "nothing when all are gone")

        // The list must not keep a backup that is gone only because another one is still there.
        cli.records = (6...7).map { record("backup-\($0)") }
        cli.stuck = "backup-6"
        await store.loadBackups().value
        store.askToDelete(store.backups.value ?? [])
        store.accept(try value(of: store.confirmation))
        try await eventually("the backup that is left") { store.backups.value?.map(\.id) == ["backup-6"] }
        try expect(store.notices.last?.kind == .error && store.notices.last?.text == "Could not delete all backups.", "a part of a deletion: \(store.notices)")
    }
}
