import Foundation
import MCPScopeCore
import MCPScopeUI

// The words of the Health page, and what its buttons do.
@MainActor
extension MCPScopeSmoke {
    static func checkHealthPage() async throws {
        try await checkHealthSummary()
        try await checkStoppedChanges()
        try await checkFirstLines()
        try await checkStartingService()
        try await checkFileFindings()
        try await checkRewrite()
        try await checkLostServers()
        try await checkUnreadableState()
        try await checkSupportReport()
    }

    private static func loadChecks(_ store: AppStore) async {
        await store.loadHealth().value
        await store.loadAudit().value
    }

    private static func checkHealthSummary() async throws {
        let cli = PageBackend(), store = await makePageStore(cli)
        cli.state.signedOut = ["linear", "sentry"]
        cli.state.revision += 1
        await store.refresh().value
        cli.checks = [
            ("manifest.validate", "ok", "4 servers, 2 repos", "The settings file is fine. Servers: 4, repositories: 2.", ""),
            ("broker.health", "ok", "connected via unix", "The service is running.", ""),
            ("broker.server.linear", "warn", "needs login (oauth=sign_in_required); run `x`", "linear needs a sign-in.", "Sign in with: x"),
            ("broker.server.notion", "ok", "enabled=true", "notion is fine.", ""),
            ("broker.server.sentry", "warn", "needs login (oauth=sign_in_required); run `x`", "sentry needs a sign-in.", "Sign in with: mcpscope login sentry"),
            ("broker.server.gone", "warn", "needs login", "gone needs a sign-in.", ""),
            ("render.drift", "ok", "", "All config files are up to date.", ""),
            ("codex.trust", "warn", "missing … for: /tmp/web-app", "Codex does not trust these folders yet: /tmp/web-app.", "Open Codex once."),
        ]
        await loadChecks(store)
        var health = store.healthSummary
        try expect(health.findings.map(\.title) == ["Sign in to linear", "Codex does not trust these folders yet", "sentry needs a sign-in"],
                   "each problem once, in the words of the status, and an unused server last: \(health.findings.map(\.title))")
        try expect(health.findings.map(\.button) == ["Sign In", nil, "Sign In"] && health.findings.map(\.glyph) == [.problem, .note, nil],
                   "an alarm only for what needs somebody")
        try expect(health.findings[1].detail == "/tmp/web-app\nOpen Codex once." && health.findings[2].detail == "No agent uses it through MCPScope now.",
                   "what to do about it: \(health.findings.map(\.detail))")
        try expect(health.findings.map(\.command) == ["mcpscope login linear", nil, "mcpscope login sentry"], "the command that does the same")
        try expect(health.fineTitle == "5 checks are fine" && health.fine.last == "No other settings of your agents get in the way.", "\(health.fine)")

        cli.readOnly = ["web-app"]
        cli.state.revision += 1
        await store.refresh().value
        health = store.healthSummary
        try expect(health.findings.map(\.title) == ["Codex does not trust these folders yet", "linear needs a sign-in", "sentry needs a sign-in"]
            && health.findings.map(\.glyph) == [.note, nil, nil], "a server of a read-only repo needs nobody: \(health.findings)")

        // The user signs in. The checks have not run again yet.
        cli.readOnly = []
        cli.state.signedOut = []
        cli.state.revision += 1
        await store.refresh().value
        try expect(store.healthSummary.findings.map(\.title) == ["Codex does not trust these folders yet"], "the newer state: \(store.healthSummary.findings.map(\.title))")

        cli.state.paused = ["notion"]
        cli.checks.append(("claude.needs_auth_cache", "warn", "x in /tmp/cache.json", "Claude Code remembers old sign-in problems.", "Delete it."))
        cli.state.revision += 1
        await store.refresh().value
        await store.loadHealth().value
        health = store.healthSummary
        try expect(health.findings.map(\.button) == ["Show in Finder", "Resume", nil] && health.findings.map(\.glyph) == [.problem, .paused, .note],
                   "a choice comes after the problems, and what is only good to know comes last: \(health.findings)")

        cli.state.paused = []
        cli.checks = [("manifest.validate", "ok", "", "a", ""), ("broker.server.notion", "warn", "not registered in mcpscope daemon",
                                                                  "The service does not know notion yet.", "Tell it with: x")]
        cli.state.revision += 1
        await store.refresh().value
        await store.loadHealth().value
        let missing = store.healthSummary.findings
        try expect(missing.map(\.title) == ["The service does not know notion yet"] && missing[0].button == "Tell the Service"
            && missing[0].detail == nil, "the button instead of a command: \(missing)")
        cli.syncErrors = ["notion-id: HTTP 400 bad request"]
        await store.tellServiceAboutServers().value
        try expect(store.notices.last?.kind == .warning && store.notices.last?.text == "The service did not accept notion."
            && store.notices.last?.detail == "notion-id: HTTP 400 bad request", "a server that the service has refused: \(store.notices)")
        cli.syncErrors = []
        await store.tellServiceAboutServers().value
        try expect(cli.calls.contains("sync") && store.notices.last?.text == "The service knows all servers.", "a service that reads its servers again")
        cli.checks.removeLast()
        await store.loadHealth().value
        try expect(store.healthSummary.fineTitle == "All 2 checks are fine", "the answer when nothing is wrong")

        // A result stays when a later check cannot run, and the page says so.
        cli.auditError = "no answer"
        await store.loadAudit().value
        health = store.healthSummary
        try expect(health.findings.map(\.title) == ["MCPScope could not look into the settings of your agents"] && health.fineTitle == "1 check is fine",
                   "an old result is no good news: \(health)")
    }

