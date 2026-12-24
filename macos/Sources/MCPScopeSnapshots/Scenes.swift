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
        Scene(name: "window-servers", surface: .window(.servers("linear")), mood: .attention),
        Scene(name: "window-servers-many", surface: .window(.servers("google-analytics-reporting")), mood: .many),
        Scene(name: "window-activity", surface: .window(.activity()), mood: .attention),
        Scene(name: "window-repository", surface: .window(.repos("web-app")), mood: .fine),
        Scene(name: "window-repository-attention", surface: .window(.repos("web-app")), mood: .attention),
        Scene(name: "window-connect-first-start", surface: .window(.connect), mood: .empty) { await $0.loadImports().value },
        Scene(name: "window-connect-review", surface: .window(.connect), mood: .fine) {
            await $0.scan(folder: URL(fileURLWithPath: NSHomeDirectory() + "/dev")).value
        },
        Scene(name: "window-health", surface: .window(.health), mood: .attention) { await $0.loadHealth().value },
        Scene(name: "window-backups", surface: .window(.backups("backup-1")), mood: .fine) { await $0.loadBackups().value },
        Scene(name: "settings", surface: .settings, mood: .fine) { await $0.loadVersions().value },
    ] + repository
}
