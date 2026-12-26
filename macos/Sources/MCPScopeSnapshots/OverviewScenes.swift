import AppKit
import MCPScopeCore
import MCPScopeUI

/// More states of the pages Overview, Health and Backups.
@MainActor
extension Scene {
    static let overview: [Scene] = [
        page("overview-requests", .overview, { ChangedSample { $0.requests = unusualRequests } }),
        page("overview-refused-key", .overview, { ChangedSample {
            $0.editStatus = { $0["attention"] = [
                ["code": "server_error", "severity": "warning", "title": "github does not accept the saved API key", "server": "github",
                 "detail": "Agents in api-server, docs-site and mobile-app cannot use it until you save a new value for Authorization.",
                 "action": "set_header", "command": "mcpscope vault set-header github Authorization --value-stdin"],
            ] }
        } }),
        page("overview-long-errors", .overview, { ChangedSample { $0.editStatus = longErrors } }),
        page("overview-one-repository", .overview, { ChangedSample {
            $0.editStatus = { status in status["repos"] = (status["repos"] as? [ChangedSample.Row] ?? []).filter { $0["slug"] as? String == "web-app" } }
        } }),
        page("overview-old-state", .overview, { ChangedSample { $0.readableTimes = 1 } }) { store in
            await store.loadConfigFiles().value
            await store.loadBackups().value
            await store.refresh().value
        },
    ]

    static let health: [Scene] = [
        // The slow checks have not ended yet.
        page("health-checking", .health, { ChangedSample(.stopped) { $0.endless = [.doctor] } }),
        page("health-starting", .health, { ChangedSample(.stopped) { $0.endless = [.restart] } }) { store in
            await loadChecks(store)
            store.restartService()
        },
        page("health-restarting", .health, { ChangedSample(.attention) { $0.endless = [.restart] } }) { store in
            await loadChecks(store)
            store.restartService()
        },
        page("health-rewriting", .health, { ChangedSample(.attention) { $0.endless = [.rewrite] } }) { store in
            await loadChecks(store)
            store.rewriteConfigFiles()
        },
        page("health-rewritten", .health, { ChangedSample(.attention) { $0.editFile = changedByHand } }) { store in
            await loadChecks(store)
            await store.rewriteConfigFiles().value
        },
        page("health-told", .health, { ChangedSample {
            $0.editCheck = { check in
                guard check["name"] as? String == "broker.server.linear" else { return }
                check.merge(["status": "warn", "detail": "not registered in mcpscope daemon", "message": "The service does not know linear yet.",
                             "remediation": "Tell it with: mcpscope broker sync"]) { $1 }
            }
        } }) { store in
            await loadChecks(store)
            await store.tellServiceAboutServers().value
        },
        page("health-stopped-changes", .health, { ChangedSample {
            $0.moreChecks = ["web-app", "api-server"].map { repo in
                ["name": "change.stopped", "status": "warn", "detail": "a change was stopped in the middle",
                 "message": "The last change of ~/dev/\(repo) was stopped in the middle, so only a part of it is done.",
                 "remediation": "Take it back with: mcpscope restore 20260102-030405-\(repo)"]
            }
        } }) { await loadChecks($0) },
        // Git took a config file with servers of the user, and a backup has them.
        page("health-lost-servers", .health, { ChangedSample {
            let message = "~/dev/web-app: these servers of yours are gone, because Git or somebody else replaced or deleted the file: figma-local and "
                + "wiki in ~/dev/web-app/.mcp.json."
            let remedy = "A backup has a copy: `mcpscope restore lost` puts it back, or says where it is."
            $0.moreChecks = [["name": "render.lost", "status": "warn", "detail": "", "message": message, "remediation": remedy]]
            $0.editAudit = { audit in
                guard audit["slug"] as? String == "web-app" else { return }
                audit["conflicts"] = [["severity": "warning", "code": "lost_servers", "vendor": "", "message": message, "remediation": remedy]]
            }
        } }) { await loadChecks($0) },
    ]

