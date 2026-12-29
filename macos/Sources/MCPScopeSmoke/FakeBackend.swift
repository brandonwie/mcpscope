import Foundation
import MCPScopeCore
import MCPScopeUI

/// A small MCPScope in memory. It answers with JSON, so that each check also decodes real models.
///
/// Repos: `web-app` has `notion`, `linear` and `playwright` (off), and `docs-site` has `notion`.
@MainActor
final class FakeBackend: PartialBackend {
    // The state. A check changes it, or the commands do.
    var instance = "first"
    var revision = 1
    var isRunning = true
    var hasManifest = true
    var on: [String: [String: Bool]] = [
        "web-app": ["notion": true, "linear": true, "playwright": false], "docs-site": ["notion": true],
    ]
    var gateway: Set<String> = []
    var paused: Set<String> = []
    var signedOut: Set<String> = ["linear"]
    /// Remote servers that let everybody in, and a call that such a server refused.
    var open: Set<String> = [], refusedCall: [String: Any]?
    var signInPage = "https://example.com/authorize"
    var hasLegacyHome = false
    var candidates = ["notion", "sentry"]
    var planSHA = "plan-1"
    /// What an import says besides the servers that it added.
    var importWarnings: [String] = [], importSkips: [String] = []
    var risks: [String] = []
    /// Git shares the .mcp.json of the repos that a scan finds, so Claude Code needs its own settings there.
    var sharesClaudeFile = false
    var isInstalled = false
    var hasLink = false
    /// The copy of MCPScope that the command starts, when it is not the one of the app.
    var otherCopy: String?
    /// What needs the user, instead of what follows from the state above.
    var attention: [[String: Any]]?
    /// Servers that each agent signs in to on its own.
    var ownSignIn: Set<String> = []
    /// More facts about a repo, such as `track_only`, and about a server, such as `url`.
    var repoFacts: [String: [String: Any]] = [:], serverFacts: [String: [String: Any]] = [:]
    /// Global server state: active global agents by catalog server name, suggested agents, unsupported reasons, coverage and blockers.
    var globalServers: [String: [String]] = [:]
    var globalSuggestedAgents: [String: [String]] = [:]
    var globalProblems: [String: String] = [:]
    var globalCoveredBy: [String: String] = [:]
    var globalBlockers: [String: [[String: Any]]] = [:]
    var globalNotes: [String] = []
    var globalPlanSHA = "global-plan-1"
    var globalBackupID = "backup-global-1"
    /// Whether Codex uses the settings of a repo, in the words of `adopt` and `trust`.
    var codexTrust: [String: String] = [:]
    private var codexTrustBefore: [String: String] = [:]
    /// The worktrees of a repo. Codex trusts each like the repo, unless `codexTrust` has another answer for it.
    var worktrees: [String: [String]] = [:]

    /// What the next change leaves behind: files, sentences, and the files that agents had.
    var left: [[String: Any]] = [], skipped: [String] = [], files: [[String: Any]] = []
    /// What else it says, and the files of a worktree that could not get the servers of its repo.
    var notes: [String] = [], blocked: [[String: Any]] = []
    /// Nil as before 0.4.
    var cliVersion: String? = "0.4.0"
    /// Why a config file does not have the next change, and why a command can still run.
    var outdated: String?, stillRuns: String?
    var switchProblem: String?
    /// Optional render actions returned inside `toggle` / `takeOff`.
    var switchRender: [[String: Any]]?
    /// The repo that the next one that leaves is a worktree of.
    var worktreeOf = ""

    /// The commands in the order they came.
    var calls: [String] = []
    /// A command with a name in here fails with this text.
    var failures: [String: String] = [:]
    /// A command with a name in here waits for `release()`.
    var held: Set<String> = []
    private var waiting: [CheckedContinuation<Void, Never>] = []
    /// A command waits now.
    var waits: Bool { !waiting.isEmpty }

    private let stream = AsyncStream.makeStream(of: StreamEvent.self)

    nonisolated func events() -> AsyncStream<StreamEvent> { stream.stream }
    func send(_ event: StreamEvent) { stream.continuation.yield(event) }

    /// Lets the commands go on. Those that begin after it wait again when their name is in `names`.
    func release(keeping names: Set<String> = []) {
        held = names
        for command in waiting { command.resume() }
        waiting = []
    }

    func count(_ command: String) -> Int { calls.filter { $0 == command }.count }

