import Foundation
import SwiftUI
import MCPScopeCore
import MCPScopeUI

/// A server with a mixed set of saved choices, another with no stored choice,
/// and a local server. These use the same optional fields as status --json.
@MainActor
extension Scene {
    static let global: [Scene] = [
        Scene(name: "window-global", surface: .window(.global()), mood: .fine, sample: globalSample),
        Scene(name: "window-global-many", surface: .window(.global()), mood: .many, sample: globalSample),
        Scene(name: "window-global-empty", surface: .window(.global()), mood: .empty),
        Scene(name: "window-global-repository", surface: .window(.repos("web-app")), mood: .fine, sample: globalSample),
        Scene(name: "window-global-first", surface: .window(.overview), mood: .fine, sample: globalOnly),
        Scene(name: "panel-global-first", surface: .panel, mood: .fine, sample: globalOnly),
        Scene(name: "window-global-unavailable", surface: .window(.global("sentry")), mood: .fine, sample: unavailable),
        Scene(name: "window-global-details", surface: .window(.servers("notion")), mood: .fine, sample: globalOnly),
        Scene(name: "window-global-partial", surface: .window(.repos("web-app")), mood: .fine, sample: partial),
        Scene(name: "form-global-edit", surface: .form(AnyView(GlobalForm(name: "notion", enabled: true))), mood: .fine, sample: globalSample),
        Scene(name: "form-global-protected", surface: .form(AnyView(GlobalForm(name: "github", enabled: true))), mood: .fine, sample: globalSample),
        Scene(name: "form-global-on", surface: .form(AnyView(GlobalForm(name: "linear", enabled: true))), mood: .fine, sample: globalSample),
        Scene(name: "form-global-off", surface: .form(AnyView(GlobalForm(name: "notion", enabled: false))), mood: .fine, sample: globalSample),
        Scene(name: "form-global-conflict", surface: .form(AnyView(GlobalForm(name: "sentry", enabled: true))), mood: .fine, sample: globalSample),
        Scene(name: "panel-global", surface: .panel, mood: .fine, sample: globalSample),
    ]

    private static func globalOnly(_ mood: Sample.Mood) -> EditedSample {
        EditedSample(mood) { state in
            state.repos = []
            state.catalog = state.catalog.filter { $0["name"] as? String == "notion" }
            state.set("notion", ["global": true, "global_by": "notion", "global_agents": ["claude", "codex"],
                                 "used_by": [String](), "project_on": [String]()])
        }
    }

    private static func unavailable(_ mood: Sample.Mood) -> EditedSample {
        EditedSample(mood) { state in
            state.set("sentry", ["global_problem": "Each agent manages its own sign-in. Use the agent’s settings."])
            state.set("github", ["global_problem": "This server runs in a specific repository."])
        }
    }

    private static func partial(_ mood: Sample.Mood) -> EditedSample {
        EditedSample(mood) { state in
            state.set("notion", ["global": true, "global_agents": ["claude"], "partial_global_by": "notion",
                                 "saved_enabled": false, "enabled": false])
            state.set(repo: "web-app", ["vendors": ["claude", "codex"]])
        }
    }

    private static func globalSample(_ mood: Sample.Mood) -> EditedSample {
        EditedSample(mood) { state in
            let all = state.repos.compactMap { $0["slug"] as? String }
            let agents = ["claude", "codex", "agy", "opencode"]
            for item in state.catalog {
                guard let name = item["name"] as? String else { continue }
                let active = name == "notion" || name == "playwright"
                let saved = item["used_by"] as? [String] ?? []
                var fields: [String: Any] = [
                    "global": active, "global_agents": agents, "project_on": saved,
                ]
                if active {
                    fields["global_by"] = name
                    fields["used_by"] = all
                    fields["enabled"] = true
                    fields["exposure"] = "native"
                }
                if name == "slack" {
                    fields["global_problem"] = "Each agent signs in to this server itself. Manage it in the agent’s settings."
                }
                state.set(name, fields)
                if active {
                    state.repos = state.repos.map { repo in
                        var result = repo
                        var rows = repo["servers"] as? [[String: Any]] ?? []
                        if let i = rows.firstIndex(where: { $0["name"] as? String == name }) {
                            rows[i]["saved_enabled"] = saved.contains(repo["slug"] as? String ?? "")
                        } else {
                            rows.append(item.merging(fields) { $1 })
                        }
                        result["servers"] = rows
                        return result
                    }
                }
            }
        }
    }
}

private struct GlobalForm: View {
    @Environment(AppStore.self) var store
    let name: String
    let enabled: Bool

    var body: some View {
        if let row = store.server(name) {
            GlobalReviewSheet(server: row, enabled: enabled)
        } else {
            Text("Missing sample server")
        }
    }
}

extension EditedSample {
    func setGlobal(server: String, enabled: Bool, agents: [String], replace: Bool,
                   planSHA: String?, dryRun: Bool) async throws -> GlobalServerResult {
        guard dryRun else { throw SceneFailure("cannot apply a screenshot example") }
        let files = ["claude": "~/.claude.json", "codex": "~/.codex/config.toml",
                     "agy": "~/.gemini/config/mcp_config.json", "opencode": "~/.config/opencode/opencode.json"]
        let selected = enabled ? agents : ["claude", "codex", "agy", "opencode"]
        let changes = selected.map { id in
            ["agent": id, "path": files[id] ?? id, "action": enabled ? (replace && id == "codex" ? "replace" : "add") : "remove"]
        } + [["agent": "claude", "path": "~/dev/web-app/.mcp.json", "repo": "web-app", "action": enabled ? "remove" : "restore"]]
        let conflict: [String: Any] = ["agent": "codex", "path": "~/.codex/config.toml", "replace": true,
            "reason": "Codex already has an entry named \(server). Verify the server and account before replacing it."]
        let protected: [String: Any] = ["agent":"codex", "path":"~/.codex/config.toml",
            "reason": "Git tracks this file. Leave Codex out of Global to keep it unchanged."]
        let blocked = server == "github" ? [protected] : (server == "sentry" && !replace ? [conflict] : [])
        let result: [String: Any] = [
            "server": server, "enabled": enabled, "dry_run": true, "agents": selected, "files": changes,
            "project_on": ["web-app", "api-server"], "project_off": ["docs-site"], "project_unlisted": ["mobile-app"],
            "plan_sha256": "example", "review_sha256": "original",
            "blocked": selected.contains("codex") ? blocked : [],
            "notes": ["New agent sessions use the updated settings."]
        ]
        return try JSONDecoder().decode(GlobalServerResult.self, from: JSONSerialization.data(withJSONObject: result))
    }
}