    private static func checkStoppedChanges() async throws {
        let cli = PageBackend(), store = await makePageStore(cli)
        let detail = "a change was stopped in the middle"
        cli.checks = [
            ("change.stopped", "warn", detail, "The last change of web-app stopped.", "Take it back with: mcpscope restore backup-1"),
            ("change.stopped", "warn", detail, "The last restore of api-server stopped.", "Finish it with: mcpscope restore backup-2"),
        ]
        await loadChecks(store)
        let rows = store.healthSummary.findings.filter { $0.id.hasPrefix("change.stopped:") }
        try expect(store.health.value?.checks.first?.title == "A change did not finish"
            && Set(rows.map(\.id)).count == 2 && rows.map(\.command) == ["mcpscope restore backup-1", "mcpscope restore backup-2"]
            && rows[0].title.contains("web-app") && rows[1].title.contains("api-server"), "both stopped changes with their commands: \(rows)")
    }

    /// As in the tool's own checks, interrupt two connections just before their receipts say they finished.
    static func checkStoppedChanges(with cli: CLIRunner, in home: URL) async throws {
        let git = try CLIRunner(binaryURL: URL(fileURLWithPath: "/usr/bin/git"))
        var ids: [String] = []
        for name in ["api-server", "mobile-app"] {
            let repo = home.appendingPathComponent("changes/\(name)")
            _ = try await git.runRaw(["init", "--quiet", repo.path])
            try #"{"mcpServers":{"notion":{"command":"my-notion"}}}"#.write(to: repo.appendingPathComponent(".mcp.json"), atomically: true, encoding: .utf8)
            let data = try await cli.runRaw(["adopt", "--vendors", "claude", "--servers", "notion", "--takeover-foreign", "--json", "--", repo.path])
            ids.append(try value(of: JSONDecoder().decode(AdoptResult.self, from: data).backupID))
        }
        for id in ids {
            let file = home.appendingPathComponent("state/backups/\(id)/receipt.json")
            var receipt = try value(of: JSONSerialization.jsonObject(with: Data(contentsOf: file)) as? [String: Any])
            receipt["completed_at"] = nil
            try JSONSerialization.data(withJSONObject: receipt).write(to: file, options: .atomic)
        }
        let store = AppStore(backend: cli, preferences: AppPreferences(defaults: MemoryDefaults()))
        await store.refresh().value
        await loadChecks(store)
        let stopped = store.healthSummary.findings.filter { $0.id.hasPrefix("change.stopped:") }
        try expect(stopped.count == 2 && Set(stopped.compactMap(\.command)) == Set(ids.map { "mcpscope restore " + $0 }),
                   "a way back for each stopped connection: \(stopped)")
        for id in ids.reversed() { _ = try await cli.restore(backupID: id) }
    }