    private func run(_ command: String) async throws {
        calls.append(command)
        let name = String(command.prefix { $0 != " " })
        await hold(name)
        // Only this command explains itself before it fails.
        let explanation = name == "trust" ? "This lets Codex trust \(command.dropFirst(6)). Codex then uses all settings in its .codex folder.\n" : ""
        if let text = failures[name] { throw CLIRunnerError.executionFailed(code: 1, stderr: "\(explanation)mcpscope: \(text)\n") }
    }

    private func hold(_ name: String) async {
        if held.contains(name) { await withCheckedContinuation { waiting.append($0) } }
    }

    private func answer<T: Decodable>(_ json: Any) throws -> T {
        try JSONDecoder().decode(T.self, from: JSONSerialization.data(withJSONObject: json))
    }

    // MARK: State

    func status() async throws -> StatusSnapshot {
        // The answer is from the moment of the question, also when it arrives late.
        let now = Result { try snapshot() }
        try await run("status")
        return try now.get()
    }

    private func snapshot() throws -> StatusSnapshot {
        guard hasManifest else { throw CLIRunnerError.executionFailed(code: 1, stderr: "mcpscope: no manifest") }
        func server(_ name: String) -> [String: Any] {
            let isPaused = paused.contains(name)
            let row: [String: Any] = ["name": name, "broker_alive": isRunning && !isPaused, "killed": isPaused]
            let account = open.contains(name) ? "none" : signedOut.contains(name) ? "sign_in_required" : "authenticated"
            let kind: [String: Any] = ownSignIn.contains(name) ? ["transport": "http", "auth_tier": "vendor_managed"]
                : name == "playwright" ? ["transport": "stdio", "auth_tier": "none", "command": "npx", "args": ["@playwright/mcp"]]
                : ["transport": "http", "auth_tier": "broker", "broker_id": "\(name)-id",
                   "oauth_status": !isRunning ? "daemon_offline" : isPaused ? "disabled" : account,
                   "account_status": isRunning ? account : "daemon_offline"]
            return row.merging(kind) { $1 }.merging(serverFacts[name] ?? [:]) { $1 }
        }
        let names = Set(on.values.flatMap(\.keys)).union(globalServers.keys).union(on.isEmpty ? [] : ["sentry"]).sorted()
        let repos = on.keys.sorted().map { slug -> [String: Any] in
            let repoVendors = (repoFacts[slug]?["vendors"] as? [String]) ?? ["claude"]
            let row: [String: Any] = ["slug": slug, "path": "/tmp/\(slug)", "vendors": ["claude"], "gateway_enabled": true,
             "servers": on[slug]!.keys.sorted().map { name in
                 let savedOn = on[slug]![name]!
                 let owner = globalCoveredBy[name] ?? (globalServers[name] != nil ? name : nil)
                 let ownerAgents = owner.flatMap { globalServers[$0] } ?? []
                 let isCovered = owner != nil && repoVendors.contains(where: ownerAgents.contains)
                 let full = isCovered && repoVendors.allSatisfy(ownerAgents.contains)
                 var entry: [String: Any] = [
                     "enabled": full ? true : savedOn,
                     "exposure": gateway.contains("\(slug)/\(name)") ? "gateway" : "native",
                 ]
                 if isCovered, let owner {
                     entry[full ? "global_by" : "partial_global_by"] = owner
                     entry["saved_enabled"] = savedOn
                     entry["global_agents"] = repoVendors.filter(ownerAgents.contains)
                 }
                 return server(name).merging(entry) { $1 }
             }]
            return row.merging(repoFacts[slug] ?? [:]) { $1 }
        }
        var attention: [[String: Any]] = []
        if !isRunning {
            attention = [["code": "service_offline", "severity": "critical", "title": "The service is not running",
                          "action": "start_service", "command": "mcpscope service install"]]
        } else {
            attention = signedOut.sorted().map {
                ["code": "sign_in_required", "severity": "warning", "title": "Sign in to \($0)", "server": $0,
                 "action": "sign_in", "command": "mcpscope login \($0)"]
            } + paused.sorted().map {
                ["code": "server_paused", "severity": "info", "title": "\($0) is paused", "server": $0,
                 "action": "resume", "command": "mcpscope resume \($0)"]
            }
            attention += ignoredByCodex.map(rowAboutCodex)
        }
        return try answer([
            "version": "0.4.0", "cli_version": cliVersion ?? NSNull(), "manifest_path": "/tmp/manifest.json", "has_legacy_home": hasLegacyHome,
            "broker_reachable": isRunning, "broker_transport": "unix", "broker_url": "http://127.0.0.1:1",
            "instance_id": isRunning ? instance : "", "revision": isRunning ? revision : 0,
            "socket_path": "/tmp/state/run/mcpscope.sock",
            "catalog": names.map { name in
                let projectOn = on.keys.sorted().filter { on[$0]?[name] == true }
                var extra: [String: Any] = ["used_by": projectOn]
                if let agents = globalServers[name] {
                    extra["global"] = true
                    extra["global_agents"] = agents
                    extra["project_on"] = projectOn
                    extra["global_by"] = globalCoveredBy[name] ?? name
                } else {
                    if let suggested = globalSuggestedAgents[name] { extra["global_agents"] = suggested }
                    if let owner = globalCoveredBy[name] { extra["global_by"] = owner }
                    if !projectOn.isEmpty { extra["project_on"] = projectOn }
                }
                if let problem = globalProblems[name] { extra["global_problem"] = problem }
                return server(name).merging(extra) { $1 }
            },
            "repos": repos, "attention": self.attention ?? attention,
            "cache": ["entries": 0, "max_entries": 1, "hits": 0, "misses": 0, "coalesced": 0, "shadow_hits": 0,
                      "invalidations": 0, "bytes_saved": 0, "tier2_enabled": false] as [String: Any],
        ] as [String: Any])
    }