    static let backups: [Scene] = [
        page("backups-removed-server", .backups("removed"), changes),
        page("backups-start-over", .backups("start-over"), changes),
        page("backups-changed-agents", .backups("agents"), changes),
        page("backups-unknown-change", .backups("unknown"), changes),
        page("backups-failed-connect", .backups("failed"), changes),
        page("backups-lost-servers", .backups("lost"), changes),
        page("backups-copied-in-advance", .backups("copied"), changes),
        page("backups-delete-last-copy", .backups("lost"), changes) { store in
            await store.loadBackups().value
            if let backup = store.backups.value?.first(where: { $0.id == "lost" }) { store.askToDelete([backup]) }
        },
        page("backups-lost-servers-question", .backups("lost"), changes) { store in
            await store.loadBackups().value
            if let backup = store.backups.value?.first(where: { $0.id == "lost" }) { store.askToRestore(backup) }
        },
        // The longest question of the app.
        page("backups-question", .backups("backup-1"), { ChangedSample() }) { store in
            await store.loadBackups().value
            if let backup = store.backups.value?.first { store.askToRestore(backup) }
        },
        page("backups-failed-before", .backups("failed-before"), changes),
        page("backups-restored", .backups("backup-1"), { ChangedSample() }) { store in
            await store.loadBackups().value
            guard let backup = store.backups.value?.first else { return }
            store.askToRestore(backup)
            if let question = store.confirmation { store.accept(question) }
            for _ in 0 ..< 100 where store.notices.isEmpty { try? await Task.sleep(for: .milliseconds(20)) }
        },
        // Lists that MCPScope could not read.
        page("backups-unreadable", .backups(), { ChangedSample { $0.broken = [.backups: "open ~/.mcpscope/backups: permission denied"] } }),
        page("activity-unreadable", .activity(), { ChangedSample { $0.broken = [.activity: "the service sent nothing for 10s: context deadline exceeded"] } }),
        page("backups-several", .backups(), changes, act: { _, window in
            window.longestTable?.selectRowIndexes([2, 3, 4], byExtendingSelection: false)
            try? await Task.sleep(for: .seconds(0.3))
        }),
    ]

    private static func page(_ name: String, _ route: Route, _ sample: @escaping @MainActor () -> ChangedSample,
                             prepare: @escaping @MainActor (AppStore) async -> Void = { _ in },
                             act: @escaping @MainActor (AppStore, NSWindow) async -> Void = { _, _ in }) -> Scene {
        Scene(name: "window-" + name, surface: .window(route), mood: .fine, prepare: prepare, sample: { _ in sample() }, act: act)
    }

    private static func loadChecks(_ store: AppStore) async {
        await store.loadHealth().value
        await store.loadAudit().value
        await store.loadConfigFiles().value
    }
}

// MARK: - Data

@MainActor
extension Scene {
    private static let longError = "the server closed the connection before it had sent the whole answer, and the retry with a new session ended with "
        + "the same result, so MCPScope gave up; the last status was 502 Bad Gateway from the edge of the provider with the request identifier "
        + "7f3a9c21-5d44-4e0b-9a63-0c1f5b2d8e77"

    private static func longErrors(_ status: inout ChangedSample.Row) {
        status["attention"] = [("figma", "docs-site, mobile-app and web-app"), ("sentry", "api-server, mobile-app and web-app")].map { server, repos in
            ["code": "server_error", "severity": "warning", "title": "The last request to \(server) failed", "server": server,
             "detail": "It answered: \(longError), so agents in \(repos) may not be able to use it.", "command": "mcpscope verify web-app \(server)"]
        }
    }

    /// What can end otherwise than with a simple answer, and names that need much room.
    private static var unusualRequests: [ChangedSample.Row] {
        func request(_ secondsAgo: Double, _ server: String, _ repo: String, _ tool: String?, _ milliseconds: Int, status: Int = 200,
                     _ more: ChangedSample.Row = [:]) -> ChangedSample.Row {
            var row: ChangedSample.Row = ["timestamp": ChangedSample.time(secondsAgo), "server": server, "repo": repo, "status_code": status,
                                          "method": tool == nil ? "tools/list" : "tools/call", "latency_ms": milliseconds]
            row["tool"] = tool
            return row.merging(more) { $1 }
        }
        return [
            request(5, "google-analytics-reporting", "customer-support-dashboard-next", "run_realtime_report_with_dimensions_and_metrics", 93_000,
                    status: 502, ["error": longError]),
            request(9, "linear", "web-app", nil, 0, ["blocked": "off", "error": "MCPScope: linear is live in web-app, through the gateway. Use the "
                    + "tool mcpscope_call_tool of the server mcpscope."]),
            request(12, "gateway:web-app", "web-app", "linear/list_issues", 320, ["method": "gateway/mcpscope_call_tool"]),
            request(40, "github", "web-app", nil, 0, ["blocked": "off", "error": "MCPScope: github is off in web-app. Turn it on in the MCPScope app."]),
            request(75, "playwright", "mobile-app", "browser_navigate", 640, ["error": "the command ended at once (exit status 1)",
                                                                              "reason": "The command of playwright ended at once (exit status 1)"]),
            request(90, "linear", "api-server", "list_issues", 0, status: 401, ["blocked": "signed_out", "error": "MCPScope: linear requires sign-in."]),
            request(130, "github", "api-server", "list_pull_requests", 0, status: 401, ["blocked": "key_missing", "error": "MCPScope: github has no key."]),
            // An older service has no field for a request that it has refused.
            request(300, "linear", "web-app", nil, 0, ["error": "MCPScope: server \"linear\" is currently disabled. Re-enable it in MCPScope."]),
            request(420, "github", "docs-site", "get_file_contents", 210, status: 502, ["error": "upstream github rejected vaulted header (HTTP 401)"]),
            request(200_000, "notion", "web-app", "notion-search", 1, ["cache_status": "HIT"]),
        ]
    }

