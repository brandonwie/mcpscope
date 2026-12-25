import Foundation
import MCPScopeCore

/// What the Connect page says about a found repo before the user connects it. `FoundRepo` has the facts.
public struct ConnectReview: Equatable, Sendable {
    public let repo: FoundRepo
    /// The repo in the list of connected ones. Nil for a new repo.
    public let row: RepoRow?
    private let takenNames: Set<String>

    public init(_ repo: FoundRepo, connected: [RepoRow]) {
        self.repo = repo
        row = connected.first { $0.slug == repo.connectedSlug }
        takenNames = Set(connected.map(\.slug))
    }

    /// The user must change something in the folder before MCPScope can connect it. `text` says what.
    public var isBlocked: Bool {
        obstacle != nil || row?.isReadOnly != true && (!repo.canConnect && missingChoice == nil || !repo.isInGit)
    }

    /// What the user has to choose before a button can connect it. Nil when nothing is missing.
    public var missingChoice: String? {
        guard repo.lacksAgents, obstacle == nil else { return nil }
        return "Choose at least one agent" + (repo.offersOwnClaudeSettings && !repo.options.usesOwnClaudeSettings
            ? ", or use your own Claude Code settings." : ".")
    }

    /// Whether a button can connect it now, as `button` says. Read only needs less than the rest.
    public var canConnect: Bool { repo.canConnect && obstacle == nil }

    /// Nil for a new repo that can be connected. Read only always works.
    public var glyph: StateGlyph? {
        if row?.isReadOnly == true { return .fine }
        return isBlocked || needsRepair ? .problem : row == nil ? nil : .fine
    }

    /// What the folder is, in a few words.
    public var title: String {
        if repo.checkError != nil { return "Could not be checked" }
        if row?.isReadOnly == true { return "Connected read only" }
        if !repo.isInGit { return "Not a Git repository" }
        if obstacle != nil { return row == nil ? "Cannot be connected yet" : "Connected, with a problem" }
        if row != nil { return "Connected" }
        switch state {
        case .clean: return "Ready"
        case .hasOwnConfig: return "Has its own servers"
        case .overlapsGlobalConfig: return "Also set up globally"
        case .managedByOtherTool: return "Managed by B3"
        case .trackedInGit: return "Shared in Git"
        case .usesMCPScope: return "Already uses MCPScope"
        }
    }

    /// What that means for the user.
    public var text: String {
        if let error = repo.checkError { return error }
        if row?.isReadOnly == true {
            return "MCPScope shows its servers and changes no file there." + (obstacle.map { " To connect it fully: \($0)" } ?? "")
        }
        if !repo.isInGit {
            return "MCPScope needs Git to keep its own files out of your commits. Choose a repository, or run \u{201C}git init\u{201D} in "
                + "this folder first."
        }
        return obstacle ?? row.map(text(of:)) ?? textOfNewRepo
    }

    /// Files without a server are nothing to talk about. MCPScope leaves one behind when it takes its own servers away.
    private var state: FoundRepo.State {
        let hasServers = repo.audit?.sources.contains { $0.scope != "global" && !$0.servers.isEmpty } == true
        return repo.state == .hasOwnConfig && !hasServers ? .clean : repo.state
    }

    private var textOfNewRepo: String {
        switch state {
        case .clean where repo.options.readOnly: return "MCPScope has found no servers here, so there is nothing to show yet."
        case .hasOwnConfig where repo.options.readOnly: return "Its servers stay as they are, and your agents work as before."
        case .usesMCPScope where repo.options.readOnly: return "The config files point to MCPScope, and they stay as they are."
        case .clean: return "Nothing is in the way. Connect it, then choose its servers."
        case .hasOwnConfig where handled.isEmpty:
            return "MCPScope makes a backup and leaves these servers as they are. Choose others after you connect it."
        case .hasOwnConfig:
            return "MCPScope makes a backup, takes over the remote servers, and leaves local servers and servers with their own "
                + "sign-in as they are."
        case .overlapsGlobalConfig: return copies
        case .managedByOtherTool:
            return "B3 writes these files again and again. Connect read only to look at them, or connect with a backup if you "
                + "move this repository away from B3."
        case .trackedInGit: return "The MCP settings are part of the repository in Git. MCPScope does not change shared files."
        case .usesMCPScope: return "The config files point to MCPScope, but this repository is not connected. Connect it to use its switches."
        }
    }