    func ensureInitialized() async throws {
        try await run("init")
        hasManifest = true
    }

    func activity() async throws -> [ActivityEvent] {
        try await run("activity")
        return try answer([["timestamp": "2026-01-02T03:04:05Z", "server": "notion-id", "method": "tools/list"]])
    }

    private func isIgnoredByCodex(_ slug: String) -> Bool { ["not_trusted", "refused"].contains(codexTrust[slug]) }

    /// Only these repos have a server that Codex misses.
    private var ignoredByCodex: [String] { on.keys.sorted().filter { isIgnoredByCodex($0) && on[$0]!.values.contains(true) } }

    private func rowAboutCodex(_ slug: String) -> [String: Any] {
        let detail = codexTrust[slug] == "refused" ? "You told Codex not to trust the folder, so it ignores the settings in it."
            : "It ignores the settings of a folder that it does not trust. Codex asks for that in a terminal, and other apps do not."
        return ["code": "codex_not_trusted", "severity": "info", "title": "Codex does not use the servers of \(slug)", "detail": detail,
                "repo": slug, "command": "mcpscope trust \(slug)"]
    }

    func doctor() async throws -> DoctorReport {
        let folders = ignoredByCodex.map { "/tmp/\($0)" }.joined(separator: ", ")
        try await run("doctor")
        let check = ["name": "codex.trust", "status": "warn", "detail": "missing", "remediation": "",
                     "message": "Codex does not trust these folders yet, so it ignores their settings: \(folders)."]
        return try answer(["ok": true, "checks": folders.isEmpty ? [] : [check]] as [String: Any])
    }

    func backups() async throws -> [BackupRecord] {
        try await run("backups")
        return []
    }

    // MARK: Servers

    func toggle(repo: String, server: String, enabled: Bool, exposure: String?, approveStdio: Bool) async throws -> ToggleResult {
        try await run("toggle \(repo) \(server) \(enabled ? "on" : "off")"
            + (exposure.map { " \($0)" } ?? "") + (approveStdio ? " approved" : ""))
        on[repo]?[server] = enabled
        if exposure == "gateway" { gateway.insert("\(repo)/\(server)") }
        revision += 1
        let isLive = gateway.contains("\(repo)/\(server)")
        var payload: [String: Any] = ["repo": repo, "server": server, "enabled": enabled, "applies_to": isLive ? "live" : "new_sessions",
                                      "outdated": outdated ?? NSNull(), "problem": switchProblem ?? NSNull()]
        if let switchRender { payload["render"] = ["actions": switchRender] }
        return try answer(payload)
    }

