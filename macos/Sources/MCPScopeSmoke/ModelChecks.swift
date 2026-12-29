import AppKit
import MCPScopeCore
import MCPScopeUI

// The JSON of the CLI, from fixtures.
extension MCPScopeSmoke {
    static func checkStatusFields() throws {
        let current: StatusSnapshot = try decode("""
        {
          "version": "0.4.0", "cli_version": "0.4.0", "daemon_version": "0.3.0", "daemon_commit": "abc1234",
          "daemon_outdated": true, "instance_id": "one", "revision": 18446744073709551615,
          "manifest_path": "/tmp/manifest.json", "home_dir": "/tmp", "has_legacy_home": false,
          "socket_path": "/tmp/run/mcpscope.sock",
          "broker_reachable": true, "broker_transport": "unix", "broker_url": "http://127.0.0.1:1",
          "catalog": [{
            "name": "notion", "transport": "http", "url": "https://mcp.example.com", "auth_tier": "broker",
            "broker_id": "notion-main", "broker_alive": true, "connected": false, "killed": false,
            "oauth_status": "sign_in_required", "last_error": "HTTP 401", "tool_count": 12,
            "token_expires_at": "2026-01-02T03:04:05.123456789+09:00", "used_by": ["docs-site", "web-app"]
          }],
          "repos": [{
            "slug": "web-app", "path": "$HOME/web-app", "abs_path": "/tmp/web-app", "path_exists": false,
            "vendors": ["claude"], "servers": null,
            "worktrees": [{"path": "/tmp/web-app-fix", "branch": "fix"}, {"path": "/tmp/web-app-old", "branch": ""}]
          }],
          "attention": [
            {"code": "sign_in_required", "severity": "warning", "title": "Sign in to notion", "detail": "web-app uses it.",
             "server": "notion", "repo": "", "action": "sign_in", "command": "mcpscope login notion"},
            {"code": "from_the_future", "severity": "enormous", "title": "New", "detail": "", "action": "dance", "command": ""}
          ]
        }
        """)
        try expect(current.revision == .max && current.instanceID == "one" && current.daemonOutdated == true
            && current.daemonCommit == "abc1234" && current.socketPath == "/tmp/run/mcpscope.sock", "the new top-level fields")
        let notion = current.catalog[0]
        try expect(!notion.isConnected && notion.lastError == "HTTP 401" && notion.usedBy == ["docs-site", "web-app"]
            && notion.brokerKey == "notion-main" && notion.signIn == .required, "the new fields of a server")
        try expect(notion.tokenExpiryDate?.timeIntervalSince1970.rounded(.down) == 1_767_290_645, "a Go time with nanoseconds")
        let end = Date(timeIntervalSince1970: 1_767_290_645)
        try expect(notion.howLongSignedIn(now: end - 60).contains(end.formatted(date: .omitted, time: .shortened))
            && notion.howLongSignedIn(now: end - 90_000).contains(end.formatted(date: .long, time: .omitted))
            && notion.howLongSignedIn(now: end + 60) == "Renews automatically", "the time on the last day, and the date before: \(notion.howLongSignedIn(now: end - 60))")
        let repo = current.repos[0]
        try expect(repo.isMissing && repo.absPath == "/tmp/web-app" && repo.servers.isEmpty
            && repo.worktrees.map(\.branch) == ["fix", ""], "the new fields of a repo, and null for an empty list")
        let known = current.attention[0], unknown = current.attention[1]
        try expect(known.severity == .warning && known.action == .signIn && known.server == "notion" && known.repo == nil,
                   "an attention item")
        try expect(unknown.severity == .warning && unknown.action == nil && unknown.title == "New",
                   "an attention item that this app does not know")

        // 0.3 has none of these fields.
        let old: StatusSnapshot = try decode("""
        {
          "version": "0.3.0", "manifest_path": "/tmp/manifest.json", "broker_reachable": false,
          "broker_transport": "offline", "broker_url": "http://127.0.0.1:1",
          "catalog": [{"name": "notion", "transport": "http", "auth_tier": "broker", "broker_alive": true, "killed": true,
                       "oauth_status": "disabled"}],
          "repos": [{"slug": "web-app", "path": "/tmp/web-app", "vendors": null, "servers": []}]
        }
        """)
        try expect(old.attention.isEmpty && old.revision == nil && old.catalog[0].usedBy.isEmpty && old.catalog[0].isConnected
            && old.repos[0].worktrees.isEmpty && !old.repos[0].isMissing && old.repos[0].isReadOnly, "the status of an older CLI")
        try expect(old.catalog[0].signIn == .unknown, "a paused server is not signed out")
    }

    static func checkRecords() throws {
        let backups: [BackupRecord] = try decode("""
        [
          {"id": "20260102-030405-web-app-1a2b", "created_at": "2026-01-02T03:04:05Z", "repo_slug": "web-app",
           "repo_path": "/tmp/web-app", "plan_sha256": "abc", "completed_at": "2026-01-02T03:04:06Z",
           "items": [{"kind": "manifest", "original_path": "/tmp/manifest.json", "entry_type": "file"},
                     {"kind": "repo_stub", "vendor": "claude", "original_path": "/tmp/web-app/.mcp.json", "entry_type": "file"}],
           "created_paths": null, "restored_at": "2026-01-03T03:04:05Z"},
          {"id": "20260102-030405-onboard-1a2b", "created_at": "2026-01-02T03:04:05Z", "repo_slug": "", "repo_path": "",
           "items": null, "created_paths": ["/tmp/x"]}
        ]
        """)
        try expect(backups[0].reason == .connectedRepo("web-app") && backups[0].configFiles == ["/tmp/web-app/.mcp.json"]
            && backups[0].date != nil && backups[0].restoredDate != nil, "a backup of a repo")
        try expect(backups[1].reason == .importedServers && backups[1].items.isEmpty && backups[1].restoredDate == nil,
                   "a backup of the global configs")

        let versions: VersionInfo = try decode("""
        {"cli_version": "0.4.0", "cli_commit": "", "cli_path": "/tmp/mcpscope", "daemon_running": false,
         "daemon_version": "", "daemon_outdated": false, "app_version": "0.3.0", "app_outdated": true}
        """)
        try expect(versions.cliVersion == "0.4.0" && versions.cliCommit == nil && versions.daemonVersion == nil
            && !versions.isDaemonOutdated && versions.isAppOutdated, "the versions, without the parts that are not there")
    }