    /// The checks need up to ten seconds. What the status knows does not wait for them.
    private static func checkFirstLines() async throws {
        let cli = PageBackend()
        let new = AppStore(backend: cli, preferences: AppPreferences(defaults: MemoryDefaults()))
        try expect(new.healthSummary.isChecking && new.healthSummary.findings.isEmpty, "nothing but the progress before the first state")
        let store = await makePageStore(cli)
        cli.checks = [("codex.trust", "warn", "missing … for: /tmp/web-app", "Codex does not trust these folders yet: /tmp/web-app.", "")]
        await store.loadHealth().value
        let first = store.healthSummary
        try expect(first.isChecking && first.findings.map(\.button) == ["Sign In"] && first.fineTitle == nil, "a button before the last check has ended: \(first)")
        await store.loadAudit().value
        try expect(!store.healthSummary.isChecking && store.healthSummary.findings.map(\.title) == ["Sign in to linear", "Codex does not trust these folders yet"],
                   "the other lines join below the first ones: \(store.healthSummary)")
    }

    /// While the service starts, the checks from before the start would contradict the line about it.
    private static func checkStartingService() async throws {
        let cli = PageBackend(), daemon = FakeDaemon(cli.state)
        cli.state.isRunning = false
        cli.state.paused = ["notion"]
        let store = await makePageStore(cli, daemon: daemon)
        cli.checks = [("broker.health", "warn", "x", "The service is not running.", "Open the MCPScope app, or run: mcpscope service install")]
        await loadChecks(store)
        try expect(store.healthSummary.findings.map(\.button) == ["Start"] && store.overviewProblemCount == 1,
                   "one line about a service that does not run: \(store.healthSummary)")
        daemon.isSlow = true
        let start = store.startService()
        try expect(store.healthSummary.findings.map(\.title) == ["Starting the service…"] && store.overviewProblemCount == 0,
                   "the same line while it starts, and nothing that needs the user: \(store.healthSummary)")
        daemon.isSlow = false
        await start.value

        cli.checks = [("broker.health", "ok", "x", "The service is running.", ""), ("broker.servers", "warn", "x", "The service did not give its list of servers.", ""),
                      ("broker.server.linear", "warn", "needs login (oauth=sign_in_required); run `x`", "linear needs a sign-in.", ""),
                      ("broker.server.notion", "warn", "kill-switched", "notion is paused everywhere.", "")]
        await store.loadHealth().value
        let before = store.healthSummary.findings
        try expect(before.map(\.title) == ["Sign in to linear", "The service did not give its list of servers", "notion is paused"], "a service that runs: \(before)")
        daemon.isSlow = true
        let restart = store.restartService()
        let during = store.healthSummary.findings
        try expect(during.map(\.title) == ["Starting the service…", "Sign in to linear", "notion is paused"] && during[1] == before[0] && during[2] == before[2],
                   "the other lines keep their words: \(during)")
        daemon.isSlow = false
        await restart.value
    }

    // MARK: Config files

