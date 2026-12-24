import Foundation
import MCPScopeCore

/// A made-up MCPScope for pictures. Every name in it is a public product or an example.
@MainActor
final class Sample: PartialBackend {
    enum Mood {
        case fine
        /// `linear` is signed out and `sentry` is paused.
        case attention
        /// The service does not run.
        case stopped
        /// No repository and no server yet.
        case empty
        /// 10 repositories and 25 servers, some with long names.
        case many
    }

    private let mood: Mood
    init(_ mood: Mood) { self.mood = mood }

    /// Repositories that a picture has connected.
    private var connected: [(slug: String, servers: [String])] = []
    private var readOnly: Set<String> = []
    /// The repositories whose servers are no longer in the global settings.
    private var withoutCopies: Set<String> = []
    /// The command line tool, when a picture is about it.
    var link: CLILinkStatus?
    var hasLegacyHome = false
    /// The settings of the agents never arrive.
    var importsHang = false
    /// They can be read once, and never again.
    var importsFailLater = false
    /// Each of them has an error.
    var importsAreBroken = false
    private var importsRead = 0

    // MARK: Servers

    private struct Server {
        let name: String
        var tools = 12
        var url: String?
        var command: [String] = []
        var isAllowed = false
        var tier = "broker"
    }

    private var servers: [Server] {
        let some = [
            Server(name: "figma", tools: 8, url: "https://mcp.figma.com/mcp"),
            Server(name: "github", tools: 41, url: "https://api.githubcopilot.com/mcp/", tier: "vaulted_header"),
            Server(name: "linear", tools: 23, url: "https://mcp.linear.app/mcp"),
            Server(name: "notion", tools: 14, url: "https://mcp.notion.com/mcp"),
            Server(name: "playwright", tools: 0, command: ["npx", "-y", "@playwright/mcp"], tier: "none"),
            Server(name: "postgres-local", tools: 0, command: ["pg-mcp", "--read-only"], isAllowed: true, tier: "none"),
            Server(name: "sentry", tools: 19, url: "https://mcp.sentry.dev/mcp"),
        ]
        guard mood == .many else { return mood == .empty ? [] : some }
        let more = ["airtable", "asana", "aws-knowledge", "cloudflare-docs", "confluence", "datadog", "google-analytics-reporting",
                    "grafana", "hubspot", "intercom", "jira", "mongodb-atlas", "pagerduty", "stripe", "supabase", "vercel", "zapier"]
        return (some + more.map { Server(name: $0, url: "https://mcp.\($0).example/mcp") }
            + [Server(name: "slack", url: "https://mcp.slack.com/mcp", tier: "vendor_managed")]).sorted { $0.name < $1.name }
    }

    /// The service does not start before the old data has moved.
    private var isRunning: Bool { mood != .stopped && !hasLegacyHome }

    private func facts(_ server: Server) -> [String: Any] {
        let isPaused = mood == .attention && server.name == "sentry"
        var row: [String: Any] = [
            "name": server.name, "auth_tier": server.tier, "killed": isPaused, "broker_alive": isRunning && !isPaused,
            "transport": server.url == nil ? "stdio" : "http",
        ]
        if server.url == nil {
            row["command"] = server.command.first
            row["args"] = Array(server.command.dropFirst())
            row["stdio_mode"] = "shim"
            row["allow_daemon_stdio"] = server.isAllowed
        } else if server.tier != "vendor_managed" {
            row["broker_id"] = server.name
            row["oauth_status"] = !isRunning ? "daemon_offline" : isPaused ? "disabled"
                : server.tier == "vaulted_header" ? "vaulted_header"
                : mood == .attention && server.name == "linear" ? "sign_in_required" : "authenticated"
        }
        return row
    }

    // MARK: Repositories