    private func text(of row: RepoRow) -> String {
        if !needsRepair {
            let hasCopies = repo.state == .overlapsGlobalConfig
            guard row.servers.contains(where: \.enabled) else {
                return "None of its servers is on. Open it to turn some on." + (hasCopies ? " " + copies : "")
            }
            return hasCopies ? copies : "The config files point to MCPScope. Test a server to be sure."
        }
        let problem: String
        if !handled.isEmpty {
            problem = "\(handled.inWords) still \(handled.count == 1 ? "goes" : "go") around MCPScope. Connect it again to change that."
        } else if lacksFiles {
            problem = "Its config files are missing. Connect it again to write them."
        } else if hasWrongAddress {
            problem = "Some of its entries have a wrong address. Connect it again to repair them."
        } else if let file = repo.refusedClaudeFile {
            problem = "MCPScope can no longer change \(self.file(at: file.path)). Connect it again to use your own Claude Code settings instead."
        } else {
            problem = "MCPScope can no longer change \(changedFiles.inWords). Connect it again to repair that."
        }
        return changedFiles.isEmpty ? problem
            : problem + " Your own changes in \(changedFiles.inWords) are replaced. The backup keeps them."
    }

    // MARK: What is in the way

    /// Why MCPScope cannot write its files here. The check says it in plain words, and it also knows files that the dry
    /// run does not mind.
    private var obstacle: String? {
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
            .replacing(#/`([^`]+)`/#) { "\u{201C}\($0.1)\u{201D}" }
    }

    private var reasonOfCheck: String? {
        guard let audit = repo.audit else { return nil }
        for start in ["MCPScope cannot connect this folder yet. ", "MCPScope cannot update its files. "] {
            if let found = audit.explanation.range(of: start) { return String(audit.explanation[found.upperBound...]) }
        }
        return row == nil && audit.recommendedAction == "none" && !audit.explanation.isEmpty ? audit.explanation : nil
    }

    /// Something in a connected repo does not go through MCPScope. Connecting it again repairs that.
    private var needsRepair: Bool {
        guard row?.isReadOnly == false else { return false }
        return !handled.isEmpty || lacksFiles || hasWrongAddress || !changedFiles.isEmpty || repo.refusedClaudeFile != nil
    }
    private var hasWrongAddress: Bool { !conflicts("wrong_broker_endpoint").isEmpty || !conflicts("legacy_broker_endpoint").isEmpty }
    /// The files that a switch cannot change any more, for example after a change by hand. Files in Git stay as they are.
    private var changedFiles: [String] { Set(conflicts("blocked_file").map(file(of:))).subtracting(filesInGit).sorted() }
    private var filesInGit: [String] { Agent.connectable.compactMap(repo.fileInGit).map { file(at: $0.path) } }
    /// The repo uses servers, but no config file of an agent leads to MCPScope.
    private var lacksFiles: Bool {
        guard let row, !row.isReadOnly, row.servers.contains(where: \.enabled), let audit = repo.audit else { return false }
        return !audit.sources.contains { $0.scope != "worktree" && $0.servers.contains(where: \.routesThroughProxy) }
    }

    /// Servers that agents also get from somewhere else. That is no error, but a pause does not reach those.
    private var copies: String {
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

    // MARK: Servers

    /// The servers that go through MCPScope after this. In a connected repo only those that are new there, or that are
    /// in a file that MCPScope writes. Another file, for example one of Cursor, can name them for ever.
    public var handled: [String] {
        let servers = repo.plan?.adoptedServers.sorted() ?? []
        guard let row, !row.isReadOnly else { return servers }
        return servers.filter { name in !row.servers.contains { $0.name == name } || repo.canRedirect(name) }
    }

    public struct KeptServer: Equatable, Identifiable, Sendable {
        /// Two files can have a server of this name, each with a problem of its own.
        public var id: [String] { [name, reason] }
        public let name: String
        public let reason: String
    }

    /// The servers that stay as they are, and why.
    public var kept: [KeptServer] {
        guard let plan = repo.plan else { return [] }
        let names = repo.files.flatMap(\.servers).map(\.name)
        let here = Set((plan.preservedDirect ?? []) + (plan.skippedSecretServers ?? [])).sorted().map { entry in
            // The reason can stand behind the name.
            guard !names.contains(entry), entry.hasSuffix(")"), let start = entry.range(of: " (", options: .backwards) else {
                return KeptServer(name: entry, reason: reason(toKeep: entry))
            }
            let reason = entry[start.upperBound...].dropLast()
            return KeptServer(name: String(entry[..<start.lowerBound]),
                              reason: reason == "catalog URL mismatch" ? "MCPScope knows this name with another address." : "\(reason).")
        }
        let known = names + here.map(\.name) + plan.adoptedServers + (row?.servers.map(\.name) ?? [])
        return (here + onlyInWorktrees.filter { !known.contains($0.name) }).sorted { $0.name < $1.name }
    }

    /// The servers in the files of worktrees. MCPScope writes its own entries beside them.
    private var onlyInWorktrees: [KeptServer] {
        var places: [String: Set<String>] = [:]
        for source in repo.audit?.sources ?? [] {
            guard let worktree = worktree(of: source.configPath) else { continue }
            for server in source.servers where !server.routesThroughProxy && server.disabled != true {
                places[server.name, default: []].insert(worktree)
            }
        }
        return places.map { name, worktrees in
            KeptServer(name: name, reason: "Only in the \(worktrees.count == 1 ? "worktree" : "worktrees") \(worktrees.sorted().inWords).")
        }
    }

    /// The worktree that has this config file. Nil for a file of the repo itself.
    private func worktree(of configPath: String) -> String? {
        guard repo.audit?.sources.contains(where: { $0.scope == "worktree" && $0.configPath == configPath }) == true else { return nil }
        // The file can be in a hidden folder of the worktree, such as .codex.
        var folder = (configPath as NSString).deletingLastPathComponent as NSString
        while folder.lastPathComponent.hasPrefix(".") { folder = folder.deletingLastPathComponent as NSString }
        return folder.lastPathComponent
    }

    private func reason(toKeep name: String) -> String {
        let entries = repo.files.flatMap(\.servers).filter { $0.name == name && $0.disabled != true }
        if entries.contains(where: \.hasInlineSecrets) { return "Has a key in the file." }
        if entries.contains(where: { $0.transport != "http" }) { return "Each agent starts it on this Mac." }
        if entries.contains(where: { $0.hasSecretRefs == true }) { return "Reads its key from another place." }
        return "Each agent signs in to it itself."
    }

    // MARK: Agents

    public struct AgentBox: Equatable, Identifiable, Sendable {
        /// The ID in `Agent.connectable`.
        public let id: String
        public let isOn: Bool
        /// False for an agent that MCPScope must leave out, and for the last one that is on.
        public let canChange: Bool
        public var name: String { Agent.name(of: id) }
    }

    public var agents: [AgentBox] {
        let on = repo.agents
        return Agent.connectable.map { id in
            AgentBox(id: id, isOn: on.contains(id), canChange: !isLeftOut(id) && on != [id])
        }
    }

    /// Why an agent cannot be chosen. The option for Claude Code says it itself.
    public var leftOut: [String] {
        Agent.connectable.filter { $0 != "claude" }.compactMap(repo.fileInGit).map { "\(Agent.name(of: $0.agent)) is left out. \(sentence($0))" }
    }

    private func isLeftOut(_ id: String) -> Bool {
        repo.fileInGit(of: id) != nil && !(id == "claude" && repo.options.usesOwnClaudeSettings)
    }

    /// Why MCPScope does not write this file: Git shares it, or would see the access token in it.
    private func sentence(_ note: FileNote) -> String {
        let reason = note.reason.isEmpty ? "Git shares this file, so MCPScope does not change it" : note.reason
        return reason.replacing("this file", with: file(at: note.path)) + "."
    }

    // MARK: Options

    /// What the option to use the own settings of Claude Code is for. Nil when nothing stops MCPScope from writing .mcp.json.
    public var ownClaudeSettings: String? {
        repo.fileInGit(of: "claude").map {
            "\(sentence($0)) This writes the servers to ~/.claude.json instead. Without it, Claude Code is left out."
        }
    }

    /// The option to remove the global copies too. Nil when MCPScope would remove nothing.
    public var removal: String? {
        let servers = Self.servers(repo.removableEntries)
        guard !servers.isEmpty else { return nil }
        return "Also remove \(servers.count > 3 ? "these \(servers.count) servers" : servers.inWords) from my global settings"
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
        let folder = (repo.root as NSString).abbreviatingWithTildeInPath + "/"
        return (repo.plan?.notes ?? []).map { $0.replacing(folder, with: "") } + (repo.plan?.leftFiles ?? []).map(line)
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
        let all = (row?.worktrees ?? []).map { ($0.path as NSString).lastPathComponent }.sorted()
        guard all.isEmpty else { return all.joined(separator: ", ") }
        // The scan of a subfolder has not seen them, but the check has.
        let checked = (repo.audit?.sources ?? []).compactMap { worktree(of: $0.configPath) }
        let own = Set(repo.parts.filter(\.isWorktree).map(folder) + checked).sorted()
        return own.isEmpty ? nil : "\(own.inWords) \(own.count == 1 ? "has its" : "have their") own MCP settings. MCPScope connects every worktree."
    }

    private func folder(_ part: FoundRepo.Part) -> String { part.name(in: repo) }

    /// Every conflict that nothing else on the page tells. One line for all agents with the same one.
    private var conflictNotes: [String] {
        let told = ["global_direct_shadows_or_duplicates", "claude_project_entry_shadows", "foreign_managed_stub"]
        var notes: [String] = []
        for conflict in repo.audit?.conflicts ?? [] where !told.contains(conflict.code) {
            // The option for Claude Code or the line about an agent that is left out says it.
            if ["git_tracked_team_config", "blocked_file"].contains(conflict.code), filesInGit.contains(file(of: conflict)) { continue }
            // The text already says what to do with this file.
            if conflict.code == "blocked_file", obstacle?.contains(file(of: conflict)) == true { continue }
            // In a repo that MCPScope only watches, every server is reached directly.
            if conflict.code == "direct_url_bypassing_broker", row?.isReadOnly == true || handled.contains(Self.server(conflict)) { continue }
            let same = conflicts(conflict.code).filter { $0.server == conflict.server }
            let note = words(for: conflict, agents: Self.agents(same), place: place(of: same))
            if !notes.contains(note) { notes.append(note) }
        }
        return notes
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
        case "codex_missing_trust_row":
            return "Codex does not trust this folder yet, so it ignores its settings. Open the folder once in Codex and accept."
        case "blocked_file": // The message starts with the whole path.
            return conflict.message.replacingOccurrences(of: (repo.root as NSString).abbreviatingWithTildeInPath + "/", with: "")
        default: return Self.inApp(conflict.message)
        }
    }

    /// "here", "in web-app-login", or both.
    private func place(of conflicts: [ShadowConflict]) -> String {
        let places = conflicts.map { $0.repoConfigPath.flatMap(worktree) }, worktrees = Set(places.compactMap { $0 }).sorted()
        return [places.contains(nil) ? "here" : nil, worktrees.isEmpty ? nil : "in " + worktrees.inWords].compactMap { $0 }.joined(separator: " and ")
    }

    private func file(of conflict: ShadowConflict) -> String { file(at: conflict.repoConfigPath ?? conflict.globalConfigPath ?? "") }

    /// The path of a config file, seen from the repo.
    private func file(at path: String) -> String {
        path.hasPrefix(repo.root + "/") ? String(path.dropFirst(repo.root.count + 1)) : (path as NSString).abbreviatingWithTildeInPath
    }

    private func conflicts(_ code: String) -> [ShadowConflict] { repo.audit?.conflicts.filter { $0.code == code } ?? [] }

    private static func server(_ conflict: ShadowConflict) -> String { conflict.matchedServer ?? conflict.server ?? "" }
    private static func servers(_ conflicts: [ShadowConflict]) -> [String] { Set(conflicts.map(server)).sorted() }
    private static func agents(_ conflicts: [ShadowConflict]) -> String { Set(conflicts.map { Agent.name(of: $0.vendor) }).sorted().inWords }

    // MARK: Buttons

    /// The button that connects the repo. Nil when that would change nothing or is not possible.
    public var button: String? {
        guard canConnect else { return nil }
        guard let row else { return repo.options.readOnly ? "Connect Read Only" : removesCopies ? "Connect…" : "Connect" }
        switch (row.isReadOnly, repo.options.readOnly) {
        case (true, true): return nil
        case (true, false): return removesCopies ? "Connect Fully…" : "Connect Fully"
        case (false, true): return "Make Read Only…"
        case (false, false): return removesCopies ? "Connect Again…" : "Connect Again"
        }
    }

    /// Whether that button is the next step. A connected repo without any news needs none.
    public var isWorthwhile: Bool {
        guard !isBlocked, repo.isInGit else { return false }
        guard let row else { return true }
        // It is connected in another way since the last check. The choices are about the way before.
        guard row.vendors == repo.row?.vendors else { return false }
        return needsRepair || removesCopies || row.isReadOnly != repo.options.readOnly
            || !row.isReadOnly && Set(row.vendors) != Set(repo.agents)
    }

    /// Connecting also changes the global settings of the agents, so there is a question first.
    private var removesCopies: Bool { !repo.options.readOnly && repo.options.removesGlobalEntries && removal != nil }

    /// Whether to show the review without being asked.
    public var isOpen: Bool { row == nil || isWorthwhile }

    /// The button that opens the page of a connected repo. A long name does not fit, and it stands above the button.
    public var openButton: String? {
        row.map { $0.slug.count > 24 ? "Open Repository" : "Open \($0.slug)" }
    }

    /// The button that opens the review of a connected repo. Outside Git there is nothing to choose.
    public var reviewButton: String? {
        guard let row, repo.isInGit else { return nil }
        return row.isReadOnly ? "Connect Fully…" : "Connect Again…"
    }

    /// What the button of the review does with files.
    public func effect(dataFolder: String) -> String {
        guard repo.options.readOnly else {
            func names(_ agents: [String]) -> String { agents.map(Agent.name(of:)).inWords }
            // Next to a .mcp.json in Git, Claude Code gets its servers somewhere else. The option for that says where.
            let writes = repo.agents.filter { $0 != "claude" || !repo.offersOwnClaudeSettings }
            let leaves = row?.vendors.filter { !repo.agents.contains($0) } ?? []
            return "MCPScope makes a backup first. "
                + (writes.isEmpty ? "" : "Then it writes small config files for \(names(writes)) in this repository and its worktrees. "
                    + "Git ignores them. ")
                + (leaves.isEmpty ? "" : "It removes its entries for \(names(leaves)). ")
                + "The settings themselves stay in \(dataFolder)."
        }
        switch row?.isReadOnly {
        case nil where !repo.isInGit: return "Without Git, MCPScope can only show the servers here. It changes no file."
        case nil: return "You can connect it fully at any time later."
        case false?: return "The config files stay, but MCPScope stops updating them."
        case true?: return "Turn off Read only to connect it fully."
        }
    }
}

extension FoundRepo.Part {
    /// The path below the repo, or only the name of a worktree that is somewhere else.
    func name(in repo: FoundRepo) -> String {
        !isWorktree && path.hasPrefix(repo.root + "/") ? String(path.dropFirst(repo.root.count + 1)) : (path as NSString).lastPathComponent
    }
}

extension FolderScan {
    /// The folder can hold more repositories than the scan has found. False when the user has chosen a single one.
    public var canHoldMore: Bool {
        guard repos.count == 1 else { return true }
        return chosenPart == nil && URL(fileURLWithPath: repos[0].root).resolvingSymlinksInPath().path != folder.resolvingSymlinksInPath().path
    }

