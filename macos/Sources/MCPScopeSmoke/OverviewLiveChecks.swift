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

        await store.askToUndo(notice).value
        try expect(store.confirmation?.title == "Undo removing notion?", "the change in the question: \(String(describing: store.confirmation))")
        store.accept(try value(of: store.confirmation))
        // `mcpscope restore` can end well and still leave the server away.
        try await eventually("a server that is back") { isOn() && store.backups.value?.first?.kind == "restore" }
        let restore = try value(of: store.backups.value?.first)
        try expect(restore.changeTitle == "Restored notion", "a restore of a server: \(restore)")

        store.askToDelete([restore])
        store.accept(try value(of: store.confirmation))
        try await eventually("a deleted backup") { store.backups.value?.first?.id == removal.id }
        await store.loadBackups().value
        try expect(store.backups.value?.first?.id == removal.id, "a backup that does not come back: \(String(describing: store.backups))")
    }
}
