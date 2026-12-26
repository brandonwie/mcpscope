import MCPScopeCore
import MCPScopeUI
import SwiftUI

/// What the user has to repair before the service can start, a service that would not start again, config files that it
/// could not write, something that is only good to know, and rows of the status that no click repairs. The words are those
/// of the command line tool.
@MainActor
extension Scene {
    static let obstacles: [Scene] = {
        // One statement for each group: the compiler of Xcode 16.4 gives up on one long sum.
        let servers: (String) -> (String, Surface) = { ("window-servers", .window(.servers($0))) }
        let repository: (String, Surface) = ("window-repository", .window(.repos("web-app")))
        let panel: (String, Surface) = ("panel", .panel)
        let overview: (String, Surface) = ("window-overview", .window(.overview))
        let health: (String, Surface) = ("window-health", .window(.health))
        let each: [(String, Surface)] = [panel, overview, health, ("settings", .settings)]

        var all: [Scene] = []
        all += pictures(each, of: "key-store", damagedKeyStore)
        all += pictures(each, of: "newer-settings", newerSettings)
        all += pictures(each + [servers("linear"), repository], of: "without-key-store", runningWithoutKeyStore)
        all += pictures(each, of: "unsaved-keys", unsavedKeys)
        all += pictures(each, of: "broken-service", brokenService)
        all += pictures(each, of: "long-socket-path", longSocketPath)
        all += pictures(each, of: "stuck-service", stuckService)
        all.append(Scene(name: "form-key-without-key-store", surface: .form(AnyView(EnterKeySheet(server: "github"))), mood: .fine,
                         sample: { _ in runningWithoutKeyStore() }))
        all += pictures([health], of: "lost-program", lostProgram)
        all += pictures([health, overview, panel], of: "missing-files", missingFiles)
        all += pictures([panel, overview, health, servers("cloudflare-docs")], of: "refused-call", refusedCall)
        all += pictures([panel, overview, health, servers("notion"), repository], of: "beside-t3code", besideT3Code)
        all += pictures([panel, ("window-repository", .window(.repos("api-server")))], of: "old-key", oldKey)
        all += pictures([repository], of: "old-key-in-files", oldKey)
        all += pictures([panel, overview, health, repository], of: "left-out", leftOut)
        all += waysOut
        all += codex
        all += meanwhile
        return all
    }()

    /// Somebody has an entry with the same name in a file of web-app.
    static let unwritten: ChangedSample.Row = [
        "code": "files_not_written", "severity": "warning", "repo": "web-app", "command": "mcpscope adopt ~/dev/web-app --takeover-foreign",
        "title": "MCPScope could not write all config files of web-app",
        "detail": "MCPScope may not change ~/dev/web-app-hotfix/.mcp.json: somebody changed the entry notion after MCPScope wrote it. "
            + "Agents in 2 folders may miss servers.",
    ]

    private static func missingFiles() -> ChangedSample { ChangedSample { $0.editStatus = { $0["attention"] = [unwritten] } } }

    /// One picture for each place that says it.
    static func pictures(_ places: [(String, Surface)], of trouble: String, _ sample: @escaping @MainActor () -> ChangedSample) -> [Scene] {
        places.map { place, surface in picture(place, surface, of: trouble, sample) }
    }

    private static func picture(_ place: String, _ surface: Surface, of trouble: String, _ sample: @escaping @MainActor () -> ChangedSample) -> Scene {
        Scene(name: "\(place)-\(trouble)", surface: surface, mood: .fine, prepare: { store in
            store.preferences.lastOpenedRepo = "web-app"
            await store.loadHealth().value
            await store.loadAudit().value
            await store.loadConfigFiles().value
            await store.loadVersions().value
        }, sample: { _ in sample() })
    }

    private static func damagedKeyStore() -> ChangedSample {
        let why = "The key store in ~/.mcpscope/vault is damaged, or the key beside it is another one"
        let way = "Put back a copy of it if you have one. If not, move it away, restart the service, and sign in to your servers again"
        let command = "mv ~/.mcpscope/vault ~/.mcpscope/vault-damaged"
        return ChangedSample(.stopped) {
            $0.editStatus = { $0["attention"] = [
                ["code": "key_store_damaged", "severity": "critical", "title": "MCPScope cannot open its key store",
                 "detail": "\(why). The service does not start without it. \(way).", "command": command],
            ] }
            $0.moreChecks = [["name": "vault.open", "status": "fail", "detail": "decrypt the store: message authentication failed",
                              "message": "\(why), so the service does not start.", "remediation": "\(way): \(command)"]]
        }
    }