    /// The servers of each repository. A minus stands for a server that is off.
    private var repos: [(slug: String, servers: [String])] {
        let some = [
            ("api-server", ["github", "linear-", "postgres-local", "sentry"]),
            ("docs-site", ["figma", "github", "notion"]),
            ("mobile-app", ["figma", "github", "sentry"]),
            ("web-app", ["figma", "github-", "linear", "notion", "playwright", "sentry"]),
        ]
        switch mood {
        case .empty: return []
        case .many:
            return (some + [
                ("billing-service", ["datadog", "github", "pagerduty", "stripe"]),
                ("customer-support-dashboard-next", ["google-analytics-reporting", "hubspot", "intercom", "jira", "slack", "vercel"]),
                ("data-pipeline", ["airtable", "mongodb-atlas"]),
                ("design-system", ["figma"]),
                ("infrastructure", ["aws-knowledge", "cloudflare-docs", "datadog", "grafana", "pagerduty"]),
                ("playground", []),
            ]).sorted { $0.0 < $1.0 }
        default: return (some + connected).sorted { $0.0 < $1.0 }
        }
    }

    private let worktrees = [
        "admin-panel": [(folder: "admin-panel-login", branch: "feat/login")],
        "web-app": [(folder: "web-app-checkout", branch: "feat/checkout"), (folder: "web-app-hotfix", branch: "fix/login")],
    ]

    private func isOn(_ entry: String) -> Bool { !entry.hasSuffix("-") }
    private func name(_ entry: String) -> String { isOn(entry) ? entry : String(entry.dropLast()) }
    private func usedBy(_ server: String) -> [String] { repos.filter { $0.servers.contains(server) }.map(\.slug) }

    // MARK: Answers

    private func answer<T: Decodable>(_ json: Any) throws -> T {
        try JSONDecoder().decode(T.self, from: JSONSerialization.data(withJSONObject: json))
    }

    private func time(_ secondsAgo: Double) -> String {
        ISO8601DateFormatter().string(from: Date(timeIntervalSinceNow: -secondsAgo))
    }

    func status() async throws -> StatusSnapshot {
        let catalog = servers.map { server -> [String: Any] in
            var row = facts(server)
            row["url"] = server.url
            row["tool_count"] = isRunning ? server.tools : 0
            row["readonly_tool_count"] = server.tools / 2
            row["connected"] = isRunning && server.url != nil
            row["used_by"] = usedBy(server.name)
            row["key_headers"] = server.tier == "vaulted_header" ? ["Authorization"] : []
            row["env_names"] = server.name == "postgres-local" ? ["PGPASSWORD"] : []
            if server.tier == "broker", server.url != nil { row["token_expires_at"] = time(-26 * 24 * 3600) }
            return row
        }
        let rows = repos.map { repo -> [String: Any] in
            ["slug": repo.slug, "path": "$HOME/dev/\(repo.slug)", "abs_path": NSHomeDirectory() + "/dev/\(repo.slug)", "path_exists": true,
             "vendors": readOnly.contains(repo.slug) ? [] : repo.slug == "docs-site" ? ["claude", "codex"] : ["claude", "codex", "agy", "opencode"],
             "gateway_enabled": true, "track_only": readOnly.contains(repo.slug),
             "worktrees": (worktrees[repo.slug] ?? []).map { ["path": NSHomeDirectory() + "/dev/" + $0.folder, "branch": $0.branch] },
             "servers": repo.servers.map { entry in
                 facts(servers.first { $0.name == name(entry) }!)
                     .merging(["enabled": isOn(entry), "exposure": ["notion", "postgres-local"].contains(name(entry)) ? "gateway" : "native"]) { $1 }
             }] as [String: Any]
        }
        return try answer([
            "version": "0.4.0", "cli_version": "0.4.0", "daemon_version": isRunning ? "0.4.0" : "", "daemon_outdated": false,
            "manifest_path": NSHomeDirectory() + "/.mcpscope/manifest.json", "home_dir": NSHomeDirectory() + "/.mcpscope",
            "has_legacy_home": hasLegacyHome, "broker_reachable": isRunning, "broker_transport": "unix", "broker_url": "http://127.0.0.1:8787",
            "socket_path": NSHomeDirectory() + "/.mcpscope/run/mcpscope.sock", "instance_id": isRunning ? "sample" : "", "revision": isRunning ? 1 : 0,
            "catalog": catalog, "repos": rows, "attention": attention,
        ].merging(isRunning ? ["cache": [
            "entries": 38, "max_entries": 512, "hits": 1204, "misses": 391, "coalesced": 57, "shadow_hits": 0,
            "invalidations": 12, "bytes_saved": 4_812_331, "tier2_enabled": true,
        ] as [String: Any]] : [:]) { $1 })
    }