    private static func checkFileFindings() async throws {
        let cli = PageBackend(), store = await makePageStore(cli)
        cli.state.signedOut = []
        cli.state.revision += 1
        await store.refresh().value
        // One of the two reads can fail while the other sees no change.
        cli.checks = [("render.drift", "fail", "permission denied", "MCPScope could not check the config files: permission denied.", "Try again.")]
        await loadChecks(store)
        try expect(store.healthSummary.findings.first?.title == "MCPScope could not check the config files", "the failure of the check")
        cli.checks = [("render.drift", "fail", "rendered per-repo configs drifted from manifest", "Some config files are out of date: a.", "x")]
        cli.files = [
            ("docs-site", "claude", ".mcp.json", "drift", ""), ("web-app", "claude", ".mcp.json", "refused_drift", "somebody changed the entry notion"),
            ("web-app", "codex", ".codex/config.toml", "drift", ""), ("web-app", "opencode", ".opencode/opencode.json", "refused_tracked", "Git tracks it"),
            ("web-app", "agy", ".agents/plugins/mcpscope-repo", "refused_foreign", "a link"), ("gone", "all", "", "skipped_missing", "the folder is gone"),
        ]
        cli.conflicts = [
            ("docs-site", "global_direct_shadows_or_duplicates", "claude", "notion", "x"), ("web-app", "global_direct_shadows_or_duplicates", "claude", "notion", "x"),
            ("web-app", "global_direct_shadows_or_duplicates", "claude", "linear", "x"), ("docs-site", "wrong_broker_endpoint", "codex", "linear", "x"),
            // The lines about these two files say it already: one is out of date, and MCPScope leaves the other one alone.
            ("web-app", "wrong_broker_endpoint", "codex", "linear", "x"), ("web-app", "wrong_broker_endpoint", "claude", "linear", "x"),
            ("web-app", "codex_missing_trust_row", "codex", "", "x"), ("web-app", "a_new_code", "cursor", "notion", "The words of a newer CLI."),
            ("web-app", "blocked_file", "claude", "", "x"),
        ]
        await loadChecks(store)
        let findings = store.healthSummary.findings
        let titles = [
            "2 config files are out of date", "A config file of web-app was changed by hand", "MCPScope does not write some config files of web-app",
            "The words of a newer CLI.", "linear and notion are also in the global settings of Claude Code", "The entry for linear in docs-site belongs to another repository or server",
        ]
        try expect(findings.map(\.title) == titles, "the files, then the ways around MCPScope: \(findings.map(\.title))")
        try expect(findings[0].places.map(\.path) == ["/tmp/docs-site/.mcp.json", "/tmp/web-app/.codex/config.toml"]
            && findings[0].places.map(\.agent) == ["Claude Code", "Codex"] && findings[0].detail == "Agents in docs-site and web-app still get the old settings.",
            "which files are old: \(findings[0])")
        try expect(findings[1].places.map(\.reason) == ["Somebody changed the entry notion."] && findings[2].places.count == 2, "why MCPScope leaves files alone")
        try expect(findings.map(\.button) == ["Rewrite", "Review…", "Review…", "Review…", "Review…", "Rewrite"], "a repair that helps: \(findings.map(\.button))")
        try expect(findings[5].detail == "Codex gets the wrong switches there until MCPScope writes its file again.", "why: \(findings[5])")
        // A newer status says it too, but only this report names the files.
        cli.problem = ["code": "files_old", "severity": "warning"]
        await store.refresh().value
        try expect(store.healthSummary.findings.map(\.title) == titles, "old files only once: \(store.healthSummary.findings.map(\.title))")
        cli.problem = nil

        // One entry in the global settings is about all repositories. The button leads to one where MCPScope can remove it.
        cli.conflicts = [("web-app", "global_direct_shadows_or_duplicates", "claude", "notion", "x")]
        cli.files = []
        for (readOnly, repo) in [([], "docs-site"), (["docs-site"], "web-app")] as [(Set<String>, String)] {
            cli.readOnly = readOnly
            cli.state.revision += 1
            await store.refresh().value
            await store.loadConfigFiles().value
            await store.loadAudit().value
            try expect(store.healthSummary.findings.map(\.repair) == [.review(folder: "/tmp/\(repo)")], "\(repo) to review: \(store.healthSummary.findings)")
        }
        cli.readOnly = []

        // Connect removes it only for a repository that has the server, and no repository has this one.
        cli.conflicts = [("web-app", "global_direct_shadows_or_duplicates", "claude", "sentry", "x")]
        cli.state.revision += 1
        await store.refresh().value
        await store.loadConfigFiles().value
        await store.loadAudit().value
        try expect(store.healthSummary.findings.map(\.button) == [nil] && store.healthSummary.findings[0].glyph == .problem
            && store.healthSummary.findings[0].detail?.hasSuffix(" does not stop it. Remove it there if no other repository needs it.") == true,
            "what to do without a button: \(store.healthSummary.findings)")

        // MCPScope does not serve Cursor, so nothing is wrong there.
        cli.conflicts = [("web-app", "global_direct_shadows_or_duplicates", "cursor", "notion", "x"), ("web-app", "direct_url_bypassing_broker", "cursor", "linear", "x")]
        cli.state.revision += 1
        await store.refresh().value
        await store.loadConfigFiles().value
        await store.loadAudit().value
        try expect(store.healthSummary.findings.map(\.glyph) == [.note, .note] && store.healthSummary.findings.allSatisfy { $0.button == nil },
                   "only good to know about an agent that MCPScope does not serve: \(store.healthSummary.findings)")

        cli.conflicts = [("web-app", "direct_url_bypassing_broker", "claude", "linear", "x")]
        cli.state.revision += 1
        await store.refresh().value
        await store.loadConfigFiles().value
        await store.loadAudit().value
        try expect(store.healthSummary.findings.map(\.title) == ["linear goes to its server directly in web-app"], "an entry that goes around MCPScope")
        cli.readOnly = ["web-app"]
        cli.state.revision += 1
        await store.refresh().value
        try expect(store.healthSummary.findings.isEmpty, "agents in a read-only repo keep their own entries")
        cli.readOnly = []
        cli.state.revision += 1
        await store.refresh().value

        cli.conflicts = [("web-app", "legacy_broker_endpoint", "codex", "linear", "x")]
        await loadChecks(store)
        try expect(store.healthSummary.findings.map(\.button) == ["Rewrite"], "MCPScope writes over its own old entry: \(store.healthSummary)")

        // Without a new report about the files the check speaks for itself.
        cli.broken = ["check"]
        await store.loadHealth().value
        try expect(store.healthSummary.findings.first?.title == "Some config files are out of date", "no answer from an old report")
        let other = await makePageStore(cli)
        await loadChecks(other)
        let first = other.healthSummary.findings[0]
        try expect(first.title == "Some config files are out of date" && first.detail == "a" && first.button == "Rewrite", "the words of the check: \(first)")
    }

