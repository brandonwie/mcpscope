import MCPScopeCore
import MCPScopeUI
import SwiftUI

@MainActor
extension Scene {
    /// More states of the page of a repository, and the sidebar with many of them.
    static let repository: [Scene] = [
        Scene(name: "window-repository-stopped", surface: .window(.repos("web-app")), mood: .stopped),
        Scene(name: "window-repository-none", surface: .window(.repos()), mood: .empty),
        Scene(name: "window-repository-no-servers", surface: .window(.repos("playground")), mood: .many),
        Scene(name: "window-repository-many", surface: .window(.repos("customer-support-dashboard-next")), mood: .many),
        page("sidebar", of: "service-33", { RepositorySample(.attention) { json in
            let all = json["repos"] as? [RepositorySample.Row] ?? []
            json["repos"] = all + (1...36).map { number in
                all[3].merging(["slug": "service-\(number)", "abs_path": "/tmp/service-\(number)"]) { $1 }
            }
        } }),

        // Changes.
        page("changed", { RepositorySample() }) { await $0.setServer("figma", in: "web-app", on: true).value },
        page("turned-off", { RepositorySample() }) { await $0.setServer("playwright", in: "web-app", on: false).value },
        page("one-agent", { RepositorySample { RepositorySample.change("web-app", in: &$0, ["vendors": ["codex"]]) } }),

        page("independent", of: "web-app-hotfix", { RepositorySample { json in
            var repos = json["repos"] as? [RepositorySample.Row] ?? []
            guard let web = repos.first(where: { $0["slug"] as? String == "web-app" }) else { return }
            let root = NSHomeDirectory() + "/dev/web-app"
            repos.append(web.merging([
                "slug": "web-app-hotfix", "abs_path": root + "-hotfix", "path": "$HOME/dev/web-app-hotfix",
                "vendors": ["codex"], "worktree_of": "web-app",
                "worktrees": [["path": root, "branch": "main", "scope": "web-app"]],
            ]) { $1 })
            json["repos"] = repos
            RepositorySample.change("web-app", in: &json, ["worktrees": [
                ["path": root + "-hotfix", "branch": "fix/login", "scope": "web-app-hotfix"]
            ]])
        } }),

        // What does not work, or works in another way.
        page("read-only", of: "docs-site", unusual),
        page("missing", of: "mobile-app", unusual),
        page("paused", { RepositorySample(.attention) { RepositorySample.keep(["sentry"], of: "web-app", in: &$0) } }),
        page("own-sign-in", of: "customer-support-dashboard-next", { RepositorySample(.many) {
            RepositorySample.keep(["slack"], of: "customer-support-dashboard-next", in: &$0)
        } }),
        page("missing-files", missingFiles),
        page("missing-files-refused", missingFiles) { await $0.rewriteConfigFiles(of: "web-app").value },
        page("unreadable", { damaged(after: 0) }),
        page("unreadable-later", { damaged(after: 1) }) { await $0.refresh().value },

        // Connection tests.
        page("tested", unusual) { await $0.testConnections(in: "web-app").value },
        page("one-tested", { RepositorySample() }) { await $0.testConnection(of: "figma", in: "web-app").value },
        page("failed", withoutFile) { await $0.testConnections(in: "web-app").value },
        page("refused", withoutFile) { store in
            await store.testConnections(in: "web-app").value
            await store.rewriteConfigFiles(of: "web-app").value
            await store.testConnections(in: "web-app").value
        },
        page("elsewhere", elsewhere) { await $0.testConnections(in: "web-app").value },
    ]

    private static func page(_ name: String, of slug: String = "web-app", _ sample: @escaping @MainActor () -> RepositorySample,
                             prepare: @escaping @MainActor (AppStore) async -> Void = { _ in }) -> Scene {
        Scene(name: "window-repository-" + name, surface: .window(.repos(slug)), mood: .fine, prepare: prepare, sample: { _ in sample() })
    }

    /// `docs-site` is read only, the folder of `mobile-app` is gone, and `sentry` does not answer.
    private static func unusual() -> RepositorySample {
        let sample = RepositorySample { json in
            RepositorySample.change("docs-site", in: &json, ["track_only": true, "vendors": [String]()])
            RepositorySample.change("mobile-app", in: &json, ["path_exists": false])
            json["attention"] = [
                ["code": "server_error", "severity": "warning", "title": "The last request to sentry failed", "server": "sentry",
                 "detail": "It answered with HTTP 502, so agents in api-server and web-app may not be able to use it.", "command": "mcpscope verify api-server sentry"],
                ["code": "repo_missing", "severity": "warning", "title": "The folder of mobile-app is missing", "repo": "mobile-app",
                 "detail": "~/dev/mobile-app was moved or deleted, so MCPScope cannot update it.", "action": "remove_repo",
                 "command": "mcpscope remove-repo mobile-app"],
            ]
        }
        sample.reports = [
            "figma": ["failures": ["claude", "codex"].map { "\($0) config check failed: missing or stale Authorization Bearer header" }],
            "sentry": ["failures": ["loopback MCP probe failed: MCPScope: sentry has a problem of its own (HTTP 502). Try again later"]],
        ]
        return sample
    }

    /// The service has found a file that somebody else has changed. MCPScope can still write another one.
    private static func missingFiles() -> RepositorySample {
        let sample = RepositorySample { $0["attention"] = [unwritten] }
        (sample.refusedFiles, sample.oldFiles) = (["claude"], ["codex"])
        return sample
    }

    private static func damaged(after times: Int) -> RepositorySample {
        let sample = RepositorySample()
        sample.readableTimes = times
        return sample
    }

    /// Somebody has changed the file of Claude Code, so each test fails for the same reason.
    private static func withoutFile() -> RepositorySample {
        let sample = RepositorySample()
        sample.refusedFiles = ["claude"]
        for server in ["figma", "linear", "notion", "sentry"] { sample.reports[server] = ["failures": ["claude config check failed: missing server"]] }
        return sample
    }

    /// The config files lead to other places, and Codex has never opened the folder or its two worktrees.
    /// The tests find that too, but the row with the button has said it already.
    private static func elsewhere() -> RepositorySample {
        let sample = RepositorySample { $0["attention"] = [RepositorySample.ignoredByCodex("web-app")] }
        let trust = ["", "-checkout", "-hotfix"].map { "Codex does not trust web-app\($0)" }
        let conflicts = trust.map { RepositorySample.conflict("codex_missing_trust_row", "codex", $0) }
        for server in ["notion", "sentry"] { sample.reports[server] = ["warnings": trust, "conflicts": conflicts] }
        sample.reports["figma"] = [
            "failures": ["global"], "warnings": trust,
            "conflicts": conflicts + [RepositorySample.conflict("global_direct_shadows_or_duplicates", "codex", "global")],
        ]
        sample.reports["linear"] = [
            "failures": ["codex config check failed: points to another repository", "other"], "warnings": trust + ["own"],
            "conflicts": conflicts + [RepositorySample.conflict("wrong_broker_endpoint", "codex", "other"),
                                      RepositorySample.conflict("claude_project_entry_shadows", "claude", "own")],
        ]
        return sample
    }
}