    func setGlobal(server: String, enabled: Bool, agents: [String], replace: Bool,
                   planSHA: String?, dryRun: Bool) async throws -> GlobalServerResult {
        var parts = ["global", enabled ? "on" : "off", server]
        if dryRun { parts.append("dry-run") }
        if enabled, !agents.isEmpty { parts.append("vendors=" + agents.joined(separator: ",")) }
        if enabled, replace { parts.append("replace") }
        if !dryRun, let planSHA, !planSHA.isEmpty { parts.append("plan-sha=" + planSHA) }
        try await run(parts.joined(separator: " "))
        if !dryRun, let planSHA, planSHA != globalPlanSHA {
            throw CLIRunnerError.executionFailed(code: 1, stderr: "mcpscope: global config changed since preview (--plan-sha mismatch)\n")
        }
        let chosenAgents = enabled ? (agents.isEmpty ? Agent.connectable : agents) : (globalServers[server] ?? [])
        let allBlockers = enabled && globalServers[server] == nil ? (globalBlockers[server] ?? []) : []
        let remainingBlockers = enabled && replace
            ? allBlockers.filter { ($0["replace"] as? Bool) != true }
            : allBlockers
        let replacedPaths = Set(allBlockers.filter { ($0["replace"] as? Bool) == true }.compactMap { $0["path"] as? String })
        let files: [[String: Any]] = chosenAgents.map { agent in
            let path = "/tmp/.\(agent).json"
            let action: String
            if !enabled {
                action = "remove"
            } else if replace, replacedPaths.contains(path) {
                action = "replace"
            } else {
                action = globalServers[server]?.contains(agent) == true ? "unchanged" : "add"
            }
            return ["agent": agent, "path": path, "action": action]
        }
        let projectOn = on.keys.sorted().filter { on[$0]?[server] == true }
        if !dryRun, remainingBlockers.isEmpty {
            globalServers[server] = enabled ? chosenAgents : nil
            revision += 1
        }
        var payload: [String: Any] = [
            "server": server,
            "enabled": enabled,
            "dry_run": dryRun,
            "agents": chosenAgents,
            "files": files,
            "project_on": projectOn,
            "project_off": on.keys.sorted().filter { on[$0]?[server] == false },
            "project_unlisted": on.keys.sorted().filter { on[$0]?[server] == nil },
            "blocked": remainingBlockers,
            "plan_sha256": globalPlanSHA,
            "notes": globalNotes,
        ]
        if !dryRun, remainingBlockers.isEmpty {
            payload["backup_id"] = globalBackupID
        }
        return try answer(payload)
    }

    func takeOff(server: String, repo: String) async throws -> ToggleResult {
        try await run("take off \(repo) \(server)")
        on[repo]?[server] = nil
        revision += 1
        return try answer(["repo": repo, "server": server, "enabled": false, "applies_to": "live",
                           "outdated": outdated ?? NSNull(), "problem": switchProblem ?? NSNull()] as [String: Any])
    }

    func setKill(server: String, killed: Bool) async throws -> KillResult {
        try await run("kill \(server) \(killed ? "on" : "off")")
        if killed { paused.insert(server) } else { paused.remove(server) }
        revision += 1
        return try answer(["server": server, "killed": killed, "transport": "unix"] as [String: Any])
    }

    func loginBroker(server: String) async throws -> LoginStart {
        try await run("login \(server)")
        if open.contains(server) {
            return try answer((refusedCall.map { ["refused_call": $0] } ?? [:]).merging(["sign_in": "not_needed"]) { $1 } as [String: Any])
        }
        return LoginStart(authURL: signInPage, browserOpened: false)
    }

    func logoutBroker(server: String) async throws { try await run("logout \(server)") }

    func clearCache(server: String?) async throws -> ClearCacheResult {
        try await run("clear \(server ?? "")")
        return try answer(["cleared": 1])
    }

    func removeKeys(of server: String) async throws { try await run("no-key \(server)") }

    func storeKey(server: String, header: String, key: String, replacesSignIn: Bool) async throws {
        try await run("key \(server) \(header) \(key)" + (replacesSignIn ? " instead of a sign-in" : ""))
    }

    func verify(repo: String, server: String, killTest: Bool) async throws -> VerifyReport {
        try await run("verify \(repo) \(server)" + (killTest ? " kill-test" : ""))
        let conflicts = isIgnoredByCodex(repo) ? [["severity": "warning", "code": "codex_missing_trust_row", "vendor": "codex", "message": "no trust"]] : []
        return try answer(["ok": false, "verdict": "broken", "repo_slug": repo, "server": server, "expected_endpoint": "",
                           "failures": ["no answer"], "warnings": conflicts.map { $0["message"]! }, "conflicts": conflicts] as [String: Any])
    }

