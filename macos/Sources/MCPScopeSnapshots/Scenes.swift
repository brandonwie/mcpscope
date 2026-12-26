import Foundation
import MCPScopeCore
import MCPScopeUI
import SwiftUI

/// One picture: a surface with made-up data in one state.
struct Scene {
    enum Surface {
        case panel
        /// The panel after somebody has typed this.
        case search(String)
        case window(Route)
        case settings
        /// A form alone, because the picture of a window has no sheets.
        case form(AnyView)
    }

    let name: String
    let surface: Surface
    let mood: Sample.Mood
    /// Loads or opens what the picture shows, as a user would.
    var prepare: @MainActor (AppStore) async -> Void = { _ in }
    /// Other made-up data than that of the mood.
    var sample: @MainActor (Sample.Mood) -> any Backend = { Sample($0) }
    /// What the user does in the open window.
    var act: @MainActor (AppStore, NSWindow) async -> Void = { _, _ in }
    /// Changes the made-up data for this picture.
    var setUp: @MainActor (Sample) -> Void = { _ in }

    @MainActor static let all: [Scene] = panels + pages + overview + servers + repository + health + backups + leftovers + obstacles

    @MainActor private static let pages: [Scene] = [
        Scene(name: "window-overview", surface: .window(.overview), mood: .fine),
        Scene(name: "window-overview-attention", surface: .window(.overview), mood: .attention),
        Scene(name: "window-overview-stopped", surface: .window(.overview), mood: .stopped),
        Scene(name: "window-overview-unusual", surface: .window(.overview), mood: .unusual),
        Scene(name: "window-overview-first-start", surface: .window(.overview), mood: .empty) { await $0.loadImports().value },
        Scene(name: "window-overview-many", surface: .window(.overview), mood: .many),
        Scene(name: "window-overview-old-data", surface: .window(.overview), mood: .oldData),
        Scene(name: "window-overview-damaged", surface: .window(.overview), mood: .damagedSettings),
        Scene(name: "window-servers", surface: .window(.servers("linear")), mood: .attention),
        Scene(name: "window-servers-none-selected", surface: .window(.servers()), mood: .fine),
        Scene(name: "window-servers-many", surface: .window(.servers("google-analytics-reporting")), mood: .many),
        Scene(name: "window-servers-last", surface: .window(.servers("zapier")), mood: .many),
        Scene(name: "window-servers-paused", surface: .window(.servers("sentry")), mood: .attention),
        Scene(name: "window-servers-error", surface: .window(.servers("figma")), mood: .fine, sample: { _ in TroubledSample() }),
        Scene(name: "window-servers-key-missing", surface: .window(.servers("github")), mood: .fine, sample: { _ in TroubledSample() }),
        Scene(name: "window-servers-tested", surface: .window(.servers("sentry")), mood: .fine, prepare: { store in
            await store.testConnection(of: "sentry", in: "web-app", includingPause: true).value
            await store.testConnection(of: "sentry", in: "api-server", includingPause: false).value
        }, sample: { _ in TroubledSample() }),
        Scene(name: "window-servers-one-repository", surface: .window(.servers("notion")), mood: .fine, sample: { _ in
            let sample = TroubledSample()
            sample.onlyRepo = "web-app"
            return sample
        }),
        Scene(name: "window-servers-own-sign-in", surface: .window(.servers("slack")), mood: .many),
        Scene(name: "window-servers-local", surface: .window(.servers("postgres-local")), mood: .fine),
        Scene(name: "window-servers-stopped", surface: .window(.servers("github")), mood: .stopped),
        Scene(name: "window-servers-empty", surface: .window(.servers()), mood: .empty),
        Scene(name: "window-servers-unreadable", surface: .window(.servers("linear")), mood: .fine, sample: { _ in Unreadable() }),
        Scene(name: "window-servers-damaged", surface: .window(.servers("linear")), mood: .fine, sample: { _ in damaged() }),
        Scene(name: "window-servers-notice", surface: .window(.servers("notion")), mood: .fine) { await $0.setPaused(true, server: "notion").value },
        Scene(name: "window-servers-without-details", surface: .window(.servers("linear")), mood: .attention) { $0.preferences.showsInspector = false },
        Scene(name: "form-key", surface: .form(AnyView(EnterKeySheet(server: "github"))), mood: .fine),
        Scene(name: "form-add-server", surface: .form(AnyView(AddServerSheet())), mood: .fine),
        Scene(name: "window-activity", surface: .window(.activity()), mood: .attention),
        Scene(name: "window-activity-linear", surface: .window(.activity("linear")), mood: .attention),
        Scene(name: "window-activity-selected", surface: .window(.activity()), mood: .fine, sample: { _ in TroubledSample() }, act: { store, window in
            window.table?.selectRowIndexes([1], byExtendingSelection: false)
            try? await Task.sleep(for: .seconds(0.3))
            await store.loadActivity().value
            try? await Task.sleep(for: .seconds(0.3))
        }),
        Scene(name: "window-activity-scrolled", surface: .window(.activity()), mood: .fine, sample: { _ in TroubledSample() }, act: { store, window in
            window.table?.scrollRowToVisible(34)
            try? await Task.sleep(for: .seconds(0.3))
            await store.loadActivity().value
            try? await Task.sleep(for: .seconds(0.3))
        }),
        Scene(name: "window-activity-empty", surface: .window(.activity()), mood: .empty),
        Scene(name: "window-activity-damaged", surface: .window(.activity()), mood: .fine, sample: { _ in damaged() }),
        Scene(name: "window-repository", surface: .window(.repos("web-app")), mood: .fine),
        Scene(name: "window-repository-attention", surface: .window(.repos("web-app")), mood: .attention),
        Scene(name: "window-connect-first-start", surface: .window(.connect), mood: .empty) { await $0.loadImports().value },
        .connect("review", "admin-panel"),
        .connect("several", ""),
        .connect("new", "api-gateway"),
        .connect("tracked", "marketing-site"),
        .connect("no-agent", "marketing-site") { store in
            await choose(in: store) { ($0.agents, $0.usesOwnClaudeSettings) = (["claude"], false) }
        },
        .connect("one-found", "clients"),
        .connect("only-reading", "clients/storefront") { await choose(in: $0) { $0.readOnly = true } },
        .connect("b3", "design-tokens"),
        .connect("not-git", "meeting-notes"),
        .connect("bare", "api-gateway.git"),
        .connect("moved", "web-app-fix"),
        .connect("failed", "old-prototype"),
        .connect("refused", "search-service"),
        .connect("in-the-way", "image-resizer"),
        .connect("left-out", "image-resizer") { await choose(in: $0) { $0.setAgent("codex", on: false) } },
        .connect("rule", "status-page"),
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
        .connect("repair", "docs-site", setUp: changeFile),
        // Git took a config file with a server of the user.
        .connect("lost-server", "mobile-app"),
        // The user connects it again in the open window. The sidebar must not keep its signs.
        .connect("repaired", "docs-site", act: { store, _ in await connectFirst(in: store) }, setUp: changeFile),
        .connect("read-only", "design-tokens", then: connectFirst),
        Scene(name: "window-connect-loading", surface: .window(.connect), mood: .fine, setUp: { $0.importsHang = true }),
        .connect("question", "admin-panel", then: removeCopies),
        Scene(name: "window-connect-many", surface: .window(.connect), mood: .many) { await $0.loadImports().value },
        Scene(name: "window-connect-long-name", surface: .window(.connect), mood: .many, prepare: {
            await $0.scan(folder: dev("customer-support-dashboard-next")).value
            await $0.loadImports().value
        }, setUp: { $0.leftFiles = [] }),
        // The page reads the settings again when it opens.
        Scene(name: "window-connect-old-list", surface: .window(.connect), mood: .fine, prepare: { await $0.loadImports().value },
              setUp: { $0.importsFailLater = true }),
        Scene(name: "window-connect-old-data", surface: .window(.connect), mood: .oldData),
        Scene(name: "window-connect-damaged", surface: .window(.connect), mood: .damagedSettings),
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
        Scene(name: "window-health-fine", surface: .window(.health), mood: .fine) { await $0.loadHealth().value },
        Scene(name: "window-health-stopped", surface: .window(.health), mood: .stopped) { await $0.loadHealth().value },
        Scene(name: "window-health-unusual", surface: .window(.health), mood: .unusual) { await $0.loadHealth().value },
        Scene(name: "window-health-many", surface: .window(.health), mood: .many) { await $0.loadHealth().value },
        Scene(name: "window-health-damaged", surface: .window(.health), mood: .damagedSettings) { await $0.loadHealth().value },
        Scene(name: "window-health-old-data", surface: .window(.health), mood: .oldData) { await $0.loadHealth().value },
        Scene(name: "window-backups", surface: .window(.backups("backup-1")), mood: .fine) { await $0.loadBackups().value },
        Scene(name: "window-backups-failed", surface: .window(.backups("backup-6")), mood: .fine) { await $0.loadBackups().value },
        Scene(name: "window-backups-empty", surface: .window(.backups()), mood: .empty) { await $0.loadBackups().value },
        Scene(name: "settings", surface: .settings, mood: .fine) { await $0.loadVersions().value },
        Scene(name: "settings-stopped", surface: .settings, mood: .stopped, prepare: { await $0.loadVersions().value },
              setUp: { $0.link = link(installed: false) }),
        Scene(name: "settings-other-copy", surface: .settings, mood: .empty, prepare: { await $0.loadVersions().value },
              setUp: { $0.link = link(installed: false, otherCopy: "/opt/homebrew/bin/mcpscope") }),
        Scene(name: "settings-old-data", surface: .settings, mood: .oldData) { await $0.loadVersions().value },
        Scene(name: "settings-outdated", surface: .settings, mood: .trouble([Trouble(kind: .outdated, name: "")])) { await $0.loadVersions().value },
        Scene(name: "settings-unreadable", surface: .settings, mood: .lost) {
            await $0.loadVersions().value
            await $0.refresh().value
        },
        // Clearing the cache fails, because the sample has no such command.
        Scene(name: "settings-in-the-way", surface: .settings, mood: .fine, prepare: { store in
            await store.loadVersions().value
            await store.clearCache().value
        }, setUp: { $0.link = link(installed: false, conflict: true) }),
    ]