    private var attention: [[String: Any]] {
        switch mood {
        case .stopped:
            return [["code": "service_offline", "severity": "critical", "title": "The MCPScope service is not running",
                     "detail": "Agents cannot use the servers that go through MCPScope until it runs.", "action": "start_service",
                     "command": "mcpscope service install"]]
        case .attention:
            return [["code": "sign_in_required", "severity": "warning", "title": "linear is signed out", "server": "linear",
                     "detail": "Agents in web-app cannot use it until you sign in.", "action": "sign_in", "command": "mcpscope login linear"],
                    ["code": "server_paused", "severity": "info", "title": "sentry is paused everywhere", "server": "sentry",
                     "detail": "Agents in api-server, mobile-app and web-app cannot use it until you resume it.", "action": "resume",
                     "command": "mcpscope resume sentry"]]
        default:
            return []
        }
    }

    func activity() async throws -> [ActivityEvent] {
        guard isRunning, mood != .empty else { return [] }
        let rows: [(Double, String, String, String?, String, Int, Int, String?)] = [
            (4, "notion", "web-app", "notion-search", "MISS", 200, 412, nil),
            (9, "github", "api-server", "list_pull_requests", "MISS", 200, 655, nil),
            (31, "notion", "web-app", "notion-fetch", "HIT", 200, 1, nil),
            (65, "linear", "web-app", "list_issues", "", 401, 88, mood == .attention ? "oauth sign-in required" : nil),
            (71, "figma", "docs-site", "get_design_context", "MISS", 200, 2310, nil),
            (140, "sentry", "mobile-app", "search_issues", "", mood == .attention ? 503 : 200, 1,
             mood == .attention ? "server is paused" : nil),
            (203, "github", "docs-site", "get_file_contents", "HIT", 200, 0, nil),
            (320, "notion", "docs-site", "notion-update-page", "BYPASS", 200, 731, nil),
            (415, "github", "mobile-app", "search_code", "MISS", 200, 903, nil),
            (560, "figma", "web-app", "get_screenshot", "MISS", 504, 30_000, "context deadline exceeded"),
            (900, "notion", "web-app", nil, "HIT", 200, 0, nil),
        ]
        return try rows.flatMap { row in
            try [0.0, 1200, 2400, 7300].map { later -> ActivityEvent in
                var event: [String: Any] = [
                    "timestamp": time(row.0 + later), "server": row.1, "repo": row.2, "cache_status": row.4,
                    "method": row.3 == nil ? "tools/list" : "tools/call", "status_code": row.7 == nil && row.5 == 401 ? 200 : row.5,
                    "latency_ms": row.6 + Int(later / 97),
                ]
                event["tool"] = row.3
                event["error"] = row.7
                if row.7 == "server is paused" { event["blocked"] = "paused" }
                if row.7 == "oauth sign-in required" { event["blocked"] = "signed_out" }
                return try answer(event)
            }
        }.sorted { $0.time < $1.time }
    }

    func version() async throws -> VersionInfo {
        try answer(["cli_version": "0.4.0", "cli_commit": "3f2a91c", "cli_path": "~/.local/bin/mcpscope", "daemon_version": isRunning ? "0.4.0" : "",
                    "daemon_commit": "3f2a91c", "daemon_outdated": false, "app_version": "0.4.0", "app_path": "/Applications/MCPScope.app",
                    "app_outdated": false] as [String: Any])
    }

