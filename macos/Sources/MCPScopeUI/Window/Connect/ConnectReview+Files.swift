import Foundation
import MCPScopeCore

// The files that MCPScope cannot write or read, and what else the user should know about the files of a repo.
extension ConnectReview {
    /// Why MCPScope cannot write its files here. The check says it in plain words, and it also knows files that the dry
    /// run does not mind.
    var obstacle: String? {
        guard repo.isInGit, !repo.options.readOnly, row?.isReadOnly != true, let reason = reasonOfCheck else { return refusal }
        // One way out is to leave an agent out. Then its file is no longer in the way, unless the dry run says no.
        guard repo.refusal != nil || agentsOfCheck.isEmpty || agentsOfCheck.contains(where: repo.agents.contains) else { return nil }
        let repairs = repo.blockedFiles.compactMap(command).filter { !reason.contains($0) }
        return ([Self.inApp(reason)] + repairs.map { "Repair it with: \($0)" }).joined(separator: " ")
    }

    /// The dry run names each file with its reason. Any other refusal has only the words of the command line tool.
    private var refusal: String? {
        repo.blockedFiles.isEmpty ? repo.refusal : repo.blockedFiles.map(line).joined(separator: " ")
    }

    /// The button that connects the repo without the agents whose files are in the way, such as "Leave Codex Out". Nil when
    /// no other agent would be left.
    public var leaveOutButton: String? { agentsInTheWay.isEmpty ? nil : "Leave \(agentsInTheWay.map(Agent.name(of:)).inWords) Out" }
    public var agentsInTheWay: [String] {
        guard obstacle != nil else { return [] }
        let found = repo.blockedFiles.isEmpty ? agentsOfCheck : repo.blockedFiles.map(\.agent)
        let agents = repo.agents.filter(found.contains)
        return agents.count < repo.agents.count ? agents : []
    }

    /// The agents whose files the check names.
    private var agentsOfCheck: [String] {
        let places = ["claude": ".mcp.json", "codex": ".codex", "agy": ".agents", "opencode": ".opencode"], reason = reasonOfCheck ?? ""
        return Agent.connectable.filter { places[$0].map(reason.contains) == true }
    }

    /// The command that repairs a file. One of MCPScope itself only leaves the agent out, and that is a button here.
    private func command(for note: FileNote) -> String? {
        note.repair.flatMap { $0.isEmpty || $0.hasPrefix("mcpscope ") ? nil : $0 }
    }

    /// A file that MCPScope leaves alone, why, and what helps.
    private func line(_ note: FileNote) -> String {
        "\(file(at: note.path)): \(note.reason)." + (command(for: note).map { " Repair it with: \($0)" } ?? "")
    }