    /// The same while the service still runs from before.
    private static func runningWithoutKeyStore() -> ChangedSample {
        ChangedSample { $0.editStatus = { $0["attention"] = [
            ["code": "key_store_damaged", "severity": "warning", "title": "MCPScope cannot open its key store",
             "detail": "The key store in ~/.mcpscope/vault is damaged, or the key beside it is another one. The service goes on with the sign-ins and keys "
                + "that it has in memory, but it cannot save new ones or start again. Put back a copy of it if you have one. If not, move it away, "
                + "restart the service, and sign in to your servers again.", "command": "mv ~/.mcpscope/vault ~/.mcpscope/vault-damaged"],
        ] } }
    }

    /// The key store opens, but nobody can save in it. A check finds the same.
    private static func unsavedKeys() -> ChangedSample {
        let why = "MCPScope may not write into its key store in ~/.mcpscope/vault", way = "Give your user the right to do that"
        let command = "chmod -R u+rwX ~/.mcpscope/vault/"
        return ChangedSample {
            $0.editStatus = { $0["attention"] = [
                ["code": "key_store_damaged", "severity": "warning", "title": "MCPScope cannot save into its key store", "command": command,
                 "detail": "\(why). The service works, but it saves no new sign-in and no key, and a sign-in that it renews is lost when it ends. \(way)."],
            ] }
            $0.moreChecks = [["name": "vault.save", "status": "warn", "detail": "permission denied",
                              "message": "\(why), so nobody can sign in or save a key.", "remediation": "\(way): \(command)"]]
        }
    }

    /// A server that lets everybody in did not answer one call. Another one is paused.
    private static func refusedCall() -> ChangedSample {
        ChangedSample { $0.editStatus = { json in
            EditedSample.State.edit(&json) { state in
                state.addOpenServer()
                state.set("sentry", ["killed": true])
                state.attention = [
                    ["code": "server_paused", "severity": "info", "title": "sentry is paused everywhere", "server": "sentry", "action": "resume",
                     "detail": "Agents in api-server, mobile-app and web-app cannot use it until you resume it.", "command": "mcpscope resume sentry"],
                    ["code": "call_refused", "severity": "info", "title": "cloudflare-docs refused the tool `search_private` (HTTP 401)",
                     "detail": "It shows its tools to everybody, but this call of an agent failed. If it needs an API key, save one.",
                     "server": "cloudflare-docs", "action": "set_header",
                     "command": "mcpscope vault set-header cloudflare-docs Authorization --value-stdin"],
                ]
            }
        } }
    }

    private static let offInT3Code: ChangedSample.Row = [
        "code": "off_in_t3code", "severity": "info", "title": "linear is turned off in T3 Code", "server": "linear", "command": "",
        "detail": "Agents in T3 Code do not load it, in any repository. Turn it on there: Settings > Tools > Found in your agents.",
    ]

    /// Two agents must start again. The config files in api-server are right already, so no command helps there.
    private static let oldKeys: [ChangedSample.Row] = [
        ["code": "old_local_key", "severity": "warning", "title": "An agent in api-server uses an old key", "repo": "api-server", "command": "",
         "detail": "It gets no servers. Close and start it again. In T3 Code, start a new chat."],
        ["code": "old_local_key", "severity": "warning", "title": "An agent in web-app uses an old key", "repo": "web-app",
         "detail": "It gets no servers. Write its config files again, then close and start it. In T3 Code, start a new chat.",
         "command": "mcpscope render --repo web-app"],
    ]

    /// All servers work. The rows are about another app, and about agents that must start again.
    private static func besideT3Code() -> ChangedSample {
        ChangedSample { $0.editStatus = { $0["attention"] = [
            ["code": "also_in_t3code", "severity": "warning", "title": "T3 Code has its own notion", "server": "notion", "command": "",
             "detail": "Agents in T3 Code use that one, so the switches of MCPScope do not count there. Take it out or rename it in T3 Code: Settings > Tools."],
        ] + oldKeys + [offInT3Code] } }
    }

