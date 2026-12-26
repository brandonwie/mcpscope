import Foundation

/// A folder in ~/dev that a picture of the Connect page chooses or finds.
struct SampleFolder {
    struct File {
        let path: String
        let vendor: String
        /// A sign at the end tells more: "!" a key in the file, "~" its own sign-in.
        let servers: [String]
        var isTracked = false
        /// Nobody can read the file.
        var isBroken = false
        /// The worktree or subfolder that holds the file.
        var part = ""
    }

    var files: [File] = []
    var state = "clean"
    var isInGit = true
    /// The repository of a linked worktree or of a subfolder.
    var main: String?
    var isWorktree = false
    var conflicts: [[String: Any]] = []
    var adopted: [String] = []
    var kept: [String] = []
    /// The name in MCPScope, when it is not the name of the folder.
    var slug: String?
    /// The check fails.
    var error: String?
    /// What the check says, for example when a file is in the way.
    var explanation = ""
    /// The files that MCPScope may not write.
    var blocked: [[String: Any]] = []
    /// The folder to connect instead, below ~/dev.
    var instead: String?
    /// What connecting it does besides its config files.
    var notes: [String] = []

    /// A server of the user went away with a config file, and a backup has it.
    static func lostServer(_ server: String, of repo: String) -> [String: Any] {
        ["severity": "warning", "code": "lost_servers", "vendor": "",
         "message": "~/dev/\(repo): this server of yours is gone, because Git or somebody else replaced or deleted the file: \(server) in ~/dev/\(repo)/.mcp.json.",
         "remediation": "A backup has a copy: `mcpscope restore lost` puts it back, or says where it is."]
    }
    static func global(_ server: String, _ vendor: String, _ file: String) -> [String: Any] {
        ["severity": "critical", "code": "global_direct_shadows_or_duplicates", "vendor": vendor, "server": server, "matched_server": server,
         "global_config_path": NSHomeDirectory() + "/" + file, "message": "\(server) is also in the global settings."]
    }
    /// A file that MCPScope may not write. The path starts at the home folder.
    static func blocked(_ agent: String, _ file: String, _ reason: String, repair: String) -> [String: Any] {
        ["agent": agent, "path": NSHomeDirectory() + "/" + file, "reason": reason, "repair": repair]
    }
    /// A file of a worktree starts with the way there, such as "../web-app-checkout/".
    static func path(_ file: String, in folder: String) -> String { URL(fileURLWithPath: folder + "/" + file).standardizedFileURL.path }
    static func conflict(_ code: String, _ vendor: String, server: String = "", file: String, message: String? = nil) -> [String: Any] {
        ["severity": "warning", "code": code, "vendor": vendor, "server": server, "repo_config_path": file, "message": message ?? code]
    }