    func doctor() async throws -> DoctorReport {
        let checks: [(String, String, String)] = [
            ("manifest.validate", "ok", "~/.mcpscope/manifest.json"), ("broker.reachable", isRunning ? "ok" : "fail", "unix socket"),
            ("render.drift", mood == .attention ? "warn" : "ok", mood == .attention ? "web-app: .codex/config.toml is out of date" : "18 files"),
            ("vault.permissions", "ok", "0600"), ("service.installed", "ok", "dev.brandonwie.mcpscope.daemon"),
            ("claude.needs_auth_cache", "ok", "no stale entries"), ("codex.trust", "ok", "4 repositories"),
            ("git.exclude", "ok", "4 repositories"), ("cli.link", "ok", "~/.local/bin/mcpscope"), ("backups.count", "ok", "6 backups"),
        ]
        return try answer(["ok": mood != .attention && isRunning,
                           "checks": checks.map { ["name": $0.0, "status": $0.1, "detail": $0.2] }] as [String: Any])
    }

    func backups() async throws -> [BackupRecord] {
        guard mood != .empty else { return [] }
        let rows: [(String, Double, String, Int)] = [
            ("web-app", 2_600, "/dev/web-app", 5), ("mobile-app", 90_000, "/dev/mobile-app", 4), ("docs-site", 91_000, "/dev/docs-site", 3),
            ("", 95_000, "", 2), ("api-server", 700_000, "/dev/api-server", 4), ("home", 2_400_000, "", 3),
        ]
        let files = [".mcp.json", ".codex/config.toml", ".agents/mcp.json", "opencode.json", ".gemini/settings.json"]
        return try rows.enumerated().map { index, row in
            try answer([
                "id": "backup-\(index + 1)", "created_at": time(row.1), "completed_at": time(row.1 - 1), "repo_slug": row.0,
                "repo_path": row.2.isEmpty ? "" : NSHomeDirectory() + row.2, "created_paths": [],
                "items": files.prefix(row.3).map { file in
                    ["kind": row.2.isEmpty ? "global_config" : "repo_stub", "vendor": "claude", "entry_type": "file",
                     "original_path": NSHomeDirectory() + (row.2.isEmpty ? "/" + file : row.2 + "/" + file)]
                },
            ] as [String: Any])
        }
    }

    func serviceStatus() async throws -> ServiceStatus {
        try answer(["platform": "darwin", "label": "dev.brandonwie.mcpscope.daemon", "plist_path": "", "binary_path": "",
                    "installed": mood != .empty, "loaded": isRunning, "socket_alive": isRunning] as [String: Any])
    }

    func cliLinkStatus() async -> CLILinkStatus {
        link ?? CLILinkStatus(linkPath: NSHomeDirectory() + "/.local/bin/mcpscope", targetPath: "/Applications/MCPScope.app/Contents/Helpers/mcpscope",
                      installed: mood != .empty, conflict: false, inShellPath: true)
    }

    // MARK: Connect

    /// The path below ~/dev, which is also the key of a `SampleFolder`.
    private func key(_ path: String) -> String { path.replacingOccurrences(of: NSHomeDirectory() + "/dev/", with: "") }

    func scan(rootPath: String, depth: Int) async throws -> ScanReport {
        if rootPath.hasSuffix("/huge") { try await Task.sleep(for: .seconds(60)) }
        if rootPath.hasSuffix("/gone") { throw CLIRunnerError.executionFailed(code: 1, stderr: "find the folder ~/dev/gone: no such file or directory") }
        let top = (rootPath as NSString).lastPathComponent, names = SampleFolder.found[top] ?? [key(rootPath)]
        let configs = names.flatMap { name -> [[String: Any]] in
            let folder = SampleFolder.all[name] ?? SampleFolder(), root = NSHomeDirectory() + "/dev/" + name
            return folder.files.map { file in
                let place = URL(fileURLWithPath: root + "/" + file.part).standardizedFileURL.path
                let main = NSHomeDirectory() + "/dev/" + (folder.main ?? name)
                return ["repo_root": place, "config_path": place + "/" + file.path, "format": file.vendor, "sha256": "x", "is_symlink": false,
                        "git_tracked": file.isTracked, "contains_secrets": false, "servers": file.facts,
                        "git_root": !folder.isInGit ? "" : folder.main == nil || folder.isWorktree ? place : main,
                        "main_worktree": folder.isInGit ? main : ""]
            }
        }
        return try answer(["roots_scanned": [rootPath], "skipped_dirs": 3, "configs": configs, "warnings": SampleFolder.unreadable[top].map {
            ["Skipped the folder \($0), because it cannot be read: open \($0): permission denied"]
        } ?? []] as [String: Any])
    }

