import Foundation
import MCPScopeCore

// What is wrong with the config files of the agents: files that MCPScope keeps, and entries beside them that lead
// around MCPScope.
extension AppStore {
    /// The check only says that something is wrong. The report about the files says which ones.
    func fileFindings(_ check: DoctorCheck) -> [HealthFinding] {
        guard let files = configFiles.value?.files.filter({ !isTold($0) }), configFiles.error == nil else {
            let isRewritable = check.detail.contains("drifted from manifest")
            return check.result == .ok ? [] : [HealthFinding(check, repair: isRewritable ? .rewriteConfigFiles : nil)]
        }
        let others = files.filter { $0.exposed != true }, old = others.filter { $0.state == .outOfDate }
        var found = byRepo(files.filter { $0.exposed == true }) { repo, files in
            // The same words as in the status, which nobody can ask now. It has the same rule for the button.
            let item = AttentionItem(code: "git_sees_token", severity: .warning, title: "Git sees the access token of MCPScope in \(repo)",
                                     detail: "Repair this before you commit.", repo: repo, command: files.lazy.compactMap(\.repair).first ?? "")
            let button: HealthFinding.Repair? = item.fileRepair == .rewriteFiles ? .rewriteConfigFiles : item.fileRepair == .review ? review(repo) : nil
            // With no status row, this is the only place that explains the command beside Copy Command.
            let effect = button == nil && !item.command.isEmpty ? files.first { $0.repair == item.command }?.effect : nil
            let detail = [item.detail, effect].compactMap { $0 }.joined(separator: " ")
            return HealthFinding(id: "files.exposed \(repo)", glyph: .problem, title: item.title, detail: detail,
                                 places: files.map(place), repair: button, command: item.command.isEmpty ? nil : item.command)
        }
        // The two commands look separately. A list of files cannot explain why the other look broke off.
        if check.result == .failure, check.message?.hasPrefix("MCPScope could not check the config files:") == true {
            found.append(HealthFinding(check))
        }
        if !old.isEmpty {
            let repos = Set(old.map(\.repo)).sorted().inWords
            found.append(HealthFinding(id: "files.old", glyph: .problem, title: ConfigFile.outOfDate(old.count),
                                       detail: "Agents in \(repos) still get the old settings.", places: old.map(place),
                                       repair: .rewriteConfigFiles, command: command(for: .global(.configFiles))))
        }
        found += byRepo(others.filter { $0.state == .changedByHand }) { repo, files in
            HealthFinding(id: "files.changed \(repo)", glyph: .problem,
                          title: files.count == 1 ? "A config file of \(repo) was changed by hand"
                              : "\(files.count) config files of \(repo) were changed by hand",
                          detail: "MCPScope does not write over \(files.count == 1 ? "it" : "them"), so switches of this repository can be blocked.",
                          places: files.map(place), repair: review(repo), command: files.lazy.compactMap(\.repair).first)
        }
        found += byRepo(others.filter { [.foreign, .inGit].contains($0.state) }) { repo, files in
            HealthFinding(id: "files.refused \(repo)", glyph: .problem,
                          title: "MCPScope does not write \(files.count == 1 ? "a config file" : "some config files") of \(repo)",
                          detail: "The agents that read \(files.count == 1 ? "it" : "them") do not follow the switches.",
                          places: files.map(place), repair: review(repo), command: files.lazy.compactMap(\.repair).first)
        }
        found += byRepo(stillStartedFiles.filter { !isTold($0) && $0.exposed != true }) { repo, files in
            let isOne = files.count == 1 && files[0].startedServers.count <= 1
            return HealthFinding(id: "files.starts \(repo)", glyph: .problem,
                                 title: isOne ? "An agent in \(repo) still starts a server that is off"
                                     : "Agents in \(repo) still start servers that are off",
                                 detail: "MCPScope kept the edited \(isOne ? "entry" : "entries"). Take \(isOne ? "it" : "them") out of the file by hand.",
                                 places: files.map(place),
                                 repair: files.count == 1 ? .showInFinder(path: files[0].path) : nil)
        }
        return found
    }

    /// The status says it already: Git sees the access token in this file, or Codex leaves out a server until MCPScope has
    /// written its file again.
    func isTold(_ file: ConfigFile) -> Bool {
        attention.contains { item in
            item.code == "git_sees_token" && item.repo == file.repo && file.exposed == true
                || item.code == "off_in_codex" && item.repos?.contains(file.repo) == true && file.vendor == "codex" && file.state == .outOfDate
        }
    }

    private func place(_ file: ConfigFile) -> HealthFinding.Place {
        .init(path: file.path, agent: Agent.name(of: file.vendor), reason: file.detail.flatMap { $0.isEmpty ? nil : $0.asSentence })
    }

