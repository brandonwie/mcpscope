import Foundation
import MCPScopeCore
import MCPScopeUI

// The pages Overview, Health and Backups with the answers of the real CLI. They only see the temporary home of `run()`.
@MainActor
extension MCPScopeSmoke {
    /// The answers of the real CLI in the temporary folder of `run()`, where `demo-repo` is connected.
    static func checkOverviewPages(with cli: CLIRunner) async throws {
        let store = AppStore(backend: cli, preferences: AppPreferences(defaults: MemoryDefaults()))
        await store.refresh().value
        await store.loadHealth().value
        await store.loadAudit().value
        await store.loadBackups().value
        let files = try value(of: store.configFiles.value?.files)
        try expect(files.contains { $0.vendor == "claude" } && files.allSatisfy { $0.state == .upToDate }, "config files that are up to date: \(files)")
        let health = store.healthSummary
        try expect(health.findings.first?.title.lowercased().contains("service") == true && !health.fine.isEmpty, "a service that does not run: \(health)")
        try expect(health.findings.allSatisfy { !$0.title.contains("Codex") }, "no problem without Codex on this computer: \(health.findings)")
        try await checkRewrite(store, of: files)
        try await checkBackupPage(store)
        try await checkRemovedServer(store, cli)
        try await checkChangedAgents(store, cli)
    }

    /// One config file of `demo-repo` is gone, and somebody has changed another one.
    private static func checkRewrite(_ store: AppStore, of files: [ConfigFile]) async throws {
        let mine = files.filter { $0.repo == "demo-repo" }
        guard let changed = mine.first(where: { $0.path.hasSuffix("/.mcp.json") }), let gone = mine.first(where: { $0.path.hasSuffix(".toml") }) else { return }
        let original = try String(contentsOfFile: changed.path, encoding: .utf8), address = "/mcp/r/demo-repo/"
        try expect(original.contains(address), "an address of MCPScope in \(changed.path)")
        // With only another repository in it the address would still be MCPScope's own, and a newer CLI writes over that.
        try original.replacingOccurrences(of: address, with: "/somewhere/else/").write(toFile: changed.path, atomically: true, encoding: .utf8)
        try FileManager.default.removeItem(atPath: gone.path)
        await store.rewriteConfigFiles().value
        let notice = try value(of: store.notices.last)
        try expect(notice.kind == .warning && notice.text.hasPrefix("Rewrote ") && notice.text.hasSuffix("1 stays as it is.")
            && notice.detail?.hasSuffix(".mcp.json was changed by hand.") == true && FileManager.default.fileExists(atPath: gone.path),
            "a file that MCPScope has written, and one that it has left alone: \(notice)")
        try await eventually("only the file that somebody has changed") {
            store.configFiles.value?.files.filter { $0.state != .upToDate }.map(\.path) == [changed.path]
        }
        try original.write(toFile: changed.path, atomically: true, encoding: .utf8)
        await store.rewriteConfigFiles().value
        try expect(store.notices.last?.kind == .success, "all files as they were: \(store.notices)")
    }

    /// `demo-repo` has just been connected. A restore takes that back, and Undo brings it here again.
    private static func checkBackupPage(_ store: AppStore) async throws {
        let connect = try value(of: store.backups.value?.first), config = try value(of: connect.files.first { $0.name == ".mcp.json" })
        try expect(connect.changeTitle == "Connected demo-repo" && connect.note == nil && config.agent == "Claude Code" && !config.wasNew,
                   "a backup from before the repo was connected: \(connect)")
        guard connect.kind != nil else { return print("MCPScopeSmoke: this CLI has no Undo for a restore, checked with made-up answers only") }

        store.askToRestore(connect)
        store.accept(try value(of: store.confirmation))
        try await eventually("a repo that left") { store.repo("demo-repo") == nil && store.backups.value?.first?.kind == "restore" }
        let restore = try value(of: store.backups.value?.first), notice = try value(of: store.notices.last)
        try expect(restore.changeTitle == "Restored demo-repo" && notice.backupID == restore.id && notice.text == "Took back “Connected demo-repo”."
            && store.backups.value?.first { $0.id == connect.id }?.note?.hasPrefix("Restored today, ") == true, "a change that went back: \(notice)")
        await store.askToUndo(notice).value
        store.accept(try value(of: store.confirmation))
        try await eventually("a repo that is back") {
            store.repo("demo-repo") != nil && store.backups.value?.first { $0.id == connect.id }?.restoredDate == nil
        }
        try expect(store.backups.value?.first { $0.id == restore.id }?.note?.hasPrefix("Undone today, ") == true, "a restore that went back")
    }

