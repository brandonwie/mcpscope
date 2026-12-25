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
        /// `docs-site` is read only, the folder of `mobile-app` is gone, and `sentry` does not answer.
        case unusual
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
        case (.unusual, "docs-site"): return ["track_only": true, "vendors": [String]()]
        case (.unusual, "mobile-app"): return ["path_exists": false]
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
        case .unusual:
            return [["code": "server_error", "severity": "warning", "title": "The last request to sentry failed", "server": "sentry",
                     "detail": "It answered with HTTP 502, so agents in api-server and web-app may not be able to use it.", "action": "",
                     "command": "mcpscope verify api-server sentry"],
                    ["code": "repo_missing", "severity": "warning", "title": "The folder of mobile-app is missing", "repo": "mobile-app",
                     "detail": "~/dev/mobile-app was moved or deleted, so MCPScope cannot update it.", "action": "remove_repo",
                     "command": "mcpscope remove-repo mobile-app"]]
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
        typealias Check = (name: String, status: String, detail: String, message: String, remediation: String)
        guard mood != .damagedSettings else {
            let copy = "~/.mcpscope/backups/20260612-071204-web-app-3f2a91c0/objects/" + String(repeating: "0a1b2c3d", count: 8)
            return try answer(["ok": false, "checks": [[
                "name": "manifest.validate", "status": "fail", "detail": "invalid character '\"' after object key:value pair",
                "message": "MCPScope's settings file ~/.mcpscope/manifest.json is damaged in line 41: a comma or a } is missing.",
                "remediation": "Correct the file, or put back the copy from 2026-06-12 09:12 (later changes are lost): cp \(copy) ~/.mcpscope/manifest.json",
            ]]] as [String: Any])
        }
        var checks: [Check] = [
            ("manifest.validate", "ok", "\(servers.count) servers, \(repos.count) repos",
             "The settings file is fine. Servers: \(servers.count), repositories: \(repos.count).", ""),
            isRunning ? ("broker.health", "ok", "connected via unix", "The service is running.", "")
                : ("broker.health", "warn", "mcpscope daemon not reachable (offline): dial unix mcpscope.sock: connect: no such file or directory",
                   "The service is not running.", "Open the MCPScope app, or run: mcpscope service install"),
        ]
        for server in servers where isRunning && server.url != nil && server.tier != "vendor_managed" {
            let name = "broker.server.\(server.name)"
            if mood == .unusual, server.name == "sentry" {
                checks.append((name, "warn", "last request failed: upstream sentry HTTP 502", "The last request to sentry failed: upstream sentry HTTP 502.",
                               "Test it with: mcpscope verify <repository> sentry"))
                continue
            }
            switch facts(server)["oauth_status"] as? String {
            case "sign_in_required"?:
                checks.append((name, "warn", "needs login (oauth=sign_in_required); run `mcpscope broker login \(server.name)`",
                               "\(server.name) needs a sign-in.", "Sign in with: mcpscope login \(server.name)"))
            case "disabled"?:
                checks.append((name, "warn", "kill-switched (disabled in mcpscope daemon)", "\(server.name) is paused everywhere.",
                               "Let agents use it again with: mcpscope resume \(server.name)"))
            default:
                checks.append((name, "ok", "enabled=true connected=true tools=\(server.tools) oauth=authenticated", "\(server.name) is fine.", ""))
            }
        }
        checks += mood == .attention ? [
            ("render.drift", "fail", "rendered per-repo configs drifted from manifest; run `mcpscope render`",
             "Some config files are out of date: ~/dev/web-app/.mcp.json, ~/dev/web-app/.codex/config.toml and 13 more.",
             "Write them again with: mcpscope render"),
            ("codex.trust", "warn", "missing realpath trust_level = \"trusted\" in ~/.codex/config.toml for: ~/dev/api-server, ~/dev/web-app",
             "Codex does not trust these folders yet, so it ignores their settings: ~/dev/api-server and ~/dev/web-app.",
             "Open Codex once in each of these folders and accept its question."),
            ("claude.needs_auth_cache", "warn", "2 entries in ~/.claude/mcp-needs-auth-cache.json may block headless runs even after broker login",
             "Claude Code remembers old sign-in problems and may skip servers.", "Delete ~/.claude/mcp-needs-auth-cache.json."),
        ] : [
            mood == .unusual ? ("render.drift", "warn", "repository directory not found on this host", "The folder of a connected repository is gone: mobile-app.",
                                "If you moved it, connect it in its new place. Take the old one off the list with: mcpscope remove-repo mobile-app")
                : ("render.drift", "ok", "all managed repo/worktree attachments match manifest", "All config files are up to date.", ""),
            ("codex.trust", "ok", "Codex trusts every managed repo and linked worktree", "Codex trusts all your repositories.", ""),
            ("claude.needs_auth_cache", "ok", "clean", "Claude Code remembers no old sign-in problems.", ""),
        ]
        return try answer(["ok": mood != .attention, "checks": checks.map {
            ["name": $0.name, "status": $0.status, "detail": $0.detail, "message": $0.message, "remediation": $0.remediation]
        }] as [String: Any])
    }

    /// The files that MCPScope keeps in a repository and in each of its worktrees.
    private static let agentFiles = [
        ("claude", ".mcp.json"), ("codex", ".codex/config.toml"), ("agy", ".agents/plugins/mcpscope-repo/plugin.json"),
        ("agy", ".agents/plugins/mcpscope-repo/mcp_config.json"), ("opencode", ".opencode/opencode.json"),
    ]

    /// No command works without settings.
    private func readSettings() throws {
        if mood == .damagedSettings { throw CLIRunnerError.executionFailed(code: 1, stderr: "mcpscope: the settings file is damaged") }
    }

    func checkConfigFiles() async throws -> ConfigFilesReport {
        try readSettings()
        let folders = repos.flatMap { repo in
            [(repo.slug, repo.slug)] + (repo.slug == "web-app" ? [("web-app", "web-app-checkout"), ("web-app", "web-app-hotfix")] : [])
        }
        var actions: [[String: Any]] = folders.flatMap { slug, folder in
            Sample.agentFiles.map { agent, file in
                ["repo": slug, "vendor": agent, "path": "\(NSHomeDirectory())/dev/\(folder)/\(file)",
                 "status": mood == .attention && slug == "web-app" ? "drift" : "unchanged"]
            }
        }
        if mood == .unusual {
            // MCPScope keeps no files in a repository that it only watches, and there are none in a missing folder.
            actions.removeAll { ["docs-site", "mobile-app"].contains($0["repo"] as? String) }
            actions.append(["repo": "mobile-app", "vendor": "all", "path": "\(NSHomeDirectory())/dev/mobile-app", "status": "skipped_missing"])
        }
        if mood == .many {
            func set(_ repo: String, _ agent: String, _ status: String, _ detail: String) {
                for index in actions.indices where actions[index]["repo"] as? String == repo && actions[index]["vendor"] as? String == agent {
                    (actions[index]["status"], actions[index]["detail"]) = (status, detail)
                    actions[index]["repair"] = "mcpscope adopt ~/dev/\(repo) --takeover-foreign"
                }
            }
            set("design-system", "claude", "refused_tracked", "Git tracks this file, so MCPScope does not change it")
            set("design-system", "codex", "refused_foreign", "it already has the entry github, and MCPScope did not write it")
            set("customer-support-dashboard-next", "codex", "refused_drift", "somebody changed the entry linear after MCPScope wrote it")
        }
        return try answer(["actions": actions, "drifted": mood == .attention, "refused": mood == .many])
    }

    /// The review of all connected repositories: two servers are also in the global settings of an agent.
    private func auditOfAll() throws -> AuditReport {
        try readSettings()
        let conflicts: [[String: Any]] = mood == .many ? ["figma", "notion"].map {
            ["severity": "critical", "code": "global_direct_shadows_or_duplicates", "vendor": "claude", "server": $0,
             "message": "\($0) is also in the global settings of Claude Code."]
        } : []
        return try answer([
            "timestamp": time(0), "conflicts": conflicts,
            "summary": ["global_sources": 3, "repos_audited": repos.count, "critical_count": 0, "warning_count": 0, "direct_remote_hits": 0],
            "repos": repos.map { repo in
                ["repo_path": "\(NSHomeDirectory())/dev/\(repo.slug)", "slug": repo.slug, "in_manifest": true, "migration_state": "proxied",
                 "can_adopt_safe": true, "requires_takeover": false, "recommended_action": "verify", "explanation": "", "plan_sha256": "plan",
                 "conflicts": conflicts] as [String: Any]
            },
        ] as [String: Any])
    }

    func backups() async throws -> [BackupRecord] {
        guard mood != .empty else { return [] }
        struct Row {
            var kind = "connect"
            let slug: String
            let secondsAgo: Double
            var folders: [String] = []
            var size = 0
            var isFinished = true
            var restoredAfter: Double?
        }
        let rows = [
            Row(slug: "web-app", secondsAgo: 2_600, folders: ["web-app", "web-app-checkout", "web-app-hotfix"], size: 61_400),
            Row(slug: "mobile-app", secondsAgo: 90_000, folders: ["mobile-app"], size: 24_100),
            Row(slug: "docs-site", secondsAgo: 91_000, folders: ["docs-site"], size: 18_900, restoredAfter: 600),
            Row(kind: "import", slug: "", secondsAgo: 95_000, size: 204_800),
            Row(kind: "import", slug: "", secondsAgo: 95_400, size: 204_800, isFinished: false, restoredAfter: 1),
            Row(slug: "api-server", secondsAgo: 700_000, folders: ["api-server"], size: 32_700),
            Row(kind: "move", slug: "home", secondsAgo: 2_400_000, folders: ["web-app", "api-server"], size: 1_310_000),
            Row(kind: "restore", slug: "docs-site", secondsAgo: 90_400, folders: ["docs-site"], size: 19_200),
            Row(kind: "disconnect", slug: "docs-site", secondsAgo: 704_000, folders: ["docs-site"], size: 18_700),
        ].sorted { $0.secondsAgo < $1.secondsAgo }
        let home = NSHomeDirectory()
        return try rows.enumerated().map { index, row in
            var items: [[String: Any]] = [["kind": "manifest", "entry_type": "file", "original_path": "\(home)/.mcpscope/manifest.json"]]
            if row.slug.isEmpty {
                items.append(["kind": "vault", "entry_type": "file", "original_path": "\(home)/.mcpscope/vault/tokens.enc"])
                items += [".claude.json", ".codex/config.toml"].map { ["kind": "global_config", "entry_type": "file", "original_path": "\(home)/\($0)"] }
            }
            for folder in row.folders {
                items.append(["kind": "receipt", "entry_type": "absent", "original_path": "\(home)/.mcpscope/state/receipts/\(folder).json"])
                items += Sample.agentFiles.map { agent, file in
                    let wasThere = row.kind != "connect" || ["claude", "codex"].contains(agent)
                    return ["kind": "repo_stub", "vendor": agent, "entry_type": wasThere ? "file" : "absent",
                            "original_path": "\(home)/dev/\(folder)/\(file)"]
                }
            }
            var record: [String: Any] = [
                "id": "backup-\(index + 1)", "kind": row.kind, "created_at": time(row.secondsAgo), "repo_slug": row.slug,
                "repo_path": row.folders.count == 0 || row.slug == "home" ? "" : "\(home)/dev/\(row.slug)", "items": items, "size_bytes": row.size,
            ]
            if row.isFinished { record["completed_at"] = time(row.secondsAgo - 1) }
            if let later = row.restoredAfter { record["restored_at"] = time(row.secondsAgo - later) }
            return try answer(record)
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
        guard let path = repoPath else { return try auditOfAll() }
        let slug = (path as NSString).lastPathComponent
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