    private func byRepo(_ files: [ConfigFile], _ finding: (String, [ConfigFile]) -> HealthFinding) -> [HealthFinding] {
        Dictionary(grouping: files, by: \.repo).sorted { $0.key < $1.key }.map(finding)
    }

    func review(_ slug: String) -> HealthFinding.Repair? {
        repo(slug).map { .review(folder: $0.fullPath) }
    }
}

// MARK: - Folders

extension AppStore {
    /// What the tool has found in a folder besides its files that are old or changed. Such a check is about one folder or
    /// repository, which its detail names at the end.
    func folderFinding(_ check: DoctorCheck) -> HealthFinding {
        let name = check.detail.firstMatch(of: #/(?:: | files of )(.+)$/#).map { (String($0.1) as NSString).lastPathComponent } ?? "a folder"
        guard check.name == "render.two_writers" else {
            let title = check.name == "render.left" ? "\(name) still has entries of MCPScope" : "Check the npm package in \(name)"
            return HealthFinding(id: check.id, glyph: .problem, title: title, detail: check.wholeText, command: check.advisedCommand)
        }
        // Only offer to disconnect the repository that the tool actually names in its repair.
        guard check.advisedCommand == "mcpscope remove-repo \(name)", repo(name) != nil else { return HealthFinding(check) }
        let item = AttentionItem(code: "two_writers", severity: .warning, title: "Another MCPScope writes the config files of \(name)",
                                 detail: "It can be the one of a second computer. Agents can use only the one that wrote them last, so disconnect the "
                                     + "folder on one of the two.", repo: name, action: .removeRepo, command: check.advisedCommand ?? "")
        return HealthFinding(id: check.id, glyph: .problem, title: item.title, detail: item.detail, repair: .fix(item),
                             command: check.advisedCommand)
    }
}

// MARK: - Lost servers

extension AppStore {
    /// Git or somebody else replaced or deleted a config file, and with it servers of the user. The check has one text for
    /// all repositories. The look at each of them says which backup has a copy.
    func lostServers(_ check: DoctorCheck) -> [HealthFinding] {
        guard check.result != .ok else { return [] }
        let code = "lost_servers", repos = audit.value?.repos ?? [], folders = Set(repos.map(\.repoPath))
        var lost = repos.flatMap { repo in repo.conflicts.filter { $0.code == code }.map { lostServers(of: repo.slug, $0) } }
        // A folder that is not connected any more is only in the list of all conflicts.
        lost += (audit.value?.conflicts ?? []).compactMap { conflict in
            guard conflict.code == code, let folder = conflict.repoPath, !folders.contains(folder) else { return nil }
            return lostServers(of: (folder as NSString).lastPathComponent, conflict)
        }
        guard lost.isEmpty else { return lost }
        return [HealthFinding(id: check.name, glyph: .problem, title: AppStore.serversAreGone(check.message ?? ""),
                              detail: check.wholeText.withoutCommands.withoutBackticks)]
    }

    /// The tool says "this server of yours is gone" or "these servers of yours are gone", once for each repository.
    private static func serversAreGone(_ message: String) -> String {
        let isOne = message.contains("this server of yours") && message.components(separatedBy: " of yours ").count == 2
        return isOne ? "A server of yours is gone" : "Servers of yours are gone"
    }