    func setTier2Cache(enabled: Bool) async throws -> CacheStats {
        try await run("tier2 \(enabled ? "on" : "off")")
        throw CommandUnavailable()
    }

    // MARK: Repos

    func scan(rootPath: String, depth: Int) async throws -> ScanReport {
        try await run("scan \(rootPath)")
        try Task.checkCancellation()
        return try answer(["roots_scanned": [rootPath], "skipped_dirs": 2, "configs": ["mobile-app", "api-server"].map {
            ["repo_root": "\(rootPath)/\($0)", "config_path": "\(rootPath)/\($0)/.mcp.json", "format": "claude", "sha256": "x",
             "is_symlink": false, "contains_secrets": false, "servers": []] as [String: Any]
        }] as [String: Any])
    }

    func audit(repoPath: String?) async throws -> AuditReport {
        try await run("audit \(repoPath ?? "")")
        let path = repoPath ?? "", slug = (path as NSString).lastPathComponent
        // The folder around the repos is in no repo itself.
        let gitRoot = ["api-server", "mobile-app"].contains(slug) ? path : ""
        var conflicts = [["severity": "critical", "code": "global_direct_shadows_or_duplicates", "vendor": "claude", "server": "linear",
                          "global_config_path": "/tmp/.claude.json", "message": ""]]
        let trees = worktrees[slug] ?? [], file = "/.codex/config.toml", folder = (path as NSString).deletingLastPathComponent + "/"
        for name in [slug] + trees where isIgnoredByCodex(codexTrust[name] == nil ? slug : name) {
            conflicts.append(["severity": "warning", "code": "codex_missing_trust_row", "vendor": "codex", "message": "",
                              "repo_config_path": folder + name + file])
        }
        let sources = trees.map { name -> [String: Any] in
            ["scope": "worktree", "vendor": "codex", "config_path": folder + name + file, "git_tracked": false, "servers": []]
        }
        return try answer([
            "timestamp": "", "conflicts": [], "summary": ["global_sources": 0, "repos_audited": 1, "critical_count": 0,
                                                          "warning_count": 0, "direct_remote_hits": 0],
            "repos": [["repo_path": path, "slug": slug, "in_manifest": on[slug] != nil, "conflicts": conflicts, "sources": sources,
                       "git_root": gitRoot, "main_worktree": gitRoot,
                       "migration_state": on[slug] != nil ? "proxied" : "unmanaged_direct", "can_adopt_safe": true,
                       "requires_takeover": false, "recommended_action": "adopt", "explanation": "", "plan_sha256": planSHA] as [String: Any]],
        ] as [String: Any])
    }

    func adopt(repoPath: String, agents: [String], fromConfig: String?, planSHA: String?, claudeLocalFallback: Bool,
               takeoverForeign: Bool, pruneGlobal: Bool, shadowOnly: Bool, confirm: [String],
               dryRun: Bool) async throws -> AdoptResult {
        let slug = (repoPath as NSString).lastPathComponent
        let flags = [dryRun ? "dry-run" : nil, takeoverForeign ? "takeover" : nil, pruneGlobal ? "prune" : nil,
                     shadowOnly ? "shadow" : nil, confirm.isEmpty ? nil : "confirm=" + confirm.joined(separator: ","),
                     agents == Agent.connectable || agents.isEmpty ? nil : "agents=" + agents.joined(separator: ",")]
        try await run((["adopt \(slug) \(planSHA ?? "")"] + flags.compactMap { $0 }).joined(separator: " "))
        guard planSHA == self.planSHA else {
            throw CLIRunnerError.executionFailed(code: 1, stderr: "mcpscope: the config files changed since the audit. "
                + "Look at them again with: mcpscope audit \(repoPath)")
        }
        if sharesClaudeFile, !claudeLocalFallback {
            throw BlockedFiles([FileNote(agent: "claude", path: "\(repoPath)/.mcp.json", reason: "Git tracks this file",
                                         repair: "mcpscope adopt \(repoPath) --claude-local-fallback")], message: "Git tracks this file")
        }
        if !dryRun { on[slug] = ["linear": true] }
        var result: [String: Any] = [
            "mode": shadowOnly ? "track_only" : "adopted", "slug": slug, "repo_path": repoPath, "plan_sha256": self.planSHA,
            "backup_id": dryRun || shadowOnly ? "" : "backup-1", "adopted_servers": ["linear"], "preserved_direct": ["figma"],
            "risks": risks.map { ["code": $0, "message": "This affects \($0)."] }, "notes": dryRun ? [] : notes,
        ]
        result["codex_trust"] = codexTrust[slug]
        return try answer(result)
    }