    /// The check names commands of MCPScope for the Terminal. Here a button and a check box do the same.
    private static func inApp(_ reason: String) -> String {
        reason.replacing(#/connect without ([^:`]+): `mcpscope [^`]+`/#) { "leave \($0.1) out" }
            .replacing(#/connect read only: `mcpscope [^`]+`/#) { _ in "connect read only" }
            .withoutBackticks
    }

    private var reasonOfCheck: String? {
        guard let audit = repo.audit else { return nil }
        for start in ["MCPScope cannot connect this folder yet. ", "MCPScope cannot update its files. "] {
            if let found = audit.explanation.range(of: start) { return String(audit.explanation[found.upperBound...]) }
        }
        // A normal scan recommends the parent. The explicit worktree plan has its own confirmation.
        if audit.worktreeOf != nil, repo.plan?.risks?.contains(where: { $0.code == "worktree" }) == true { return nil }
        return row == nil && audit.recommendedAction == "none" && !audit.explanation.isEmpty ? audit.explanation : nil
    }

    /// Something in a connected repo does not go through MCPScope. Connecting it again repairs that.
    var needsRepair: Bool {
        guard row?.isReadOnly == false else { return false }
        return !handled.isEmpty || lacksFiles || hasWrongAddress || !changedFiles.isEmpty || repo.refusedClaudeFile != nil || !lostAgents.isEmpty
    }
    /// The agents that MCPScope has served here until Git began to share their file. Claude Code has a way of its own.
    var lostAgents: [String] { row?.vendors.filter { $0 != "claude" && repo.fileInGit(of: $0) != nil } ?? [] }
    var hasWrongAddress: Bool { !conflicts("wrong_broker_endpoint").isEmpty || !conflicts("legacy_broker_endpoint").isEmpty }
    /// The files that a switch cannot change any more, for example after a change by hand. Files in Git stay as they are.
    var changedFiles: [String] { Set(conflicts("blocked_file").map(file(of:))).subtracting(filesInGit).sorted() }
    private var filesInGit: [String] { Agent.connectable.compactMap(repo.fileInGit).map { file(at: $0.path) } }
    /// The repo uses servers, but no config file of an agent leads to MCPScope.
    var lacksFiles: Bool {
        guard let row, !row.isReadOnly, row.servers.contains(where: \.enabled), let audit = repo.audit else { return false }
        return !audit.sources.contains { $0.scope != "worktree" && $0.servers.contains(where: \.routesThroughProxy) }
    }

    /// An agent that MCPScope serves here also gets a server from somewhere else, and no switch reaches it there. What an
    /// agent does that MCPScope does not serve is only good to know.
    var hasCopiesInUse: Bool {
        guard let agents = row?.vendors, repo.state == .overlapsGlobalConfig else { return false }
        let copies = conflicts("global_direct_shadows_or_duplicates") + conflicts("claude_project_entry_shadows")
        return copies.contains { agents.contains($0.vendor) }
    }

    /// Servers that agents also get from somewhere else, where a switch or a pause does not reach them.
    var copies: String {
        let global = conflicts("global_direct_shadows_or_duplicates"), own = conflicts("claude_project_entry_shadows")
        let names = Self.servers(global + own), them = names.count == 1 ? "it" : "them"
        // MCPScope can know a global server that this repo does not use, or that is off here. Then nothing loads it twice.
        let used = (row?.servers.filter(\.enabled).map(\.name) ?? []) + repo.files.flatMap(\.servers).map(\.name)
        let isHere = used.contains(where: names.contains)
        var text = ""
        if !global.isEmpty {
            let servers = Self.servers(global)
            text += "\(servers.inWords) \(servers.count == 1 ? "is" : "are") \(isHere ? "also " : "")in the global settings of \(Self.agents(global)). "
        }
        if !own.isEmpty { text += "Claude Code \(global.isEmpty ? "" : "also ")has its own entry for this folder: \(Self.servers(own).inWords). " }
        text += isHere ? "Agents could load \(them) twice or go around MCPScope." : "Agents reach \(them) here without MCPScope."
        let removable = repo.removableEntries, servers = Self.servers(removable), owners = Self.agents(removable)
        if removable.isEmpty { return text + " Remove \(them) there if no other repository needs \(them)." }
        // The option is in the review, which is closed at first for a connected repo.
        return row == nil ? text : text + " Connect Again can remove \(servers == names ? them : servers.inWords) "
            + (owners == Self.agents(global + own) ? "there." : "from the settings of \(owners).")
    }

    /// What is wrong in a connected repo and what connecting it again does not change: servers that an agent reaches directly
    /// although MCPScope serves it here, and servers of the user that went away with a config file. Nobody would find that in
    /// the notes of a review that is closed. A repair comes first, and then they are notes.
    var troubles: [String] {
        guard let row, !row.isReadOnly, !needsRepair else { return [] }
        let direct = conflicts("direct_url_bypassing_broker")
        let servers = Set(direct.filter { row.vendors.contains($0.vendor) }.map(Self.server)).sorted()
        return servers.compactMap { server in direct.first { Self.server($0) == server }.map { note(about: $0) } }
            + conflicts("lost_servers").map { note(about: $0) }
    }

    // MARK: Notes

    /// What else the user should know before connecting it.
    public var notes: [String] {
        guard repo.audit != nil, repo.isInGit else { return brokenFiles }
        var notes: [String] = []
        if let name = newName {
            notes.append("MCPScope calls it \(name)" + (takenNames.contains(repo.name.lowercased())
                ? ", because another repository has the name \(repo.name.lowercased())." : "."))
        }
        for part in repo.parts where !part.isWorktree {
            notes.append("\(folder(part)) has MCP settings of its own. MCPScope leaves them as they are.")
        }
        if repo.isManagedByOtherTool, !(repo.state == .managedByOtherTool && repo.options.readOnly) {
            notes.append("B3 also manages this repository. It can write its own files again, unless you turn this repository off in B3 too.")
        }
        return notes + brokenFiles + conflictNotes + planNotes
    }

    /// What else connecting it does, and the files that do not go back when an agent leaves.
    private var planNotes: [String] {
        // The check has told about lost servers already.
        let lost = conflicts("lost_servers").map(\.message)
        let notes = (repo.plan?.notes ?? []).filter { note in !lost.contains { note.hasPrefix($0) } }
        return notes.map { withoutFolder($0).withoutBackticks } + (repo.plan?.leftFiles ?? []).map(line)
    }

    /// The files that MCPScope could not read, unless the text is about them already.
    private var brokenFiles: [String] {
        let files = (repo.audit?.sources ?? []).filter { $0.parseError?.isEmpty == false }.map { file(at: $0.configPath) }
        return files.filter { obstacle?.contains($0) != true }.map { "\($0) has an error, so MCPScope does not know its servers." }
    }

    /// The name in MCPScope, when it is not the name of the folder.
    private var newName: String? {
        guard repo.connectedSlug == nil, let slug = repo.plan?.slug, slug != repo.name else { return nil }
        return slug
    }

    /// The worktrees, which get the same files. In a new repo MCPScope has seen only those that have settings.
    public var worktrees: String? {
        if repo.plan?.risks?.contains(where: { $0.code == "worktree" }) == true { return nil }
        let all = (row?.worktrees ?? []).filter { $0.scope == nil || $0.scope == row?.slug }
            .map { ($0.path as NSString).lastPathComponent }.sorted()
        if row?.worktrees.isEmpty == false, all.isEmpty { return nil }
        guard all.isEmpty else { return all.joined(separator: ", ") }
        // The scan of a subfolder has not seen them, but the check has.
        let checked = (repo.audit?.sources ?? []).compactMap { worktree(of: $0.configPath) }
        let own = Set(repo.parts.filter(\.isWorktree).map(folder) + checked).sorted()
        return own.isEmpty ? nil : "\(own.inWords) \(own.count == 1 ? "has its" : "have their") own MCP settings. MCPScope connects every worktree."
    }

    private func folder(_ part: FoundRepo.Part) -> String { part.name(in: repo) }

    /// Every conflict that nothing else on the page tells. One line for all agents with the same one.
    private var conflictNotes: [String] {
        var told = ["global_direct_shadows_or_duplicates", "claude_project_entry_shadows", "foreign_managed_stub"]
        // Where Codex gets servers from MCPScope, a row with a button says it, and that row is always up to date. It says nothing
        // when Codex trusts the repository, but not one of its worktrees.
        let isInRow = row?.vendors.contains("codex") == true && place(of: conflicts("codex_missing_trust_row")).hasPrefix("here")
        if isInRow { told.append("codex_missing_trust_row") }
        var notes: [String] = []
        for conflict in repo.audit?.conflicts ?? [] where !told.contains(conflict.code) {
            // The option for Claude Code or the line about an agent that is left out says it.
            if ["git_tracked_team_config", "blocked_file"].contains(conflict.code), filesInGit.contains(file(of: conflict)) { continue }
            // The text already says what to do with this file.
            if conflict.code == "blocked_file", obstacle?.contains(file(of: conflict)) == true { continue }
            // In a repo that MCPScope only watches, every server is reached directly.
            if conflict.code == "direct_url_bypassing_broker", row?.isReadOnly == true || handled.contains(Self.server(conflict)) { continue }
            let words = note(about: conflict)
            if !notes.contains(words), !troubles.contains(words) { notes.append(words) }
        }
        return notes
    }

    /// One sentence for all agents with the same conflict.
    private func note(about conflict: ShadowConflict) -> String {
        let same = conflicts(conflict.code).filter { $0.server == conflict.server }
        return words(for: conflict, agents: Self.agents(same), place: place(of: same))
    }

    private func words(for conflict: ShadowConflict, agents: String, place: String) -> String {
        let server = conflict.server ?? ""
        switch conflict.code {
        case "direct_url_bypassing_broker" where file(of: conflict) == ".opencode/opencode.jsonc":
            return "\(server) goes to its server directly, not through MCPScope. OpenCode prefers .opencode/opencode.jsonc, so "
                + "remove the entry there by hand."
        case "direct_url_bypassing_broker":
            return "\(server) goes to its server directly \(place), not through MCPScope (\(agents))."
        case "wrong_broker_endpoint": return "The entry for \(server) points to another repository (\(agents))."
        case "legacy_broker_endpoint": return "The entry for \(server) uses an old address (\(agents))."
        case "git_tracked_team_config": return "\(file(of: conflict)) is shared in Git. MCPScope never changes it."
        case "codex_missing_trust_row" where !place.hasPrefix("here"):
            return "Codex does not trust the settings \(place), so it ignores them."
        case "codex_missing_trust_row":
            return "Codex does not trust this folder yet, so it ignores its settings. Open the folder once in Codex and accept."
        case "blocked_file": return withoutFolder(conflict.message)
        case "lost_servers":
            let hasCopy = conflict.remediation?.contains("`mcpscope restore ") == true
            return withoutFolder(conflict.message)
                + (hasCopy ? " A copy is in Backups." : " MCPScope keeps a copy in a backup when it writes the config files again.")
        // Shorten paths in the explanation only. A command has to work from any folder.
        default: return conflict.advice(for: Self.inApp(withoutFolder(conflict.message)))
        }
    }

    /// The tool names the folder of the repo, in front of a sentence and in each path. On this page it is clear.
    private func withoutFolder(_ words: String) -> String {
        let folder = (repo.root as NSString).abbreviatingWithTildeInPath
        let sentence = words.hasPrefix(folder + ": ") ? String(words.dropFirst(folder.count + 2)).withCapital : words
        return sentence.replacing(folder + "/", with: "")
    }

    /// "here", "in web-app-login", or both.
    private func place(of conflicts: [ShadowConflict]) -> String {
        let places = conflicts.map { $0.repoConfigPath.flatMap(worktree) }, worktrees = Set(places.compactMap { $0 }).sorted()
        return [places.contains(nil) ? "here" : nil, worktrees.isEmpty ? nil : "in " + worktrees.inWords].compactMap { $0 }.joined(separator: " and ")
    }

    func file(of conflict: ShadowConflict) -> String { file(at: conflict.repoConfigPath ?? conflict.globalConfigPath ?? "") }

    /// The path of a config file, seen from the repo.
    func file(at path: String) -> String {
        path.hasPrefix(repo.root + "/") ? String(path.dropFirst(repo.root.count + 1)) : (path as NSString).abbreviatingWithTildeInPath
    }

    private func conflicts(_ code: String) -> [ShadowConflict] { repo.audit?.conflicts.filter { $0.code == code } ?? [] }

    private static func server(_ conflict: ShadowConflict) -> String { conflict.matchedServer ?? conflict.server ?? "" }
    static func servers(_ conflicts: [ShadowConflict]) -> [String] { Set(conflicts.map(server)).sorted() }
    private static func agents(_ conflicts: [ShadowConflict]) -> String { Set(conflicts.map { Agent.name(of: $0.vendor) }).sorted().inWords }
}