    /// The Connect page after the user has chosen this folder below ~/dev.
    @MainActor
    private static func connect(_ name: String, _ folder: String, then next: @escaping @MainActor (AppStore) async -> Void = { _ in },
                                act: @escaping @MainActor (AppStore, NSWindow) async -> Void = { _, _ in },
                                setUp: @escaping @MainActor (Sample) -> Void = { _ in }) -> Scene {
        Scene(name: "window-connect-\(name)", surface: .window(.connect), mood: .fine, prepare: { store in
            await store.loadImports().value
            await store.scan(folder: dev(folder)).value
            await next(store)
        }, act: act, setUp: setUp)
    }

    /// Somebody has changed the file of Claude Code in docs-site.
    @MainActor
    private static func changeFile(in sample: Sample) { sample.leftFiles = [.changed(repo: "docs-site", agent: "claude", server: "notion")] }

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

    @MainActor private static func damaged() -> TroubledSample {
        let sample = TroubledSample()
        sample.hasDamagedSettings = true
        return sample
    }
}

/// No command works, so there is no state at all.
private final class Unreadable: PartialBackend {}

private extension NSWindow {
    /// The table of the page, which has more columns than the sidebar.
    var table: NSTableView? {
        func tables(_ view: NSView) -> [NSTableView] { (view as? NSTableView).map { [$0] } ?? view.subviews.flatMap(tables) }
        return (contentView?.superview ?? contentView).flatMap { tables($0).first { $0.tableColumns.count > 1 } }
    }
}