    /// Where the user can give access to a folder that MCPScope could not read. Nil when the errors are about something else.
    public static func wayToAllow(_ errors: [String]) -> String? {
        // macOS says this about a place that it protects from apps, such as Documents.
        if errors.contains(where: { $0.contains("operation not permitted") }) {
            return "macOS does not let MCPScope in. Allow it in System Settings > Privacy & Security > Files and Folders."
        }
        guard errors.contains(where: { $0.contains("permission denied") }) else { return nil }
        return "You have no permission to read it. In the Finder, choose File > Get Info and change Sharing & Permissions."
    }

    /// Why the review is about another folder than the chosen one. Nil when it is the same.
    public func choiceNote(for review: ConnectReview) -> String? {
        let repo = review.repo
        guard let part = chosenPart, repo.root == repos.first?.root else { return nil }
        let name = part.name(in: repo)
        guard part.isWorktree else {
            return "You chose \(name), which is a folder in \(repo.name). MCPScope connects the whole repository."
        }
        // MCPScope writes no files into a repo that is connected read only.
        return review.row?.isReadOnly == false
            ? "You chose \(name), a worktree of \(repo.name). MCPScope already keeps it up to date, so you do not need to connect it."
            : "You chose \(name), a worktree of \(repo.name). MCPScope connects the whole repository with all its worktrees."
    }
}