    static func checkStreamLines() throws {
        func event(_ line: String) -> StreamEvent? { StreamEvent(jsonLine: Data(line.utf8)) }
        try expect(event(#"{"type":"hello","time":"2026-01-02T03:04:05Z","revision":3,"instance_id":"a","version":"0.4.0","commit":"c"}"#)
            == .hello(DaemonInfo(instanceID: "a", revision: 3, version: "0.4.0", commit: "c")), "hello")
        try expect(event(#"{"type":"change","revision":4,"topics":["auth","config"]}"#)
            == .change(revision: 4, topics: ["auth", "config"]), "change")
        try expect(event(#"{"type":"change","revision":5,"topics":null}"#) == .change(revision: 5, topics: []), "change without topics")
        try expect(event(#"{"type":"offline","error":"no socket"}"#) == .offline("no socket"), "offline")
        guard case let .activity(request)? = event("""
        {"type":"activity","activity":{"timestamp":"2026-01-02T03:04:05.5Z","server":"notion","method":"tools/call",
         "tool":"search","cache_status":"HIT","status_code":200,"latency_ms":3}}
        """) else { throw Failure(description: "expected an activity event") }
        try expect(request.isCacheHit && !request.failed && request.tool == "search" && request.latencyMS == 3, "a request")
        for line in ["", "mcpscope: not json", #"{"type":"party"}"#, #"{"type":"activity"}"#, "[]"] {
            try expect(event(line) == nil, "no event from: \(line)")
        }
    }

    static func checkSecondLaunch() throws {
        // Build the events only. No copy of the app runs in these checks.
        let date = Date(), first = AppLaunch(pid: 42, date: date), second = AppLaunch(pid: 21, date: date.addingTimeInterval(1))
        try expect(first.precedes(second) && !second.precedes(first) && !first.precedes(first), "the earliest copy keeps the service")
        try expect(first.precedes(AppLaunch(pid: 43, date: date)), "one winner even when two copies start together")
        try expect(first.request(link: nil, background: true) == nil, "no window at login")
        try expect(first.request(link: nil, background: false)?.eventID == AEEventID(kAEReopenApplication), "a window of the first copy")
        let link = try value(of: URL(string: "mcpscope://show/repos/web-app"))
        let request = first.request(link: link, background: false)
        try expect(request?.eventID == AEEventID(kAEGetURL) && request?.paramDescriptor(forKeyword: AEKeyword(keyDirectObject))?.stringValue == link.absoluteString,
                   "the first copy gets the link too")
        let unknown = URL(string: "https://example.com")
        try expect(first.request(link: unknown, background: true) == nil, "only a link into MCPScope")
    }

    @MainActor
    static func checkRoutes() throws {
        func route(_ link: String) -> Route? { URL(string: link).flatMap(Route.init(link:)) }
        let known: [String: Route] = [
            "mcpscope://show/overview": .overview,
            "mcpscope://show/global": .global(),
            "mcpscope://show/global/linear": .global("linear"),
            "mcpscope://show/repos": .repos(),
            "mcpscope://show/repos/": .repos(),
            "mcpscope://show/repos/web-app": .repos("web-app"),
            "MCPSCOPE://SHOW/servers/notion": .servers("notion"),
            "mcpscope://show/activity/postgres-local": .activity("postgres-local"),
            "mcpscope://show/connect": .connect,
            "mcpscope://show/health": .health,
            "mcpscope://show/backups/20260102-030405-web-app-1a2b": .backups("20260102-030405-web-app-1a2b"),
            "mcpscope://show/settings?from=web": .settings,
        ]
        for (link, expected) in known { try expect(route(link) == expected, "\(link) opens \(expected)") }
        for link in [
            "https://show/repos", "mcpscope://toggle/repos", "mcpscope:show/repos", "mcpscope://show", "mcpscope://show/",
            "mcpscope://show/Repos", "mcpscope://show/unknown", "mcpscope://show/repos/web-app/off", "mcpscope://show/health/x",
            "mcpscope://show/repos/..", "mcpscope://show/repos/a%2Fb", "mcpscope://show/repos/%20", "mcpscope://user@show/repos",
            "mcpscope://show:80/repos", "mcpscope://show/repos/" + String(repeating: "a", count: 65),
        ] {
            try expect(route(link) == nil, "no route from \(link)")
        }
        for section in Route.Section.allCases {
            try expect(route("mcpscope://show/\(section.rawValue)")?.section == section, "a link to \(section)")
        }
        try expect(Route.Section.sidebar.map(\.title) == ["Overview", "Global", "Servers", "Activity", "Repositories", "Connect", "Health", "Backups"],
                   "the places of the window, for the sidebar, the menu and the pages: \(Route.Section.sidebar.map(\.title))")
        try expect(Route(.health, name: "x") == .health && Route(.repos, name: "x").name == "x", "routes from a section")
    }
}
