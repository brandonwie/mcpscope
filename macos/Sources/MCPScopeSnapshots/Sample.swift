import Foundation
import MCPScopeCore

/// A made-up MCPScope for pictures. Every name in it is a public product or an example.
@MainActor
final class Sample: PartialBackend {
    enum Mood: Equatable {
        case fine
        /// `linear` is signed out and `sentry` is paused.
        case attention
        /// The service does not run.
        case stopped
        /// No repository and no server yet.
        case empty
        /// 10 repositories and 25 servers, some with long names.
        case many
        /// Every change fails with a long reason.
        case refusing
        /// MCPScope only watches `docs-site`.
        case readOnly
        /// The folder of `mobile-app` is gone, and MCPScope only watches `docs-site`.
        case missingFolder
        /// `many` without a network, so that a lot is wrong at once.
        case outage
        /// The files of version 0.2 wait for their move.
        case oldData
        /// The settings file cannot be read.
        case damagedSettings
        /// The command that reads the state fails with a long reason.
        case unreadable
        /// The state can be read once and then no more.
        case lost
        /// `many` with these problems.
        case trouble([Trouble])
    }

    private let mood: Mood
    init(_ mood: Mood) { self.mood = mood }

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
        guard isLarge else { return isEmpty ? [] : some }
        let more = ["airtable", "asana", "aws-knowledge", "cloudflare-docs", "confluence", "datadog", "google-analytics-reporting",
                    "grafana", "hubspot", "intercom", "jira", "mongodb-atlas", "pagerduty", "stripe", "supabase", "vercel", "zapier"]
        return (some + more.map { Server(name: $0, url: "https://mcp.\($0).example/mcp") }
            + [Server(name: "slack", url: "https://mcp.slack.com/mcp", tier: "vendor_managed")]).sorted { $0.name < $1.name }
    }

    private var isRunning: Bool { mood != .stopped && mood != .oldData }
    private var isLarge: Bool { mood == .many || mood == .outage || !troubles.isEmpty }
    private var troubles: [Trouble] {
        guard case let .trouble(all) = mood else { return [] }
        return all
    }
    private var reads = 0
    private var isEmpty: Bool { mood == .empty || mood == .damagedSettings }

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
        if let signIn = troubles.first(where: { $0.name == server.name })?.signIn { row["oauth_status"] = signIn }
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
        case .empty, .damagedSettings: return []
        case .many, .outage, .trouble:
            return (some + [
                ("billing-service", ["datadog", "github", "pagerduty", "stripe"]),
                ("customer-support-dashboard-next", ["google-analytics-reporting", "hubspot", "intercom", "jira", "slack", "vercel"]),
                ("data-pipeline", ["airtable", "mongodb-atlas"]),
                ("design-system", ["figma"]),
                ("infrastructure", ["aws-knowledge", "cloudflare-docs", "datadog", "grafana", "pagerduty"]),
                ("playground", []),
            ]).sorted { $0.0 < $1.0 }
        default: return some
        }
    }

    /// The switches that somebody has flipped, with names like `web-app/github`.
    private var flipped: [String: Bool] = [:]

    private var currentRepos: [(slug: String, servers: [String])] {
        repos.map { repo in
            var servers = repo.servers.map { entry in
                flipped["\(repo.slug)/\(name(entry))"].map { name(entry) + ($0 ? "" : "-") } ?? entry
            }
            for change in flipped.keys.sorted() where change.hasPrefix(repo.slug + "/") {
                let server = String(change.dropFirst(repo.slug.count + 1))
                if !servers.contains(where: { name($0) == server }) { servers.append(server + (flipped[change] == true ? "" : "-")) }
            }
            return (repo.slug, servers.sorted { name($0) < name($1) })
        }
    }

    /// What is special about a repository in this mood.
    private func special(_ slug: String) -> [String: Any] {
        switch (mood, slug) {
        case (.readOnly, "docs-site"), (.missingFolder, "docs-site"): return ["track_only": true, "vendors": [String]()]
        case (.missingFolder, "mobile-app"): return ["path_exists": false]
        default: return troubles.contains(Trouble(kind: .missingFolder, name: slug)) ? ["path_exists": false] : [:]
        }
    }

    func toggle(repo: String, server: String, enabled: Bool, exposure: String?, approveStdio: Bool) async throws -> ToggleResult {
        guard mood != .refusing else { throw Refusal.write }
        flipped["\(repo)/\(server)"] = enabled
        return try answer(["repo": repo, "server": server, "enabled": enabled, "exposure": exposure ?? "native",
                           "applies_to": exposure == "gateway" ? "live" : "new_sessions"] as [String: Any])
    }

    /// A reason with about 300 characters.
    private struct Refusal: LocalizedError {
        let errorDescription: String?

        static let write = Refusal(errorDescription: "~/dev/web-app/.codex/config.toml could not be written, because the file belongs to "
            + "another user of this Mac or the disk is read only. MCPScope put every other file of web-app back as it was, so your agents still "
            + "have the servers that they had before. Change the permissions of the file in Finder, and then turn the server on again.")
        static let read = Refusal(errorDescription: "~/.mcpscope/manifest.json could not be opened, because the file belongs to another user of "
            + "this Mac. Your agents still use the servers that they had before, but MCPScope cannot show or change anything until it can read "
            + "the file again. Change the permissions of the file in Finder, or restore an older copy of it with the command line tool.")
    }

    func loginBroker(server: String) async throws -> LoginStart { LoginStart(browserOpened: true) }

    private func isOn(_ entry: String) -> Bool { !entry.hasSuffix("-") }
    private func name(_ entry: String) -> String { isOn(entry) ? entry : String(entry.dropLast()) }
    private func usedBy(_ server: String) -> [String] { currentRepos.filter { $0.servers.contains(server) }.map(\.slug) }

    // MARK: Answers

    private func answer<T: Decodable>(_ json: Any) throws -> T {
        try JSONDecoder().decode(T.self, from: JSONSerialization.data(withJSONObject: json))
    }

    private func time(_ secondsAgo: Double) -> String {
        ISO8601DateFormatter().string(from: Date(timeIntervalSinceNow: -secondsAgo))
    }

    func status() async throws -> StatusSnapshot {
        reads += 1
        guard mood != .unreadable, mood != .lost || reads == 1 else { throw Refusal.read }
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
        let rows = currentRepos.map { repo -> [String: Any] in
            ["slug": repo.slug, "path": "$HOME/dev/\(repo.slug)", "abs_path": NSHomeDirectory() + "/dev/\(repo.slug)", "path_exists": true,
             "vendors": repo.slug == "docs-site" ? ["claude", "codex"] : ["claude", "codex", "agy", "opencode"],
             "gateway_enabled": true, "track_only": false,
             "worktrees": repo.slug == "web-app"
                 ? [["path": NSHomeDirectory() + "/dev/web-app-checkout", "branch": "feat/checkout"],
                    ["path": NSHomeDirectory() + "/dev/web-app-hotfix", "branch": "fix/login"]] : [],
             "servers": repo.servers.map { entry in
                 facts(servers.first { $0.name == name(entry) }!)
                     .merging(["enabled": isOn(entry), "exposure": ["notion", "postgres-local"].contains(name(entry)) ? "gateway" : "native"]) { $1 }
             }] as [String: Any]
        }
        return try answer([
            "version": "0.4.0", "cli_version": "0.4.0", "daemon_version": isRunning ? "0.4.0" : "", "daemon_outdated": false,
            "manifest_path": NSHomeDirectory() + "/.mcpscope/manifest.json", "home_dir": NSHomeDirectory() + "/.mcpscope",
            "has_legacy_home": false, "broker_reachable": isRunning, "broker_transport": "unix", "broker_url": "http://127.0.0.1:8787",
            "socket_path": NSHomeDirectory() + "/.mcpscope/run/mcpscope.sock", "instance_id": "sample", "revision": 1,
            "catalog": catalog, "repos": rows.map { row in row.merging(special(row["slug"] as? String ?? "")) { $1 } }, "attention": attention,
            "cache": ["entries": 38, "max_entries": 512, "hits": 1204, "misses": 391, "coalesced": 57, "shadow_hits": 0,
                      "invalidations": 12, "bytes_saved": 4_812_331, "tier2_enabled": true] as [String: Any],
        ] as [String: Any])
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
        case .missingFolder:
            return [["code": "repo_missing", "severity": "warning", "title": "The folder of mobile-app is missing", "repo": "mobile-app",
                     "detail": "~/dev/mobile-app was moved or deleted, so MCPScope cannot update it.", "action": "remove_repo",
                     "command": "mcpscope remove-repo mobile-app"]]
        case .outage:
            return servers.filter { $0.url != nil && !usedBy($0.name).isEmpty }.map { server in
                ["code": "server_error", "severity": "warning", "title": "The last request to \(server.name) failed", "server": server.name,
                 "detail": "It did not respond, so agents in \(usedBy(server.name).joined(separator: ", ")) may not be able to use it.",
                 "command": "mcpscope verify \(usedBy(server.name)[0]) \(server.name)"]
            }
        case .oldData:
            return [["code": "old_data", "severity": "critical", "title": "The files of version 0.2 must move once",
                     "detail": "The service starts after the move.", "action": "move_data", "command": "mcpscope migrate-home"]]
        case .damagedSettings:
            return [["code": "settings_damaged", "severity": "critical", "title": "MCPScope cannot read its settings",
                     "detail": "~/.mcpscope/manifest.json has an error in line 41: a comma is missing.", "command": "mcpscope doctor"]]
        case let .trouble(all):
            return all.map(\.item)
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
        CLILinkStatus(linkPath: NSHomeDirectory() + "/.local/bin/mcpscope", targetPath: "/Applications/MCPScope.app/Contents/Helpers/mcpscope",
                      installed: mood != .empty, conflict: false, inShellPath: true)
    }

    // MARK: Connect

    func scan(rootPath: String, depth: Int) async throws -> ScanReport {
        func server(_ name: String, hasSecret: Bool = false) -> [String: Any] {
            ["name": name, "transport": name.hasSuffix("local") ? "stdio" : "http", "has_inline_secrets": hasSecret, "suggested_auth_tier": "broker"]
        }
        func config(_ repo: String, _ file: String, _ servers: [[String: Any]], tracked: Bool = false) -> [String: Any] {
            ["repo_root": "\(rootPath)/\(repo)", "config_path": "\(rootPath)/\(repo)/\(file)", "format": "claude", "sha256": "x", "is_symlink": false,
             "git_tracked": tracked, "contains_secrets": servers.contains { $0["has_inline_secrets"] as? Bool == true }, "servers": servers]
        }
        return try answer(["roots_scanned": [rootPath], "skipped_dirs": 3, "configs": [
            config("admin-panel", ".mcp.json", [server("notion"), server("linear"), server("postgres-local")]),
            config("admin-panel", ".codex/config.toml", [server("notion")]),
            config("marketing-site", ".mcp.json", [server("figma"), server("github", hasSecret: true)], tracked: true),
            config("web-app", ".mcp.json", [server("notion")]),
        ]] as [String: Any])
    }

    func audit(repoPath: String?) async throws -> AuditReport {
        let path = repoPath ?? "", slug = (path as NSString).lastPathComponent
        let state = ["web-app": "proxied", "marketing-site": "tracked_only"][slug] ?? "shadowed"
        let explanation = [
            "proxied": "This repository uses MCPScope already.",
            "tracked_only": "Git tracks its config files, and MCPScope does not change files that a team shares.",
            "shadowed": "It has its own config files, and your global settings name the same servers.",
        ][state]!
        return try answer([
            "timestamp": time(0), "conflicts": [],
            "summary": ["global_sources": 3, "repos_audited": 1, "critical_count": 0, "warning_count": 1, "direct_remote_hits": 0],
            "repos": [["repo_path": path, "slug": slug, "in_manifest": slug == "web-app", "migration_state": state, "can_adopt_safe": true,
                       "requires_takeover": state == "shadowed", "recommended_action": "adopt", "explanation": explanation, "plan_sha256": "plan",
                       "conflicts": state == "shadowed" ? [["severity": "warning", "code": "claude_global_shadows", "vendor": "claude", "server": "notion",
                                                            "message": "Claude Code also reads notion from your global settings.",
                                                            "remediation": "Remove the global copy."]] : []] as [String: Any]],
        ] as [String: Any])
    }

    func onboardPlan() async throws -> OnboardPlan {
        func candidate(_ name: String, _ agents: [String], _ more: [String: Any] = [:]) -> [String: Any] {
            let row: [String: Any] = [
                "id": name, "name": name, "transport": "http", "url": "https://mcp.\(name).example/mcp", "suggested_auth_tier": "broker",
                "has_inline_secrets": false, "vault_importable": false, "importable": true, "already_in_catalog": false,
                "sources": agents.map { ["vendor": $0, "config_path": NSHomeDirectory() + "/.\($0).json", "server_name": name] },
            ]
            return row.merging(more) { $1 }
        }
        return try answer(["plan_sha256": "plan", "sources_scanned": ["~/.claude.json", "~/.codex/config.toml", "~/.cursor/mcp.json"], "candidates": [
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