    /// A server leaves MCPScope, and Undo brings it back. Then the backup of that goes away.
    private static func checkRemovedServer(_ store: AppStore, _ cli: CLIRunner) async throws {
        guard (try? await cli.runRaw(["help", "remove"])) != nil else {
            return print("MCPScopeSmoke: this CLI cannot remove a server, checked with made-up answers only")
        }
        func isOn() -> Bool { store.repo("demo-repo")?.servers.contains { $0.name == "notion" && $0.enabled } == true }
        try expect(isOn(), "a server that can leave")
        store.askToRemoveServer("notion")
        store.accept(try value(of: store.confirmation))
        try await eventually("a server that left") { !isOn() && store.notices.last?.text == "Removed notion." }
        await store.loadBackups().value
        let removal = try value(of: store.backups.value?.first), notice = try value(of: store.notices.last)
        try expect(removal.changeTitle == "Removed notion" && notice.backupID == removal.id, "a removal in the list: \(removal)")

        let file = try value(of: store.configFiles.value?.files.first { $0.path.hasSuffix("/demo-repo/.mcp.json") }).path
        let own = try String(contentsOfFile: file, encoding: .utf8)
        await store.askToUndo(notice).value
        try expect(store.confirmation?.title == "Undo removing notion?", "the change in the question: \(String(describing: store.confirmation))")
        store.accept(try value(of: store.confirmation))
        // `mcpscope restore` can end well and still leave the server away.
        try await eventually("a server that is back") { isOn() && store.backups.value?.first?.kind == "restore" }
        let restore = try value(of: store.backups.value?.first)
        try expect(restore.changeTitle == "Restored notion", "a restore of a server: \(restore)")

        // Removing notion brought the original entry back. Undo replaced it with the one of MCPScope.
        let managed = try String(contentsOfFile: file, encoding: .utf8)
        try expect(own.contains("https://mcp.notion.com/mcp") && !managed.contains("https://mcp.notion.com/mcp")
            && restore.onlyCopyOf.count == 1 && restore.onlyCopyOf[0].contains("the server notion in "), "the original entry of notion: \(restore.onlyCopyOf)")

        // The list is from a moment when the original was still in the file. The tool must refuse that first Delete.
        try own.write(toFile: file, atomically: true, encoding: .utf8)
        let old = try value(of: try await cli.backups().first { $0.id == restore.id })
        try managed.write(toFile: file, atomically: true, encoding: .utf8)
        try expect(old.onlyCopyOf.isEmpty, "no loss while the file still has the entry")
        store.askToDelete([old])
        let ordinary = try value(of: store.confirmation)
        try expect(ordinary.button == "Delete" && !ordinary.message.contains("notion"), "an ordinary deletion")
        store.accept(ordinary)
        try await eventually("a second question about notion") { store.confirmation != nil && !store.isPending(.backup(restore.id)) }
        let question = try value(of: store.confirmation)
        try expect(question.hasNews && question.isDestructive && question.message.contains(restore.onlyCopyOf[0])
            && store.backups.value?.first?.id == restore.id, "the refusal leaves the backup in place and names the loss: \(question)")
        store.accept(question)
        try await eventually("a deleted backup") { store.backups.value?.first?.id == removal.id }
        await store.loadBackups().value
        try expect(store.backups.value?.first?.id == removal.id, "a backup that does not come back: \(String(describing: store.backups))")
    }

    /// Somebody has changed an entry of MCPScope, and then its agent leaves the repo. From then on only the backup has that entry.
    private static func checkChangedAgents(_ store: AppStore, _ cli: CLIRunner) async throws {
        let agents = try value(of: store.repo("demo-repo")).vendors
        guard agents.contains("codex"), (try? await cli.runRaw(["help", "agents"])) != nil else {
            return print("MCPScopeSmoke: this CLI cannot choose the agents, checked with made-up answers only")
        }
        let config = try value(of: store.configFiles.value?.files.first { $0.repo == "demo-repo" && $0.path.hasSuffix(".toml") }).path
        let original = try String(contentsOfFile: config, encoding: .utf8), entry = "[mcp_servers.notion]\n"
        let changed = original.replacingOccurrences(of: entry, with: entry + "enabled = false\n")
        try expect(changed != original, "an entry of notion in \(config)")
        defer { try? original.write(toFile: config, atomically: true, encoding: .utf8) }
        try changed.write(toFile: config, atomically: true, encoding: .utf8)
        await store.setAgents(["claude"], of: "demo-repo").value
        await store.loadBackups().value
        let backup = try value(of: store.backups.value?.first)
        guard backup.kind == "agents" else {
            await store.setAgents(agents, of: "demo-repo").value
            return print("MCPScopeSmoke: this CLI keeps no backup of a change of agents, checked with made-up answers only")
        }
        try expect(backup.changeTitle == "Changed agents of demo-repo" && store.repo("demo-repo")?.vendors == ["claude"], "other agents: \(backup)")

        store.askToRestore(backup)
        store.accept(try value(of: store.confirmation))
        try await eventually("the agents from before") { store.repo("demo-repo")?.vendors == agents }
        try expect(try String(contentsOfFile: config, encoding: .utf8) == changed, "the entry that only the backup had")
    }
}
