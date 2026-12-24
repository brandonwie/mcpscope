import MCPScopeUI

@MainActor
extension Scene {
    /// The panel in the menu bar in every state.
    static let panels: [Scene] = [
        Scene(name: "panel-ok", surface: .panel, mood: .fine) { open("web-app", $0) },
        Scene(name: "panel-attention", surface: .panel, mood: .attention) { open("web-app", $0) },
        Scene(name: "panel-signing-in", surface: .panel, mood: .attention) {
            open("web-app", $0)
            await $0.signIn(to: "linear").value
        },
        Scene(name: "panel-search", surface: .search("web git"), mood: .fine) { open("web-app", $0) },
        Scene(name: "panel-search-many", surface: .search("goo"), mood: .many) { open("web-app", $0) },
        Scene(name: "panel-undo", surface: .panel, mood: .fine) {
            open("web-app", $0)
            await $0.setServer("github", in: "web-app", on: true).value
        },
        Scene(name: "panel-error", surface: .panel, mood: .refusing) {
            open("web-app", $0)
            await $0.setServer("github", in: "web-app", on: true).value
        },
        Scene(name: "panel-read-only", surface: .panel, mood: .readOnly) { open("docs-site", $0) },
        Scene(name: "panel-missing-folder", surface: .panel, mood: .missingFolder) { open("web-app", $0) },
        Scene(name: "panel-outage", surface: .panel, mood: .outage) { open("customer-support-dashboard-next", $0) },
        Scene(name: "panel-stopped", surface: .panel, mood: .stopped) { open("web-app", $0) },
        Scene(name: "panel-old-data", surface: .panel, mood: .oldData) { open("web-app", $0) },
        Scene(name: "panel-damaged-settings", surface: .panel, mood: .damagedSettings),
        Scene(name: "panel-unreadable", surface: .panel, mood: .unreadable),
        Scene(name: "panel-first-start", surface: .panel, mood: .empty),
        Scene(name: "panel-many", surface: .panel, mood: .many) { open("web-app", $0) },
    ]

    /// The panel opens the repository that the user has opened last.
    private static func open(_ repo: String, _ store: AppStore) { store.preferences.lastOpenedRepo = repo }
}