    static let all: [String: SampleFolder] = [
        "admin-panel": SampleFolder(
            files: [File(path: ".mcp.json", vendor: "claude", servers: ["notion", "linear", "github!", "postgres-local"]),
                    File(path: ".codex/config.toml", vendor: "codex", servers: ["notion"]),
                    File(path: ".mcp.json", vendor: "claude", servers: ["notion"], part: "../admin-panel-login")],
            state: "shadowed",
            conflicts: [global("notion", "claude", ".claude.json"), global("notion", "codex", ".codex/config.toml"),
                        global("linear", "claude", ".claude.json")],
            adopted: ["linear", "notion"], kept: ["github", "postgres-local"],
            notes: ["~/dev/admin-panel: from now on Git can replace or delete ~/dev/admin-panel/.mcp.json and ~/dev/admin-panel/.codex/config.toml "
                + "without a question, because MCPScope hides these files from it. Your servers in them would go into a backup."]),
        "admin-panel-login": SampleFolder(state: "unmanaged_direct", main: "admin-panel", isWorktree: true),
        "api-gateway": SampleFolder(),
        "web-app-fix": SampleFolder(
            isInGit: false,
            explanation: "This folder belongs to a repository that is not in its old place any more. Git looks for it at ~/dev/web-app. "
                + "Run this in the folder where the repository is now: `git worktree repair ~/dev/web-app-fix`."),
        "api-gateway.git": SampleFolder(
            isInGit: false,
            explanation: "This folder is a bare Git repository, so no agent works in it. Connect one of its worktrees with: `mcpscope adopt ~/dev/api-gateway`.",
            instead: "api-gateway"),
        "clients/storefront": SampleFolder(
            files: [File(path: ".mcp.json", vendor: "claude", servers: ["linear", "notion", "slack~"]),
                    File(path: ".cursor/mcp.json", vendor: "cursor", servers: [], isBroken: true),
                    File(path: ".codex/config.toml", vendor: "codex", servers: ["sentry"], part: "../storefront-login")],
            state: "unmanaged_direct", adopted: ["linear", "notion"], kept: ["slack"], slug: "storefront"),
        "image-resizer": SampleFolder(
            files: [File(path: ".mcp.json", vendor: "claude", servers: ["linear", "sentry"])], state: "unmanaged_direct", adopted: ["linear", "sentry"],
            explanation: "MCPScope cannot connect this folder yet. Codex has a command for linear in ~/.codex/config.toml, and MCPScope would give "
                + "it an address. Codex does not start in a folder with both. Remove it there with `codex mcp remove linear`, or connect "
                + "without Codex: `mcpscope adopt ~/dev/image-resizer --takeover-foreign --vendors agy,claude,opencode`.",
            blocked: [blocked("codex", ".codex/config.toml", "it has a command for linear, and MCPScope has an address for it. Codex does not start in "
                              + "a folder with both", repair: "codex mcp remove linear")]),
        "design-tokens": SampleFolder(
            files: [File(path: ".mcp.json", vendor: "claude", servers: ["figma"]), File(path: ".codex/config.toml", vendor: "codex", servers: ["figma"])],
            state: "foreign_managed",
            conflicts: [conflict("foreign_managed_stub", "claude", file: ".mcp.json"), conflict("foreign_managed_stub", "codex", file: ".codex/config.toml")],
            adopted: ["figma"]),
        "docs-site": SampleFolder(
            files: [File(path: ".mcp.json", vendor: "claude", servers: ["figma", "github", "notion"])], state: "proxied",
            conflicts: [conflict("blocked_file", "claude", file: ".mcp.json",
                                 message: "~/dev/docs-site/.mcp.json: somebody changed the entry notion after MCPScope wrote it.")]),
        "marketing-site": SampleFolder(
            files: [File(path: ".mcp.json", vendor: "claude", servers: ["figma", "sentry"], isTracked: true),
                    File(path: ".codex/config.toml", vendor: "codex", servers: ["figma"], isTracked: true),
                    File(path: ".cursor/mcp.json", vendor: "cursor", servers: ["figma"], isTracked: true)],
            state: "tracked_only",
            conflicts: [conflict("git_tracked_team_config", "claude", file: ".mcp.json"),
                        conflict("git_tracked_team_config", "codex", file: ".codex/config.toml"),
                        conflict("git_tracked_team_config", "cursor", file: ".cursor/mcp.json")],
            adopted: ["figma", "sentry"]),
        "meeting-notes": SampleFolder(files: [File(path: ".mcp.json", vendor: "claude", servers: ["notion"])], state: "unmanaged_direct", isInGit: false),
        "mobile-app": SampleFolder(
            files: [File(path: ".mcp.json", vendor: "claude", servers: ["notion"])], state: "proxied",
            conflicts: [global("notion", "claude", ".claude.json"), lostServer("playwright-local", of: "mobile-app")]),
        "old-prototype": SampleFolder(
            files: [File(path: ".mcp.json", vendor: "claude", servers: ["notion"])],
            error: "~/dev/old-prototype/.mcp.json cannot be read: invalid character '}' looking for beginning of object key string (line 14, column 3). "
                + "The same file is also open in another program, which may have saved only a part of it. MCPScope looks at a repository only when it can "
                + "read all of its settings, so that nothing gets lost."),
        "search-service": SampleFolder(
            files: [File(path: ".mcp.json", vendor: "claude", servers: [], isBroken: true)], state: "unmanaged_direct",
            explanation: "MCPScope cannot connect this folder yet. Repair .mcp.json: line 2: a comment is not allowed in this file.",
            blocked: [blocked("claude", "dev/search-service/.mcp.json", "it is not plain JSON (it has comments or an error), so MCPScope cannot edit it "
                              + "without losing something", repair: "mcpscope adopt ~/dev/search-service --vendors agy,codex,opencode")]),
        "status-page": SampleFolder(
            files: [File(path: ".mcp.json", vendor: "claude", servers: ["linear", "notion"])], state: "unmanaged_direct", adopted: ["linear", "notion"],
            blocked: [blocked("claude", "dev/status-page/.mcp.json", "Git sees this file, because .gitignore has the rule !.mcp.json in line 2, so "
                              + "MCPScope does not write its access token into it", repair: "mcpscope adopt ~/dev/status-page --claude-local-fallback")],
            notes: ["~/dev/status-page/.codex/config.toml: it replaces a link to ../../shared/codex.toml."]),
        "web-app": SampleFolder(
            files: [File(path: ".mcp.json", vendor: "claude", servers: ["figma", "linear", "notion", "sentry"]),
                    File(path: ".codex/config.toml", vendor: "codex", servers: ["figma", "linear", "notion", "sentry"], part: "../web-app-checkout")],
            state: "proxied", conflicts: [conflict("codex_missing_trust_row", "codex", file: "../web-app-checkout/.codex/config.toml")]),
        "web-app-checkout": SampleFolder(state: "proxied", main: "web-app", isWorktree: true),
        "admin-panel/packages/api": SampleFolder(
            files: [File(path: ".mcp.json", vendor: "claude", servers: ["playwright-local"])], main: "admin-panel"),
    ]

    /// What a scan finds in a folder that is no repository.
    static let found = [
        "dev": ["admin-panel", "design-tokens", "marketing-site", "meeting-notes", "old-prototype", "search-service", "web-app"],
        "clients": ["clients/storefront"],
    ]
    /// What the scan cannot read there.
    static let unreadable = ["dev": "~/dev/archive", "clients": "~/dev/clients/archive", "locked": "~/dev/locked"]
}

/// A config file that MCPScope does not write over.
struct LeftFile {
    let repo, agent, status, reason: String

    static func changed(repo: String, agent: String, server: String) -> LeftFile {
        LeftFile(repo: repo, agent: agent, status: "refused_drift", reason: "somebody changed the entry \(server) after MCPScope wrote it")
    }
}

extension SampleFolder.File {
    /// The servers as the scan and the check describe them.
    var facts: [[String: Any]] {
        servers.map { entry in
            let name = entry.filter { !"!~".contains($0) }
            return ["name": name, "transport": name.hasSuffix("local") ? "stdio" : "http", "has_inline_secrets": entry.hasSuffix("!"),
                    "routes_through_proxy": false, "suggested_auth_tier": entry.hasSuffix("~") ? "vendor_managed" : "broker"]
        }
    }
}