    /// The longest text comes first, and only there does the panel show it.
    private static func oldKey() -> ChangedSample { ChangedSample { $0.editStatus = { $0["attention"] = Array(oldKeys.reversed()) } } }

    /// Nothing is wrong, but two apps do not use all servers. The checks of Health find the same.
    private static func leftOut() -> ChangedSample {
        ChangedSample {
            $0.editStatus = { $0["attention"] = [
                offInT3Code,
                ["code": "codex_not_trusted", "severity": "info", "title": "Codex does not use the servers of web-app", "repo": "web-app",
                 "detail": "It ignores the settings of a folder that it does not trust. Codex asks for that in a terminal, and other apps such as T3 Code do not.",
                 "command": "mcpscope trust web-app"],
            ] }
            $0.editCheck = { check in
                guard check["name"] as? String == "codex.trust" else { return }
                check.merge(["status": "warn", "message": "Codex does not trust these folders yet: ~/dev/web-app."]) { $1 }
            }
            $0.moreChecks = [["name": "t3code.servers", "status": "warn", "detail": "off_in_t3code: linear",
                              "message": "linear is turned off in T3 Code.", "remediation": "Turn it on there: Settings > Tools > Found in your agents."]]
        }
    }

    /// Another program has the address of the service.
    private static func brokenService() -> ChangedSample {
        ChangedSample(.stopped) { $0.editStatus = { $0["attention"] = [
            ["code": "service_offline", "severity": "critical", "title": "The MCPScope service cannot start", "action": "start_service",
             "detail": "It ended with this error: node (process 4242) has the address of the service, 127.0.0.1:8787. Quit that program, "
                 + "or change base_url in ~/.mcpscope/manifest.json.", "command": "mcpscope service install"],
        ] } }
    }

    /// Trying again cannot shorten the path.
    private static func longSocketPath() -> ChangedSample {
        ChangedSample(.stopped) { $0.editStatus = { $0["attention"] = [
            ["code": "service_offline", "severity": "critical", "title": "The MCPScope service cannot start", "action": "",
             "detail": "Agents cannot use the servers that go through MCPScope, because the path of the control socket is too long "
                 + "(112 characters, and the system allows 103). Choose a folder with a shorter path in MCPSCOPE_STATE_DIR: ~/.mcpscope/run/mcpscope.sock.",
             "command": ""],
        ] } }
    }

    /// The process is there, but it hangs.
    private static func stuckService() -> ChangedSample {
        ChangedSample(.stopped) { $0.editStatus = { $0["attention"] = [
            ["code": "service_offline", "severity": "critical", "title": "The MCPScope service does not answer", "action": "restart_service",
             "detail": "Agents cannot use the servers that go through MCPScope until it restarts.", "command": "mcpscope service restart"],
        ] } }
    }

    private static func newerSettings() -> ChangedSample {
        ChangedSample(.damagedSettings) {
            $0.editStatus = { $0["attention"] = [
                ["code": "settings_newer", "severity": "critical", "title": "These settings are from a newer MCPScope", "command": "",
                 "detail": "Open the newer one again, or update this one. Until then nothing can be changed, and the service cannot start again. "
                     + "Nothing is lost."],
            ] }
            $0.editCheck = { $0.merge([
                "detail": "manifest version 3 is newer than version 2", "remediation": "Open the newer one again, or update this one. Nothing is lost.",
                "message": "MCPScope's settings file ~/.mcpscope/manifest.json is from a newer MCPScope.",
            ]) { $1 } }
        }
    }

    /// The app has another place now. One entry for Codex also belongs to another repository.
    private static func lostProgram() -> ChangedSample {
        ChangedSample {
            $0.moreChecks = [[
                "name": "service.program", "status": "warn", "detail": "missing: /Volumes/MCPScope/MCPScope.app/Contents/Resources/bin/mcpscope",
                "message": "The service does not start again after a restart of this computer, because its program is gone: "
                    + "/Volumes/MCPScope/MCPScope.app/Contents/Resources/bin/mcpscope.",
                "remediation": "Repair it with: mcpscope service install",
            ]]
            $0.editAudit = { repo in
                guard repo["slug"] as? String == "web-app" else { return }
                repo["conflicts"] = [["severity": "critical", "code": "wrong_broker_endpoint", "vendor": "codex", "server": "linear",
                                      "message": "linear points to another repository."]]
            }
        }
    }
}