    func audit(repoPath: String?) async throws -> AuditReport {
        let path = repoPath ?? "", name = key(path)
        let folder = SampleFolder.all[name]
            ?? SampleFolder(isInGit: !["dev", "clients", "Downloads", "locked", "gone"].contains((path as NSString).lastPathComponent))
        if let error = folder.error { throw CLIRunnerError.executionFailed(code: 1, stderr: error) }
        let isConnected = repos.contains { $0.slug == name }, main = NSHomeDirectory() + "/dev/" + (folder.main ?? name)
        let files = isConnected && folder.files.isEmpty ? [SampleFolder.File(path: ".mcp.json", vendor: "claude", servers: ["notion"])] : folder.files
        // Connecting repairs everything in the repository. The global settings change only when the user wants it.
        let stays = ["codex_missing_trust_row", "blocked_file"] + (withoutCopies.contains(name) ? [] : ["global_direct_shadows_or_duplicates"])
        let conflicts = folder.conflicts.filter { !isConnected || stays.contains($0["code"] as? String ?? "") }
        let state = !isConnected ? folder.state : conflicts.contains { $0["global_config_path"] != nil } ? "shadowed" : "proxied"
        return try answer([
            "timestamp": time(0), "conflicts": [],
            "summary": ["global_sources": 3, "repos_audited": 1, "critical_count": 0, "warning_count": 1, "direct_remote_hits": 0],
            "repos": [["repo_path": path, "slug": name, "in_manifest": isConnected, "migration_state": state,
                       "can_adopt_safe": true, "requires_takeover": false, "recommended_action": "adopt", "explanation": "", "plan_sha256": "plan",
                       "git_root": !folder.isInGit ? "" : folder.main == nil || folder.isWorktree ? path : main,
                       "main_worktree": folder.isInGit ? main : "",
                       "sources": files.map { file in
                           ["scope": file.part.isEmpty ? "repo" : "worktree", "vendor": file.vendor, "git_tracked": file.isTracked,
                            "config_path": URL(fileURLWithPath: path + "/" + file.part).standardizedFileURL.path + "/" + file.path,
                            "parse_error": file.isBroken ? "the file is not valid JSON" : "",
                            "servers": file.facts.map { $0.merging(["routes_through_proxy": isConnected]) { $1 } }]
                       },
                       "conflicts": conflicts.map { conflict in
                           conflict.merging((conflict["repo_config_path"] as? String).map { ["repo_config_path": path + "/" + $0] } ?? [:]) { $1 }
                       }] as [String: Any]],
        ] as [String: Any])
    }

