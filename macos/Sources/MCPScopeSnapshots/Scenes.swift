import Foundation
import MCPScopeCore
import MCPScopeUI
import SwiftUI

/// One picture: a surface with made-up data in one state.
struct Scene {
    enum Surface {
        case panel
        case window(Route)
        case settings
    }

    let name: String
    let surface: Surface
    let mood: Sample.Mood
    /// Loads or opens what the picture shows, as a user would.
    var prepare: @MainActor (AppStore) async -> Void = { _ in }
    /// Changes the made-up data for this picture.
    var setUp: @MainActor (Sample) -> Void = { _ in }

    @MainActor static let all: [Scene] = [
        Scene(name: "panel-ok", surface: .panel, mood: .fine),
        Scene(name: "panel-attention", surface: .panel, mood: .attention),
        Scene(name: "panel-stopped", surface: .panel, mood: .stopped),
        Scene(name: "panel-first-start", surface: .panel, mood: .empty),
        Scene(name: "panel-many", surface: .panel, mood: .many),

        Scene(name: "window-overview", surface: .window(.overview), mood: .fine),
        Scene(name: "window-overview-attention", surface: .window(.overview), mood: .attention),
        Scene(name: "window-servers", surface: .window(.servers("linear")), mood: .attention),
        Scene(name: "window-servers-many", surface: .window(.servers("google-analytics-reporting")), mood: .many),
        Scene(name: "window-activity", surface: .window(.activity()), mood: .attention),
        Scene(name: "window-repository", surface: .window(.repos("web-app")), mood: .fine),
        Scene(name: "window-repository-attention", surface: .window(.repos("web-app")), mood: .attention),
        Scene(name: "window-connect-first-start", surface: .window(.connect), mood: .empty) { await $0.loadImports().value },
        .connect("review", "admin-panel"),
        .connect("several", ""),
        .connect("new", "api-gateway"),
        .connect("tracked", "marketing-site"),
        .connect("no-agent", "marketing-site") { store in
            await choose(in: store) { ($0.agents, $0.keepsTrackedClaudeConfig) = (["claude"], false) }
        },
        .connect("one-found", "clients"),
        .connect("only-reading", "clients/storefront") { await choose(in: $0) { $0.readOnly = true } },
        .connect("b3", "design-tokens"),
        .connect("not-git", "meeting-notes"),
        .connect("failed", "old-prototype"),
        .connect("refused", "search-service"),
        .connect("subfolder", "admin-panel/packages/api"),
        .connect("worktree", "web-app-checkout"),
        .connect("nothing", "../Downloads"),
        .connect("unreadable", "locked"),
        .connect("gone", "gone"),
        Scene(name: "window-connect-searching", surface: .window(.connect), mood: .fine) {
            $0.scan(folder: dev("huge"))
            await $0.loadImports().value
        },
        .connect("connected", "admin-panel", then: connectFirst),
        .connect("copies", "admin-panel") {
            await connectFirst(in: $0)
            await removeCopies(in: $0)
        },
        .connect("repair", "docs-site"),
        .connect("read-only", "design-tokens", then: connectFirst),
        Scene(name: "window-connect-loading", surface: .window(.connect), mood: .fine, setUp: { $0.importsHang = true }),
        .connect("question", "admin-panel", then: removeCopies),
        Scene(name: "window-connect-many", surface: .window(.connect), mood: .many) { await $0.loadImports().value },
        Scene(name: "window-connect-long-name", surface: .window(.connect), mood: .many) {
            await $0.scan(folder: dev("customer-support-dashboard-next")).value
            await $0.loadImports().value
        },
        // The page reads the settings again when it opens.
        Scene(name: "window-connect-old-list", surface: .window(.connect), mood: .fine, prepare: { await $0.loadImports().value },
              setUp: { $0.importsFailLater = true }),
        Scene(name: "window-connect-old-data", surface: .window(.connect), mood: .empty, setUp: { $0.hasLegacyHome = true }),
        Scene(name: "window-connect-removal", surface: .window(.connect), mood: .fine) {
            await $0.loadImports().value
            $0.setImportRemovesGlobalEntries(true)
        },
        Scene(name: "window-connect-broken-settings", surface: .window(.connect), mood: .empty, setUp: { $0.importsAreBroken = true }),
        Scene(name: "window-connect-two-folders", surface: .window(.connect), mood: .fine) {
            await $0.loadImports().value
            _ = $0.scan(dropped: [URL(fileURLWithPath: "/usr"), URL(fileURLWithPath: "/bin")])
        },
        Scene(name: "window-health", surface: .window(.health), mood: .attention) { await $0.loadHealth().value },
        Scene(name: "window-backups", surface: .window(.backups("backup-1")), mood: .fine) { await $0.loadBackups().value },
        Scene(name: "settings", surface: .settings, mood: .fine) { await $0.loadVersions().value },
        Scene(name: "settings-stopped", surface: .settings, mood: .stopped, prepare: { await $0.loadVersions().value },
              setUp: { $0.link = link(installed: false) }),
        Scene(name: "settings-other-copy", surface: .settings, mood: .empty, prepare: { await $0.loadVersions().value },
              setUp: { $0.link = link(installed: false, otherCopy: "/opt/homebrew/bin/mcpscope") }),
        Scene(name: "settings-old-data", surface: .settings, mood: .empty, prepare: { await $0.loadVersions().value },
              setUp: { $0.hasLegacyHome = true }),
        // Clearing the cache fails, because the sample has no such command.
        Scene(name: "settings-in-the-way", surface: .settings, mood: .fine, prepare: { store in
            await store.loadVersions().value
            await store.clearCache().value
        }, setUp: { $0.link = link(installed: false, conflict: true) }),
    ]

    /// The Connect page after the user has chosen this folder below ~/dev.
    @MainActor
    private static func connect(_ name: String, _ folder: String, then next: @escaping @MainActor (AppStore) async -> Void = { _ in }) -> Scene {
        Scene(name: "window-connect-\(name)", surface: .window(.connect), mood: .fine) { store in
            await store.loadImports().value
            await store.scan(folder: dev(folder)).value
            await next(store)
        }
    }

    @MainActor
    private static func connectFirst(in store: AppStore) async {
        guard let repo = store.scan.value?.repos.first else { return }
        await store.connect(repo).value
    }

    /// The user wants to remove the copies in the global settings too.
    @MainActor
    private static func removeCopies(in store: AppStore) async { await choose(in: store) { $0.removesGlobalEntries = true } }

    @MainActor
    private static func choose(in store: AppStore, _ edit: (inout ConnectOptions) -> Void) async {
        guard let repo = store.scan.value?.repos.first else { return }
        var options = repo.options
        edit(&options)
        await store.setOptions(options, of: repo).value
    }

    private static func dev(_ folder: String) -> URL {
        URL(fileURLWithPath: NSHomeDirectory() + "/dev/" + folder).standardizedFileURL
    }

    private static func link(installed: Bool, conflict: Bool = false, otherCopy: String? = nil) -> CLILinkStatus {
        CLILinkStatus(linkPath: NSHomeDirectory() + "/.local/bin/mcpscope", targetPath: "", installed: installed, conflict: conflict,
                      inShellPath: true, otherCopy: otherCopy)
    }
}
