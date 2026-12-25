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

    @MainActor static let all: [Scene] = [
        Scene(name: "panel-ok", surface: .panel, mood: .fine),
        Scene(name: "panel-attention", surface: .panel, mood: .attention),
        Scene(name: "panel-stopped", surface: .panel, mood: .stopped),
        Scene(name: "panel-first-start", surface: .panel, mood: .empty),
        Scene(name: "panel-many", surface: .panel, mood: .many),

        Scene(name: "window-overview", surface: .window(.overview), mood: .fine),
        Scene(name: "window-overview-attention", surface: .window(.overview), mood: .attention),
        Scene(name: "window-overview-stopped", surface: .window(.overview), mood: .stopped),
        Scene(name: "window-overview-unusual", surface: .window(.overview), mood: .unusual),
        Scene(name: "window-overview-first-start", surface: .window(.overview), mood: .empty) { await $0.loadImports().value },
        Scene(name: "window-overview-many", surface: .window(.overview), mood: .many),
        Scene(name: "window-servers", surface: .window(.servers("linear")), mood: .attention),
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
        Scene(name: "window-connect-review", surface: .window(.connect), mood: .fine) {
            await $0.scan(folder: URL(fileURLWithPath: NSHomeDirectory() + "/dev")).value
        },
        Scene(name: "window-health", surface: .window(.health), mood: .attention) { await $0.loadHealth().value },
        Scene(name: "window-health-fine", surface: .window(.health), mood: .fine) { await $0.loadHealth().value },
        Scene(name: "window-health-stopped", surface: .window(.health), mood: .stopped) { await $0.loadHealth().value },
        Scene(name: "window-health-unusual", surface: .window(.health), mood: .unusual) { await $0.loadHealth().value },
        Scene(name: "window-health-many", surface: .window(.health), mood: .many) { await $0.loadHealth().value },
        Scene(name: "window-health-damaged", surface: .window(.health), mood: .damagedSettings) { await $0.loadHealth().value },
        Scene(name: "window-backups", surface: .window(.backups("backup-1")), mood: .fine) { await $0.loadBackups().value },
        Scene(name: "window-backups-failed", surface: .window(.backups("backup-6")), mood: .fine) { await $0.loadBackups().value },
        Scene(name: "window-backups-empty", surface: .window(.backups()), mood: .empty) { await $0.loadBackups().value },
        Scene(name: "settings", surface: .settings, mood: .fine) { await $0.loadVersions().value },
    ] + overview + servers + repository + health + backups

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
