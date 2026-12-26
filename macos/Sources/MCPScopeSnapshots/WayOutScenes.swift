import MCPScopeCore
import MCPScopeUI

/// Rows of the status that need more than one click: Git sees the access token in a config file, or the own settings of Codex
/// are in the way of a server. And what only the checks find in a folder. The words are those of the command line tool.
@MainActor
extension Scene {
    static let waysOut: [Scene] = {
        let repository: (String, Surface) = ("window-repository", .window(.repos("web-app")))
        let health: (String, Surface) = ("window-health", .window(.health))
        let each: [(String, Surface)] = [("panel", .panel), ("window-overview", .window(.overview)), health, repository]
        let servers: [(String, Surface)] = ["github", "linear", "notion"].map { (name: String) in ("window-servers-\(name)", .window(.servers(name))) }

        var all: [Scene] = []
        all += pictures(each, of: "git-sees-a-file") { tokenInGit(tokenToOwnSettings, reason: "Git sees this file, because .gitignore has the rule !.mcp.json in line 1") }
        all += pictures([repository], of: "git-rule-for-codex") { tokenInGit(tokenOfCodex, reason: "Git sees this file, because .gitignore has the rule !.codex in line 1") }
        all += pictures([health, repository], of: "git-has-a-file") { tokenInGit(tokenToTakeOut, reason: "Git tracks this file, so MCPScope does not change it") }
        all += pictures(each + servers, of: "own-codex-settings", ownCodexSettings)
        all += pictures(each + [("window-servers", .window(.servers("notion")))], of: "no-gateway", noGateway)
        all += pictures([health, repository], of: "codex-would-stop", codexWouldStop)
        all += pictures([health], of: "folders", foldersWithNews)
        return all
    }()

    /// Agents get notion in docs-site, but the gateway that brings it to web-app is off.
    private static func noGateway() -> ChangedSample {
        ChangedSample {
            $0.editStatus = { json in
                RepositorySample.change("web-app", in: &json, ["gateway_enabled": false])
                json["attention"] = [
                    ["code": "gateway_off", "severity": "warning", "title": "No agent gets notion in web-app", "repo": "web-app",
                     "detail": "The gateway is off. Agents need it for live servers.",
                     "command": "mcpscope toggle web-app notion on --exposure native",
                     "effect": "After the command, new sessions get notion without the gateway."],
                ]
            }
        }
    }

    // MARK: The access token

    private static let tokenToOwnSettings: ChangedSample.Row = [
        "code": "git_sees_token", "severity": "warning", "title": "Git sees the access token of MCPScope in web-app", "repo": "web-app",
        "detail": "~/dev/web-app/.mcp.json: Git sees this file with the access token of MCPScope in it, because .gitignore has the rule !.mcp.json in line 1. "
            + "Whoever gets a commit with it gets the token too.",
        "command": "mcpscope adopt ~/dev/web-app --claude-local-fallback",
    ]

    /// Codex has no other place for its servers, so the command does more than the button.
    private static let tokenOfCodex: ChangedSample.Row = [
        "code": "git_sees_token", "severity": "warning", "title": "Git sees the access token of MCPScope in web-app", "repo": "web-app",
        "detail": "~/dev/web-app/.codex/config.toml: Git sees this file with the access token of MCPScope in it, because .gitignore has the rule !.codex in line 1.",
        "command": "mcpscope adopt ~/dev/web-app --vendors claude,agy,opencode",
        "effect": "The command takes Codex out of web-app. To keep it, take that rule out instead.",
    ]

    /// The app runs no Git command, so the user has to do this one.
    private static let tokenToTakeOut: ChangedSample.Row = [
        "code": "git_sees_token", "severity": "warning", "title": "Git sees the access token of MCPScope in web-app", "repo": "web-app",
        "detail": "~/dev/web-app/.mcp.json: Git tracks this file with the access token of MCPScope in it, so MCPScope does not change it.",
        "command": "git -C ~/dev/web-app rm --cached -f .mcp.json && mcpscope adopt ~/dev/web-app",
        "effect": "Commit the removal afterwards. Git then no longer has the file for anybody.",
    ]

    /// Another file of the same repository is old.
    private static func tokenInGit(_ row: ChangedSample.Row, reason: String) -> ChangedSample {
        ChangedSample {
            $0.editStatus = { $0["attention"] = [row] }
            $0.editFile = { file in
                guard file["repo"] as? String == "web-app" else { return }
                switch file["vendor"] as? String {
                case "claude": file.merge(["status": "refused_tracked", "detail": reason, "exposed": true]) { $1 }
                case "codex": file["status"] = "drift"
                default: break
                }
            }
        }
    }