    /// Git replaces or deletes a config file that MCPScope hides from it, and servers of the user are gone with it.
    private static func checkLostServers() async throws {
        let cli = PageBackend(), store = await makePageStore(cli)
        cli.state.signedOut = []
        cli.state.revision += 1
        await store.refresh().value
        let text = "/tmp/web-app: these servers of yours are gone, because Git or somebody else replaced or deleted the file: figma and wiki in /tmp/web-app/.mcp.json."
        cli.checks = [("render.lost", "warn", "x", text, "Put a copy into a backup with: mcpscope render --repo web-app")]
        cli.conflicts = [("web-app", "lost_servers", "", "", text)]
        cli.remedies["lost_servers"] = "Put a copy into a backup with: mcpscope render --repo web-app"
        await loadChecks(store)
        var found = store.healthSummary.findings
        try expect(found.map(\.title) == ["Servers of yours are gone from web-app"] && found.map(\.button) == ["Rewrite"]
            && found[0].detail?.hasPrefix("Git or somebody else replaced or deleted the file: figma and wiki in /tmp/web-app/.mcp.json.\n") == true,
            "which servers are gone, told once: \(found)")

        // The rewrite puts them into a backup, and then the page of that backup brings them back.
        cli.remedies["lost_servers"] = "A backup has a copy: `mcpscope restore backup-9` puts it back, or says where it is. To go on without it: `mcpscope backups delete backup-9 --confirm lost`."
        await store.rewriteConfigFiles().value
        try await eventually("a new look at the agents after a rewrite") { store.healthSummary.findings.map(\.repair) == [.open(.backups("backup-9"))] }
        found = store.healthSummary.findings
        try expect(found[0].detail?.hasSuffix("\nA backup has a copy.") == true, "no command for the terminal: \(found)")

        // The report about each repository leaves out one that is not connected any more.
        let one = "/tmp/old-app: this server of yours is gone, because Git or somebody else replaced or deleted the file: wiki in /tmp/old-app/.mcp.json."
        cli.conflicts.append(("old-app", "lost_servers", "", "", one))
        await store.loadAudit().value
        found = store.healthSummary.findings
        try expect(found.map(\.title) == ["Servers of yours are gone from web-app", "A server of yours is gone from old-app"], "one server, and two: \(found)")

        cli.conflicts = []
        await store.loadAudit().value
        found = store.healthSummary.findings
        try expect(found.map(\.title) == ["Servers of yours are gone"] && found[0].detail == text + "\nPut a copy into a backup with: mcpscope render --repo web-app",
                   "the words of the check, when nothing else knows it: \(found)")
        cli.checks = [("render.lost", "warn", "x", one, cli.remedies["lost_servers"] ?? "")]
        await store.loadHealth().value
        found = store.healthSummary.findings
        try expect(found.map(\.title) == ["A server of yours is gone"] && found[0].detail == one + "\nA backup has a copy.", "one server, and no command: \(found)")
        try await checkBackupsOfLostServers(cli, store)
    }