    func adopt(repoPath: String, agents: [String], fromConfig: String?, planSHA: String?, claudeLocalFallback: Bool, takeoverForeign: Bool,
               pruneGlobal: Bool, shadowOnly: Bool, confirm: [String], dryRun: Bool) async throws -> AdoptResult {
        let name = key(repoPath), folder = SampleFolder.all[name] ?? SampleFolder(), isConnected = repos.contains { $0.slug == name }
        if let refusal = folder.refusal { throw CLIRunnerError.executionFailed(code: 1, stderr: refusal) }
        if !dryRun {
            connected.append((name, folder.adopted))
            if shadowOnly { readOnly.insert(name) }
            if pruneGlobal { withoutCopies.insert(name) }
        }
        return try answer([
            "mode": shadowOnly ? "track_only" : "adopted", "slug": folder.slug ?? name, "repo_path": repoPath, "plan_sha256": "plan",
            // To look at a new repository changes nothing, so there is no backup.
            "backup_id": dryRun || shadowOnly && !isConnected ? "" : "backup-0",
            "adopted_servers": isConnected ? [] : folder.adopted, "preserved_direct": folder.kept,
            "risks": pruneGlobal && confirm.isEmpty ? [["code": "prune", "message": "This removes linear and notion from ~/.claude.json and "
                + "notion from ~/.codex/config.toml. Repositories that are not connected lose them too."]] : [],
        ] as [String: Any])
    }

    func onboardPlan() async throws -> OnboardPlan {
        if importsHang { try await Task.sleep(for: .seconds(60)) }
        importsRead += 1
        if importsFailLater, importsRead > 1 { throw CLIRunnerError.executionFailed(code: 1, stderr: "~/.claude.json cannot be read: permission denied.") }
        func candidate(_ name: String, _ agents: [String], _ more: [String: Any] = [:]) -> [String: Any] {
            let row: [String: Any] = [
                "id": name, "name": name, "transport": "http", "url": "https://mcp.\(name).example/mcp", "suggested_auth_tier": "broker",
                "has_inline_secrets": false, "vault_importable": false, "importable": true, "already_in_catalog": false,
                "sources": agents.map { ["vendor": $0, "config_path": NSHomeDirectory() + "/.\($0).json", "server_name": name] },
            ]
            return row.merging(more) { $1 }
        }
        let hints = [("claude", "admin-panel"), ("codex", "admin-panel"), ("claude", "api-gateway"), ("claude", "web-app")].map { vendor, repo in
            ["vendor": vendor, "repo_path": NSHomeDirectory() + "/dev/" + repo, "servers": ["notion"]] as [String: Any]
        }
        if importsAreBroken {
            return try answer(["plan_sha256": "plan", "sources_scanned": [], "candidates": [], "warnings": [
                "MCPScope skipped ~/.claude.json, because the file has an error: invalid character 'b' looking for beginning of object key string.",
            ]] as [String: Any])
        }
        if mood == .many {
            let more = servers.enumerated().map { index, server in
                candidate(server.name, index % 3 == 0 ? ["claude", "codex", "cursor", "vscode"] : ["claude"],
                          server.tier == "vendor_managed" ? ["importable": false, "skip_reason": "vendor_managed"] : [:])
            }
            return try answer(["plan_sha256": "plan", "sources_scanned": [], "candidates": more, "project_hints": hints, "warnings": [
                "MCPScope skipped ~/.cursor/mcp.json, because the file has an error: invalid character '}' looking for beginning of value (line 14).",
                "~/.claude.json has its own server named mcpscope. Rename it, because MCPScope needs that name.",
            ]] as [String: Any])
        }
        return try answer(["plan_sha256": "plan", "sources_scanned": ["~/.claude.json", "~/.codex/config.toml", "~/.cursor/mcp.json"],
                           "project_hints": hints, "candidates": [
            candidate("figma", ["claude"]), candidate("linear", ["claude", "codex"]), candidate("notion", ["claude", "codex", "cursor"]),
            candidate("github", ["claude"], ["importable": false, "vault_importable": true, "has_inline_secrets": true,
                                             "suggested_auth_tier": "vaulted_header", "header_keys": ["Authorization"]]),
            candidate("playwright", ["cursor"], ["transport": "stdio", "url": "", "command": "npx", "args": ["-y", "@playwright/mcp"], "suggested_auth_tier": "none"]),
            candidate("postgres-local", ["codex"], ["transport": "stdio", "url": "", "command": "", "importable": false, "skip_reason": "missing_command",
                                                    "suggested_auth_tier": "none"]),
            candidate("sentry", ["codex"], ["already_in_catalog": mood != .empty]),
        ]] as [String: Any])
    }
}
