import MCPScopeUI

@MainActor
extension Scene {
    /// The panel in the menu bar in every state.
    static let panels: [Scene] = [
        Scene(name: "panel-ok", surface: .panel, mood: .fine) { open("web-app", $0) },
        Scene(name: "panel-attention", surface: .panel, mood: .attention) { open("web-app", $0) },
        // The closed web-app names five servers, and two of them have a symbol.
        Scene(name: "panel-attention-closed", surface: .panel, mood: .attention) { open("docs-site", $0) },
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
        Scene(name: "panel-many-undo", surface: .panel, mood: .many) {
            open("web-app", $0)
            await $0.setServer("github", in: "web-app", on: true).value
        },
        Scene(name: "panel-lost", surface: .panel, mood: .lost) {
            open("web-app", $0)
            await $0.refresh().value
        },
        Scene(name: "panel-search-read-only", surface: .search("docs"), mood: .readOnly) { open("web-app", $0) },
        Scene(name: "panel-search-own-sign-in", surface: .search("slack"), mood: .many) { open("web-app", $0) },
        Scene(name: "panel-search-missing-folder", surface: .search("mobile"), mood: .missingFolder) { open("web-app", $0) },
        Scene(name: "panel-trouble-many", surface: .panel, mood: .trouble([
            Trouble(kind: .outdated, name: ""), Trouble(kind: .keyMissing), Trouble(kind: .keyRejected, name: "cloudflare-docs"),
            Trouble(kind: .notLoaded, name: "mongodb-atlas"), Trouble(kind: .notWorking, name: "aws-knowledge"),
            Trouble(kind: .missingFolder, name: longRepo),
        ])) { open("web-app", $0) },
    ] + Trouble.Kind.allCases.map { kind in
        // Each problem as the headline, with the longest names.
        let trouble = kind == .missingFolder ? Trouble(kind: kind, name: longRepo) : Trouble(kind: kind)
        return Scene(name: "panel-trouble-\(kind.rawValue)", surface: .panel, mood: .trouble([trouble])) { open(longRepo, $0) }
    }

    private static let longRepo = "customer-support-dashboard-next"

    /// The panel opens the repository that the user has opened last.
    private static func open(_ repo: String, _ store: AppStore) { store.preferences.lastOpenedRepo = repo }
}