    private static func checkBackupsOfLostServers(_ cli: PageBackend, _ store: AppStore) async throws {
        func record(_ id: String, _ kind: String, _ entries: String, _ servers: [String], _ more: [String: Any] = [:]) -> [String: Any] {
            let item: [String: Any] = ["kind": "lost_servers", "vendor": "claude", "original_path": "/tmp/web-app/.mcp.json", "entry_type": "file",
                                       entries: servers.map { ["name": $0, "sha256": "x"] }]
            return ["id": id, "kind": kind, "created_at": "2026-01-02T03:04:05Z", "completed_at": "2026-01-02T03:04:05Z", "repo_slug": "web-app",
                    "repo_path": "/tmp/web-app", "items": [item]].merging(more) { $1 }
        }
        cli.records = [record("4", "restore", "added_entries", ["figma", "wiki"]), record("3", "lost", "removed_entries", ["figma", "wiki"]),
                       record("2", "restore", "added_entries", ["wiki"]), record("1", "lost", "removed_entries", ["wiki"], ["restored_at": "2026-01-02T04:04:05Z"])]
        await store.loadBackups().value
        let backups = store.backups.value ?? []
        try expect(backups.map(\.changeTitle) == ["Put back lost servers of web-app", "Kept lost servers of web-app", "Put back a lost server of web-app",
                                                  "Kept a lost server of web-app"], "a backup of these servers, and one of its restore: \(backups)")
        try expect(backups[1].files.map(\.name) == [".mcp.json"] && backups[1].files[0].lostServers == ["figma", "wiki"], "which ones they are")
        try expect(backups[1].explanation(canRestore: true) == "Git or somebody else replaced or deleted this file. A restore puts your servers back into it, "
            + "and you can undo it.", "no advice to delete a recovery copy")
        try expect(backups[3].explanation(canRestore: true).hasSuffix("A restore puts your server back into it, and you can undo it."), "only one after a restore")

        cli.records = [
            record("5", "lost", "removed_entries", ["figma"], ["ahead": true, "can_restore": false]),
            record("5a", "lost", "removed_entries", ["figma"], ["ahead": true, "can_restore": true]),
            record("5b", "lost", "removed_entries", ["figma"], ["ahead": true]),
            record("6", "lost", "removed_entries", ["figma"], ["ahead": true, "can_restore": true, "only_copy_of": ["the server figma in ~/web-app/.mcp.json"]]),
        ]
        await store.loadBackups().value
        let ahead = try value(of: store.backups.value?.first), needed = try value(of: store.backups.value?.last)
        let copies = try value(of: store.backups.value)
        try expect(store.canRestore(copies[1]) && !store.canRestore(copies[2]), "an explicit restore decision wins over the older tool fallback")
        let words = ahead.explanation(canRestore: store.canRestore(ahead))
        try expect(ahead.changeTitle == "Copied your servers in web-app" && !store.canRestore(ahead) && words.contains("in advance")
            && !words.contains("deleted") && !words.contains("delete this backup"), "no restore or loss while the originals are in place: \(words)")
        try expect(store.canRestore(needed) && RestoreQuestion(needed).title.hasPrefix("Restore missing servers in web-app")
            && !needed.explanation(canRestore: true).contains("delete"), "restore only when a server is missing")
        var question = RestoreQuestion(backups[1])
        try expect(question.title.hasPrefix("Put back the lost servers of web-app (") && question.done == "The lost servers of web-app are back."
            && question.message.hasPrefix("figma and wiki come back into the file that Git or somebody else replaced or deleted. What this file has now stays.")
            && !question.message.contains("goes back"), "a restore only adds servers: \(question)")
        try expect(RestoreQuestion(backups[0]).message.hasPrefix("figma and wiki leave the config file of web-app again, and later edits stay."), "and back")
        question = RestoreQuestion(backups[3])
        try expect(question.title.hasPrefix("Put back the lost server of web-app (") && question.message.hasPrefix("wiki comes back into the file")
            && question.done == "The lost server of web-app is back.", "one server is one: \(question)")
    }

