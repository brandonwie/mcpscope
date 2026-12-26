import Foundation
import MCPScopeCore

/// What the Connect page says about a found repo before the user connects it. `FoundRepo` has the facts.
public struct ConnectReview: Equatable, Sendable {
    public let repo: FoundRepo
    /// The repo in the list of connected ones. Nil for a new repo.
    public let row: RepoRow?
    let takenNames: Set<String>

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
        return isBlocked || isTroubled ? .problem : row == nil ? nil : .fine
    }

    /// Something is wrong in a connected repo. Health and a connection test say so too.
    private var isTroubled: Bool { needsRepair || hasCopiesInUse || !troubles.isEmpty }

    /// What the folder is, in a few words.
    public var title: String {
        if repo.checkError != nil { return "Could not be checked" }
        if row?.isReadOnly == true { return "Connected read only" }
        if !repo.isInGit {
            guard repo.audit?.gitProblem != nil else { return "Not a Git repository" }
            return row == nil ? "Cannot be connected yet" : "Connected, with a problem"
        }
        if row != nil { return obstacle != nil || isTroubled ? "Connected, with a problem" : "Connected" }
        if obstacle != nil { return "Cannot be connected yet" }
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
            return gitProblem ?? "MCPScope needs Git to keep its own files out of your commits. Choose a repository, or run \u{201C}git init\u{201D} "
                + "in this folder first."
        }
        if let obstacle { return obstacle }
        if let review = repo.worktreeReview {
            return repo.options.readOnly
                ? "This worktree shares the switches of \(review.owner). Connecting read only stops updates here."
                : "This worktree starts with the switches of \(review.owner). Changes to its switches then apply only here."
        }
        return row.map(text(of:)) ?? textOfNewRepo
    }

    /// Why this folder outside Git needs something else than `git init`. The button Choose does what a command of MCPScope would do.
    private var gitProblem: String? {
        guard let reason = repo.audit?.gitProblem else { return nil }
        guard repo.folderToUse != nil else { return reason.withoutBackticks }
        return reason.replacing(#/ with: `mcpscope adopt [^`]+`/#, with: "").withoutBackticks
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
            var facts: [String] = []
            if !row.servers.contains(where: \.enabled) { facts.append("None of its servers is on. Open it to turn some on.") }
            if repo.state == .overlapsGlobalConfig { facts.append(copies) }
            facts += troubles
            // Each fact has a repair of its own, so each one starts a line.
            return facts.isEmpty ? "The config files point to MCPScope. Test a server to be sure." : facts.joined(separator: "\n")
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
        } else if !lostAgents.isEmpty {
            let agents = lostAgents.map(Agent.name(of:)).inWords
            problem = "MCPScope can no longer change the settings of \(agents) here. Connect it again without \(lostAgents.count == 1 ? agents : "them")."
        } else {
            problem = "MCPScope can no longer change \(changedFiles.inWords). Connect it again to repair that."
        }
        return changedFiles.isEmpty ? problem
            : problem + " Your own changes in \(changedFiles.inWords) are replaced. The backup keeps them."
    }

    // MARK: Buttons

    /// The button that connects the repo. Nil when that would change nothing or is not possible.
    public var button: String? {
        guard canConnect else { return nil }
        if repo.worktreeReview != nil { return repo.options.readOnly ? "Connect Read Only…" : "Use Separate Switches…" }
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
            let target = repo.worktreeReview == nil ? "this repository and its worktrees" : "this worktree only"
            return "MCPScope makes a backup first. "
                + (writes.isEmpty ? "" : "Then it writes small config files for \(names(writes)) in \(target). "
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