    /// The settings of Codex are no change of MCPScope, so the revision stays as it is.
    func trustCodex(repoPath: String) async throws -> TrustResult {
        try await run("trust \(repoPath)")
        guard let repo = on.keys.first(where: { repoFacts[$0]?["path"] as? String ?? "/tmp/\($0)" == repoPath }) else {
            throw CLIRunnerError.executionFailed(code: 1, stderr: "mcpscope: \(repoPath) is not inside a connected repository")
        }
        let before = codexTrust[repo] ?? "unknown", isNew = isIgnoredByCodex(repo)
        if isNew { (codexTrust[repo], codexTrustBefore[repo]) = ("trusted", before) }
        return try answer(["repo": repo, "codex_trust": isNew ? "trusted" : before, "backup_id": isNew ? "backup-7" : ""])
    }

    func removeRepo(slug: String, clean: Bool) async throws -> RemoveRepoResult {
        try await run("remove-repo \(slug)" + (clean ? " clean" : ""))
        on[slug] = nil
        return try answer(["removed": slug, "cleaned": clean, "backup_id": "backup-4", "left": left, "worktree_of": worktreeOf,
                           "blocked_files": blocked, "notes": notes] as [String: Any])
    }

    /// Without `notes`, as in the versions that do not have them.
    func disallow(server: String) async throws -> DisallowResult {
        try await run("disallow \(server)")
        return try answer(["server": server, "allowed": false, "changed_repos": on.keys.filter { on[$0]?[server] == true }.sorted(), "left": left,
                           "outdated": outdated ?? NSNull(), "still_runs": stillRuns ?? NSNull()] as [String: Any])
    }

    func removeServer(name: String) async throws -> RemoveServerResult {
        try await run("remove \(name)")
        for slug in on.keys { on[slug]?[name] = nil }
        return try answer(["server": name, "repos": [], "backup_id": "backup-5", "left": left, "skipped": skipped] as [String: Any])
    }

    func setAgents(repo: String, agents: [String]) async throws -> AgentsResult {
        try await run("agents \(repo) \(agents.joined(separator: ","))")
        return try answer(["repo": repo, "agents": agents, "render": ["actions": files], "backup_id": files.isEmpty ? "" : "backup-6"] as [String: Any])
    }

    func renderAll() async throws -> ConfigFilesReport {
        try await run("render")
        return try answer(["actions": []])
    }

    func restore(backupID: String) async throws -> RestoreResult {
        try await run("restore \(backupID)")
        on["mobile-app"] = nil
        if backupID == "backup-7" { codexTrust.merge(codexTrustBefore) { $1 } }
        return try answer(["backup_id": backupID, "restored_items": ["/tmp/a"], "removed_paths": []] as [String: Any])
    }

    // MARK: Import and setup

    func onboardPlan() async throws -> OnboardPlan {
        // Like the status, the list is from the moment of the question.
        let (planSHA, candidates) = (planSHA, candidates)
        try await run("onboard")
        func candidate(_ name: String, _ more: [String: Any]) -> [String: Any] {
            let row: [String: Any] = [
                "id": name, "name": name, "transport": "http", "suggested_auth_tier": "broker", "has_inline_secrets": false,
                "vault_importable": false, "importable": true, "already_in_catalog": false,
                "sources": [["vendor": "claude", "config_path": "/tmp/.claude.json", "server_name": name]],
            ]
            return row.merging(more) { $1 }
        }
        return try answer(["plan_sha256": planSHA, "sources_scanned": ["/tmp/.claude.json"], "candidates": candidates.map { candidate($0, [:]) } + [
            candidate("github", ["importable": false, "vault_importable": true, "suggested_auth_tier": "vaulted_header"]),
            candidate("figma", ["importable": false, "skip_reason": "missing_command"]),
            candidate("linear", ["already_in_catalog": true]),
        ]] as [String: Any])
    }

