import Foundation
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
        Scene(name: "window-repository-tested", surface: .window(.repos("web-app")), mood: .unusual) {
            await $0.testConnections(in: "web-app").value
        },
        Scene(name: "window-repository-changed", surface: .window(.repos("web-app")), mood: .fine) {
            await $0.setServer("figma", in: "web-app", on: true).value
        },
        Scene(name: "window-repository-read-only", surface: .window(.repos("docs-site")), mood: .unusual),
        Scene(name: "window-repository-missing", surface: .window(.repos("mobile-app")), mood: .unusual),
        Scene(name: "window-repository-no-servers", surface: .window(.repos("playground")), mood: .many),
        Scene(name: "window-repository-many", surface: .window(.repos("customer-support-dashboard-next")), mood: .many),
        Scene(name: "window-repository-stopped", surface: .window(.repos("web-app")), mood: .stopped),
        Scene(name: "window-repository-none", surface: .window(.repos()), mood: .empty),
        Scene(name: "window-connect-first-start", surface: .window(.connect), mood: .empty) { await $0.loadImports().value },
        Scene(name: "window-connect-review", surface: .window(.connect), mood: .fine) {
            await $0.scan(folder: URL(fileURLWithPath: NSHomeDirectory() + "/dev")).value
        },
        Scene(name: "window-health", surface: .window(.health), mood: .attention) { await $0.loadHealth().value },
        Scene(name: "window-backups", surface: .window(.backups("backup-1")), mood: .fine) { await $0.loadBackups().value },
        Scene(name: "settings", surface: .settings, mood: .fine) { await $0.loadVersions().value },
    ]
}