    private static func checkRewrite() async throws {
        let cli = PageBackend()
        cli.state.signedOut = []
        let store = await makePageStore(cli)
        cli.checks = [("render.drift", "fail", "rendered per-repo configs drifted from manifest", "Some config files are out of date: a.", "x")]
        cli.files = [("docs-site", "claude", ".mcp.json", "drift", ""), ("docs-site", "codex", ".codex/config.toml", "drift", ""),
                     ("web-app", "claude", ".mcp.json", "refused_drift", "somebody changed the entry notion")]
        cli.rewrite = cli.files.map { ($0.repo, $0.agent, $0.path, $0.status == "drift" ? "updated" : $0.status, $0.detail) }
        await loadChecks(store)
        await store.rewriteConfigFiles().value
        let notice = try value(of: store.notices.last)
        try expect(notice.kind == .warning && notice.text == "Rewrote 2 config files. 1 stays as it is."
            && notice.detail == "/tmp/web-app/.mcp.json was changed by hand.", "what is new, and what is not: \(notice)")
        try await eventually("a page without the files that are new") {
            store.healthSummary.findings.map(\.title) == ["A config file of web-app was changed by hand"]
        }

        // Something else than a refusal can stop it, such as a folder where nobody may write. That is no good news.
        (cli.rewrite, cli.rewriteProblem) = ([cli.rewrite[2]], "docs-site: cannot change /tmp/docs-site/.mcp.json: permission denied")
        await store.rewriteConfigFiles().value
        let stopped = try value(of: store.notices.last)
        try expect(stopped.kind == .error && stopped.text == "Could not rewrite all config files."
            && stopped.detail == "docs-site: cannot change /tmp/docs-site/.mcp.json: permission denied\n/tmp/web-app/.mcp.json was changed by hand.",
                   "what stopped it, and the file that stays: \(stopped)")
        cli.rewriteProblem = nil
        cli.rewrite = [("docs-site", "claude", ".mcp.json", "updated", ""), ("docs-site", "codex", ".codex/config.toml", "updated", ""), cli.rewrite[0]]

        // A command that breaks off has written some files too.
        cli.rewrite[2].status = "unchanged"
        cli.broken = ["render"]
        await store.rewriteConfigFiles().value
        try expect(store.notices.last?.kind == .error && store.notices.last?.detail == "permission denied", "why it did not work: \(store.notices)")
        try await eventually("the files as they are now") { store.healthSummary.findings.isEmpty }
        cli.broken = []
        await store.rewriteConfigFiles().value
        try expect(store.notices.map(\.text) == ["The config files of all repositories are up to date."], "good news only when it is true: \(store.notices)")

        func words(_ states: [String]) throws -> Rewrite {
            Rewrite(try cli.report(states.enumerated().map { ("a", "claude", "\($0)", $1, "a link") }))
        }
        let refused = try words(["refused_tracked", "refused_foreign", "unchanged"])
        try expect(refused.title == "2 config files stay as they are." && refused.detail == "/tmp/a/0: a link.\n/tmp/a/1: a link.", "no new file at all: \(refused)")
        try expect(try words(["updated", "refused_drift", "refused_drift"]).title == "Rewrote 1 config file. 2 stay as they are.", "one new file")
    }

    // MARK: No state