    func onboardApply(planSHA: String, servers: [String], vaultHeaders: Bool, pruneGlobal: Bool) async throws -> OnboardApplyResult {
        try await run("import \(planSHA) \(servers.joined(separator: ","))" + (vaultHeaders ? " vault" : "") + (pruneGlobal ? " prune" : ""))
        guard planSHA == self.planSHA else {
            throw CLIRunnerError.executionFailed(code: 1, stderr: "mcpscope: onboarding plan SHA mismatch; rescan before applying")
        }
        return try answer(["dry_run": false, "plan_sha256": planSHA, "backup_id": "backup-2", "imported_servers": servers,
                           "vaulted_servers": [], "skipped_servers": importSkips, "pruned_global": [], "warnings": importWarnings] as [String: Any])
    }

    func migrateHome(dryRun: Bool) async throws -> MigrateHomeResult {
        try await run("migrate-home")
        hasLegacyHome = false
        return try answer(["dry_run": dryRun, "home_dir": "/tmp", "backup_id": "backup-3", "migrated_files": ["a", "b"],
                           "cleaned_legacy_stubs": [], "skipped": ["c"], "already_migrated": false] as [String: Any])
    }

    func serviceStatus() async throws -> ServiceStatus {
        // This is none of the `calls`: the store asks it with every look at the setup.
        await hold("service")
        if let text = failures["service"] { throw CLIRunnerError.executionFailed(code: 1, stderr: "mcpscope: \(text)\n") }
        return try answer(["platform": "darwin", "label": "x", "plist_path": "", "binary_path": "", "installed": isInstalled,
                    "loaded": isInstalled, "socket_alive": isRunning] as [String: Any])
    }

    func installService() async throws -> ServiceStatus {
        try await run("install")
        (isInstalled, isRunning) = (true, true)
        return try await serviceStatus()
    }

    func uninstallService() async throws -> ServiceStatus {
        try await run("uninstall")
        (isInstalled, isRunning) = (false, false)
        return try await serviceStatus()
    }

    func restartService() async throws -> ServiceStatus {
        try await run("restart")
        isRunning = true
        return try await serviceStatus()
    }

    func cliLinkStatus() async -> CLILinkStatus {
        CLILinkStatus(linkPath: "/tmp/bin/mcpscope", targetPath: "/tmp/mcpscope", installed: hasLink, conflict: false, inShellPath: false,
                      otherCopy: otherCopy)
    }
    func installCLILink() async throws { try await run("link"); hasLink = true }
    func uninstallCLILink() async throws { try await run("unlink"); hasLink = false }
}

@MainActor
final class FakeDaemon: DaemonManaging {
    let cli: FakeBackend
    var supportsLaunchAgent = true
    var canStart = true
    var whyItEnded: String?
    /// The service needs as long as the check wants.
    var isSlow = false
    var strangerHoldsSocket = false
    var migrationWarning: String?

    init(_ cli: FakeBackend) { self.cli = cli }

    func ensureRunning(afterUninstall: Bool) async {
        cli.calls.append(afterUninstall ? "ensureRunning after uninstall" : "ensureRunning")
        for _ in 0..<1000 where isSlow { try? await Task.sleep(for: .milliseconds(5)) }
        cli.isRunning = cli.isRunning || canStart
    }

    func stopForHandoff() async throws {
        cli.calls.append("stopForHandoff")
        guard !strangerHoldsSocket else { throw Failure(description: "another service") }
        cli.isRunning = false
    }

    func restartAfterMigration(using backend: any Backend) async -> String? {
        cli.calls.append("restartAfterMigration")
        return migrationWarning
    }
}

@MainActor
final class FakeHost: AppHost {
    var opened: [String] = []
    var folder: URL?
    var hasOpenSheet = false
    func openWindow() { opened.append("window") }
    func openSettings() { opened.append("settings") }
    func closePanel() { opened.append("no panel") }
    func quit() { opened.append("quit") }
    func open(_ page: URL) { opened.append(page.absoluteString) }
    func chooseFolder(title: String, message: String) async -> URL? { folder }
}

/// Keeps the values in memory, so that no check writes into the user's Library folder.
final class MemoryDefaults: UserDefaults {
    private var values: [String: Any] = [:]
    override func object(forKey key: String) -> Any? { values[key] }
    override func string(forKey key: String) -> String? { values[key] as? String }
    override func set(_ value: Any?, forKey key: String) { values[key] = value }
    override func set(_ value: Bool, forKey key: String) { values[key] = value }
}