    private func lostServers(of repo: String, _ conflict: ShadowConflict) -> HealthFinding {
        // "~/dev/web-app: these servers of yours are gone, because Git or somebody else replaced or deleted the file: linear in …"
        let reason = conflict.message.range(of: " because ").map { String(conflict.message[$0.upperBound...]) } ?? conflict.message
        let backup = conflict.remediation?.firstMatch(of: #/`mcpscope restore ([^`]+)`/#).map { String($0.1) }
        let copy = backup == nil ? "MCPScope keeps a copy in a backup when it writes the config files again." : "A backup has a copy."
        return HealthFinding(id: "lost \(repo) \(backup ?? "")", glyph: .problem, title: AppStore.serversAreGone(conflict.message) + " from \(repo)",
                             detail: "\(reason.asSentence)\n\(copy)", repair: backup.map { .open(.backups($0)) } ?? .rewriteConfigFiles)
    }
}

// MARK: - Around MCPScope

extension AppStore {
    /// Servers that agents also get without MCPScope. A switch or a pause does not reach them there, so a switch
    /// alone would mislead. In a read-only repository that is what the user has chosen. And what an agent does that
    /// MCPScope does not serve is only good to know.
    var detours: [HealthFinding] {
        struct Kind: Hashable { let code, agent, repo: String }
        var servers: [Kind: Set<String>] = [:], messages: [Kind: String] = [:], served: Set<Kind> = []
        for audit in audit.value?.repos ?? [] {
            guard let repo = self.repo(audit.slug), !repo.isReadOnly else { continue }
            for conflict in audit.conflicts where !AppStore.toldByChecks.contains(conflict.code) && !isToldByFiles(conflict, in: audit.slug) {
                // One entry in the global settings is a conflict in every repo. It is still one thing to repair.
                let isGlobal = conflict.code == "global_direct_shadows_or_duplicates"
                let kind = Kind(code: conflict.code, agent: Agent.name(of: conflict.vendor), repo: isGlobal ? "" : audit.slug)
                servers[kind, default: []].formUnion([conflict.matchedServer ?? conflict.server].compactMap { $0 == "mcpscope" ? "MCPScope" : $0 })
                messages[kind] = messages[kind] ?? conflict.message
                if repo.vendors.contains(conflict.vendor) { served.insert(kind) }
            }
        }
        return servers.sorted { ($0.key.code, $0.key.agent, $0.key.repo) < ($1.key.code, $1.key.agent, $1.key.repo) }.map { kind, names in
            var words = AppStore.detour(kind.code, names.sorted(), agent: kind.agent, repo: kind.repo)
            // Connect offers to remove the global entry, but not for a repository that is read only or gone.
            let writtenRepos = repos.filter { !$0.isReadOnly && !$0.isMissing }
            let anyRepo = kind.repo.isEmpty ? writtenRepos.first { repo in repo.servers.contains { names.contains($0.name) } }?.slug : kind.repo
            let isRewritable = AppStore.wrongAddresses.contains(kind.code)
            let isNote = words != nil && !isRewritable && !served.contains(kind)
            let repair: HealthFinding.Repair? = isNote ? nil : isRewritable ? .rewriteConfigFiles : anyRepo.flatMap(review)
            if !isNote, repair == nil {
                let them = names.count == 1 ? "it" : "them"
                words?.detail += " Remove \(them) there if no other repository needs \(them)."
            }
            return HealthFinding(id: "around \(kind.code) \(kind.agent) \(kind.repo)", glyph: isNote ? .note : .problem,
                                 title: words?.title ?? messages[kind] ?? kind.code, detail: words?.detail,
                                 repair: repair, command: isRewritable ? command(for: .global(.configFiles)) : nil)
        }
    }

    /// The checks of the config files and of Codex say the same already.
    private static let toldByChecks: Set = ["blocked_file", "codex_missing_trust_row", "foreign_managed_stub", "git_tracked_team_config", "lost_servers",
                                            "codex_does_not_start", "own_key_in_codex", "off_in_codex", "npm_package", "left_behind"]

    /// These entries stand in a file of MCPScope, so it repairs them when it writes the file again.
    private static let wrongAddresses: Set = ["wrong_broker_endpoint", "legacy_broker_endpoint"]

    /// The report about the config files names the file with this wrong entry, with the button that helps: a rewrite, or
    /// a review when MCPScope leaves the file alone. A second line for each agent would only say it again.
    private func isToldByFiles(_ conflict: ShadowConflict, in slug: String) -> Bool {
        guard AppStore.wrongAddresses.contains(conflict.code), configFiles.error == nil else { return false }
        return configFiles.value?.files.contains {
            $0.repo == slug && $0.vendor == conflict.vendor && ($0.state == .outOfDate || $0.isLeftAlone)
        } == true
    }

    /// Nil for a conflict that this app does not know.
    private static func detour(_ code: String, _ servers: [String], agent: String, repo: String) -> (title: String, detail: String)? {
        let names = servers.inWords, isOne = servers.count == 1
        let reach = "\(agent) reaches \(isOne ? "it" : "them") there without MCPScope, so a switch or a pause does not stop \(isOne ? "it" : "them")."
        switch code {
        case "global_direct_shadows_or_duplicates":
            return ("\(names) \(isOne ? "is" : "are") also in the global settings of \(agent)", reach)
        case "claude_project_entry_shadows":
            return ("Claude Code has its own \(isOne ? "entry" : "entries") for \(repo): \(names)", reach)
        case "direct_url_bypassing_broker":
            return ("\(names) \(isOne ? "goes to its server" : "go to their servers") directly in \(repo)", reach)
        case "wrong_broker_endpoint":
            return ("\(isOne ? "The entry" : "The entries") for \(names) in \(repo) \(isOne ? "belongs" : "belong") to another repository or server",
                    "\(agent) gets the wrong switches there until MCPScope writes its file again.")
        case "legacy_broker_endpoint":
            return ("\(isOne ? "The entry" : "The entries") for \(names) in \(repo) \(isOne ? "uses" : "use") an old address",
                    "\(agent) does not follow the switches of this repository until MCPScope writes its file again.")
        default:
            return nil
        }
    }
}