    // MARK: What the checks find in a folder

    /// The token would get into a package, it is still in a folder that is not connected, or another MCPScope writes there too.
    private static func foldersWithNews() -> ChangedSample {
        func check(_ name: String, _ detail: String, _ message: String, _ remediation: String) -> ChangedSample.Row {
            ["name": name, "status": "warn", "detail": detail, "message": message, "remediation": remediation]
        }
        func package(_ name: String) -> ChangedSample.Row {
            check("render.published", "npm publish would send the access token: \(name)",
                  "npm publish in ~/dev/\(name) would put the access token of MCPScope into the package \(name), in .mcp.json and .codex/config.toml.",
                  "Hide them from npm with: printf '%s\\n' /.mcp.json /.codex/config.toml >> ~/dev/\(name)/.gitignore")
        }
        return ChangedSample {
            $0.moreChecks = [
                check("render.two_writers", "another access token in the config files of docs-site",
                      "~/dev/docs-site: another MCPScope, for example of a second computer, also writes the config files here, and agents can use only the last one.",
                      "Disconnect the folder on one of the two. Repair it with: mcpscope remove-repo docs-site"),
                check("render.left", "entries of MCPScope in a folder that is not connected: ~/dev/api-gateway",
                      "~/dev/api-gateway is not connected any more, but its config files still have the servers and the access token of MCPScope.",
                      "Remove them with: mcpscope adopt ~/dev/api-gateway --slug api-gateway && mcpscope remove-repo api-gateway --clean"),
                package("docs-site"), package("web-app"),
            ]
        }
    }

    // MARK: The own settings of Codex

    /// linear is off in api-server, but its entry is in the file there all the same.
    private static func ownCodexSettings() -> ChangedSample {
        let rows: [ChangedSample.Row] = [
            ["code": "own_key_in_codex", "severity": "warning", "title": "Codex has another key for github", "server": "github", "repos": ["docs-site"],
             "detail": "Codex cannot use github in docs-site, because its own settings have a key for it, and MCPScope does not know that one.",
             "command": "codex mcp remove github", "effect": "The command takes github out of Codex in every folder, with its keys."],
            ["code": "codex_does_not_start", "severity": "warning", "title": "linear keeps Codex from starting", "server": "linear",
             "repos": ["api-server", "web-app"],
             "detail": "Codex does not start in api-server and web-app, because its own settings have a command for linear and MCPScope has an address for it.",
             "command": "codex mcp remove linear", "effect": "The command takes linear out of Codex in every folder, with its keys."],
            ["code": "off_in_codex", "severity": "warning", "title": "notion is turned off in Codex", "server": "notion", "repos": ["web-app"],
             "detail": "The settings of Codex turn it off, so Codex leaves it out in web-app. MCPScope turns it on there when it writes the config files again.",
             "command": "mcpscope render"],
        ]
        return ChangedSample {
            $0.editStatus = { $0["attention"] = rows }
            $0.moreChecks = rows.dropLast().map { row in
                ["name": "codex.servers", "status": "fail", "detail": "\(row["code"] ?? ""): \(row["server"] ?? "")", "message": "\(row["detail"] ?? "") \(row["effect"] ?? "")",
                 "remediation": "Repair it with: \(row["command"] ?? "")"]
            }
            $0.editFile = { file in
                if file["repo"] as? String == "web-app", file["vendor"] as? String == "codex" { file["status"] = "drift" }
            }
        }
    }

    /// Codex ignores the folder now. With a yes it would not start there.
    private static func codexWouldStop() -> ChangedSample {
        ChangedSample {
            $0.editStatus = { $0["attention"] = [
                ["code": "codex_not_trusted", "severity": "info", "title": "Codex does not use the servers of web-app", "repo": "web-app",
                 "detail": "It ignores the settings of a folder that it does not trust. Before you change that, take linear out of Codex in every folder, "
                    + "with its keys, or it will not start there.", "command": "codex mcp remove linear && mcpscope trust web-app"],
            ] }
            $0.editCheck = { check in
                guard check["name"] as? String == "codex.trust" else { return }
                check.merge(["status": "warn", "message": "Codex does not trust these folders yet: ~/dev/web-app."]) { $1 }
            }
        }
    }
}