    private static func checkUnreadableState() async throws {
        let cli = PageBackend(), store = await makePageStore(cli)
        cli.checks = [("manifest.validate", "fail", "x", "MCPScope's settings file ~/.mcpscope/manifest.json is damaged in line 3: unexpected end.",
                       "Correct the file, or put back the copy from today (later changes are lost): cp ~/a ~/b")]
        cli.auditError = "validate manifest"
        cli.state.signedOut = []
        cli.state.revision += 1
        await store.refresh().value
        await loadChecks(store)
        let damaged = store.healthSummary.findings
        try expect(damaged.map(\.title) == ["MCPScope cannot use its settings file"] && damaged[0].glyph == .critical
            && damaged[0].detail == "MCPScope's settings file ~/.mcpscope/manifest.json is damaged in line 3: unexpected end.\n"
                + "Correct the file, or put back the copy from today (later changes are lost): cp ~/a ~/b"
            && damaged[0].button == "Show in Finder" && damaged[0].command == "cp ~/a ~/b", "one reason, and the way back: \(damaged)")

        cli.checks[0] = ("manifest.validate", "fail", "x", "The settings are still in the folders of an older version.", "Move them with: mcpscope migrate-home")
        cli.state.hasLegacyHome = true
        cli.state.revision += 1
        await store.refresh().value
        await store.loadHealth().value
        let old = store.healthSummary.findings
        try expect(old.map(\.button) == ["Move Data…"] && old[0].detail == nil && old[0].command == "mcpscope migrate-home", "data that must move first: \(old)")
        // The status knows it too. There is no line about the service, because it can only start after that.
        cli.problem = ["code": "old_data", "title": "Your settings are still in the folders of an older version", "action": "move_data"]
        cli.checks.append(("broker.health", "fail", "x", "The service is not running.", "Open the MCPScope app, or run: mcpscope service install"))
        cli.state.isRunning = false
        cli.state.revision += 1
        await store.refresh().value
        await store.loadHealth().value
        try expect(store.healthSummary.findings.map(\.title) == ["Your data must move once"], "one line about old data: \(store.healthSummary.findings)")
        (cli.problem, cli.state.isRunning, cli.state.hasLegacyHome) = (nil, true, false)
        cli.checks.removeLast()

        // The status cannot read the file either.
        cli.state.hasManifest = false
        let blind = await makePageStore(cli)
        try expect(blind.healthSummary.findings.map(\.button) == ["Try Again"], "a way out while nobody knows more: \(blind.healthSummary)")
        await loadChecks(blind)
        try expect(blind.answer().headline.title == "MCPScope cannot read its state"
            && blind.healthSummary.findings.map(\.title) == ["MCPScope cannot use its settings file"],
            "the reason only once: \(blind.healthSummary)")

        cli.state.hasManifest = true
        cli.broken = ["doctor"]
        let other = await makePageStore(cli)
        await loadChecks(other)
        let failed = other.healthSummary
        try expect(failed.findings.map(\.title) == ["MCPScope could not run the checks"] && failed.fineTitle == nil, "checks that did not run: \(failed)")
    }

    private static func checkSupportReport() async throws {
        let cli = PageBackend(), store = await makePageStore(cli)
        cli.checks = [("broker.server.linear", "warn", "needs login at /tmp/secret-place", "linear needs a sign-in.", "Sign in.")]
        cli.files = [("web-app", "claude", ".mcp.json", "drift", "a reason"), ("web-app", "codex", ".codex/config.toml", "drift", "")]
        await store.loadHealth().value
        await store.loadVersions().value
        try expect(PartVersion.all(in: nil, app: nil, service: .reading, isLoading: true).allSatisfy { $0.version == "…" }
            && PartVersion.all(in: nil, app: nil, service: .unknown).allSatisfy { $0.version == "Not known" }, "no version yet, and no version at all")
        try expect(PartVersion.all(in: store.versions.value, app: nil, service: .notRunning).last?.version == "Not running", "a service without a version")
        let report = store.supportReport(app: "0.4.0")
        for line in ["App: 0.4.0", "Command Line Tool: 0.4.0 (abc)", "Service: Running", "warn  broker.server.linear (sign_in_required)", "2  drift"] {
            try expect(report.contains("\n\(line)\n"), "“\(line)” in: \(report)")
        }
        for secret in ["/tmp", NSHomeDirectory(), "web-app", "a reason", "needs"] { try expect(!report.contains(secret), "no “\(secret)” in: \(report)") }
        try expect(store.serviceLogFile?.path == "/tmp/state/logs/daemon.log", "the log beside the socket")
    }
}