    private static func changedByHand(_ file: inout ChangedSample.Row) {
        guard file["repo"] as? String == "docs-site", file["vendor"] as? String == "codex" else { return }
        file.merge(["status": "refused_drift", "detail": "somebody changed the entry github after MCPScope wrote it",
                    "repair": "mcpscope adopt ~/dev/docs-site --takeover-foreign"]) { $1 }
    }

    /// One backup of each change that `Sample` does not have.
    private static func changes() -> ChangedSample {
        let home = NSHomeDirectory()
        func item(_ kind: String, _ path: String, vendor: String = "") -> ChangedSample.Row {
            ["kind": kind, "vendor": vendor, "entry_type": "file", "original_path": "\(home)/\(path)"]
        }
        let settings = item("manifest", ".mcpscope/manifest.json")
        func files(of repo: String) -> [ChangedSample.Row] {
            [item("repo_stub", "dev/\(repo)/.mcp.json", vendor: "claude"), item("repo_stub", "dev/\(repo)/.codex/config.toml", vendor: "codex")]
        }
        func backup(_ id: String, _ kind: String, _ secondsAgo: Double, repo: String = "", items: [ChangedSample.Row], finished: Bool = true,
                    _ more: ChangedSample.Row = [:]) -> ChangedSample.Row {
            var row: ChangedSample.Row = ["id": id, "kind": kind, "created_at": ChangedSample.time(secondsAgo), "repo_slug": repo, "items": items,
                                          "repo_path": repo.isEmpty || repo == "start-over" ? "" : "\(home)/dev/\(repo)", "size_bytes": 14_200]
            if finished { row["completed_at"] = ChangedSample.time(secondsAgo - 1) }
            return row.merging(more) { $1 }
        }
        let key = item("vault", ".mcpscope/vault/tokens.enc"), record = item("receipt", ".mcpscope/state/receipts/mobile-app.json")
        let names: ChangedSample.Row = ["removed_entries": [["name": "figma"], ["name": "notion"]]]
        let lost = item("lost_servers", "dev/web-app/.mcp.json", vendor: "claude").merging(names) { $1 }
        return ChangedSample {
            $0.moreBackups = [
                backup("failed", "connect", 60, repo: "mobile-app", items: [settings, record] + files(of: "mobile-app"), finished: false),
                backup("removed", "remove", 100, items: [settings, key] + files(of: "web-app") + files(of: "api-server"),
                       ["server": "sentry", "signed_out": true]),
                backup("start-over", "start_over", 300, repo: "start-over", items: [settings]),
                backup("restored-server", "restore", 500, items: [settings, key] + files(of: "web-app"), ["server": "figma"]),
                backup("agents", "agents", 700, repo: "api-server", items: [settings] + files(of: "api-server")),
                backup("lost", "lost", 800, repo: "web-app", items: [lost],
                       ["only_copy_of": ["the server figma in ~/dev/web-app/.mcp.json", "the server notion in ~/dev/web-app/.mcp.json"]]),
                backup("copied", "lost", 850, repo: "web-app", items: [lost],
                       ["ahead": true, "can_restore": false, "why_not": "MCPScope made this copy in advance. Your servers are still in their files."]),
                backup("unknown", "rename", 900, repo: "web-app", items: [settings] + files(of: "web-app")),
                backup("failed-before", "connect", 3_000, repo: "web-app", items: [settings, record] + files(of: "web-app"), finished: false,
                       ["can_restore": false, "later": "backup-1"]),
            ]
        }
    }
}

extension NSWindow {
    /// The list of the page. The sidebar has fewer rows.
    fileprivate var longestTable: NSTableView? {
        func tables(_ view: NSView) -> [NSTableView] { (view as? NSTableView).map { [$0] } ?? view.subviews.flatMap(tables) }
        return (contentView?.superview ?? contentView).flatMap { tables($0).max { $0.numberOfRows < $1.numberOfRows } }
    }
}
