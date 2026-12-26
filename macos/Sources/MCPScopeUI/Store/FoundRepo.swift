import Foundation
import MCPScopeCore

/// The repos in one folder that the user chose, with what connecting each of them would mean.
public struct FolderScan: Equatable, Sendable {
    public let folder: URL
    /// The repo that holds the chosen folder first, then the others by path. Empty when the folder is in no
    /// repo and holds no MCP config.
    public internal(set) var repos: [FoundRepo]
    /// The chosen folder, when it is only a part of the first repo.
    public let chosenPart: FoundRepo.Part?
    /// Protected and build folders that the scan did not open.
    public let skippedFolders: Int
    /// Folders that could not be read, and why.
    public let warnings: [String]
}

/// A repo that was found in a folder. Connect it with `AppStore.connect(_:)`.
///
/// A scan normally selects the main folder. A worktree can also be reviewed on its own from its owner's page.
public struct FoundRepo: Equatable, Identifiable, Sendable {
    public enum State: Equatable, Sendable {
        /// No MCP config yet.
        case clean
        /// It has its own MCP config files. They are backed up before MCPScope changes them.
        case hasOwnConfig
        /// Like `hasOwnConfig`, and a global config of an agent names the same servers.
        case overlapsGlobalConfig
        /// Another tool writes the config files of this repo and can write them again.
        case managedByOtherTool
        /// The config files are in Git. MCPScope does not change files that a team shares.
        case trackedInGit
        /// The config files point at MCPScope already.
        case usesMCPScope
    }

    /// A worktree or a subfolder of a repo.
    public struct Part: Hashable, Sendable {
        public let path: String
        public let isWorktree: Bool
    }

    public var id: String { root }
    public let root: String
    /// Only set when the user explicitly asks to give an inherited worktree its own switches.
    struct WorktreeReview: Equatable, Sendable {
        let owner: String
        let ownerPath: String

        func includes(_ path: String, in row: RepoRow) -> Bool {
            row.slug == owner && row.fullPath == ownerPath && !row.isMissing && !row.isReadOnly
                && row.worktrees.contains { $0.path == path && $0.owner == owner }
        }
    }
    var worktreeReview: WorktreeReview?
    public var name: String { URL(fileURLWithPath: root).lastPathComponent }
    /// False for a folder outside Git. MCPScope connects it only read only.
    public internal(set) var isInGit = true
    /// The parts that have config files of their own, by path.
    public internal(set) var parts: [Part] = []
    /// What MCPScope found out. Its `conflicts` have the details. Nil when the check failed, see
    /// `checkError`.
    public internal(set) var audit: RepoAudit?
    public internal(set) var checkError: String?
    /// How the user wants to connect it. Change it with `AppStore.setOptions(_:of:)`.
    public internal(set) var options = ConnectOptions()
    /// What connecting it with these options does: the answer to a dry run. Nil when that is not possible, and
    /// then `refusal` says why.
    public internal(set) var plan: AdoptResult?
    public internal(set) var refusal: String?
    /// The files that MCPScope may not write, when they are the reason for `refusal`.
    public internal(set) var blockedFiles: [FileNote] = []
    /// The .mcp.json that MCPScope may not write, because Git shares it or would see the access token in it. Claude Code
    /// can get its servers from the user's own settings then. Only a dry run without that choice finds it.
    public internal(set) var refusedClaudeFile: FileNote?
    /// The worktree to connect in the place of a bare repository.
    public internal(set) var folderToUse: String?
    /// The repo in the list of connected ones, as it was at the last check.
    var row: RepoRow?
    /// The ID of the newest check after the scan. Only that one may change this repo.
    var newestCheck = 0
    /// A check runs, so `plan` can be the answer to older options. Nobody should connect the repo with it.
    public internal(set) var isBeingChecked = false

    init(root: String) { self.root = root }

    public var state: State {
        switch audit?.migrationState {
        case "clean": return .clean
        case "shadowed": return .overlapsGlobalConfig
        case "foreign_managed": return .managedByOtherTool
        case "tracked_only": return .trackedInGit
        case "proxied": return .usesMCPScope
        default: return .hasOwnConfig
        }
    }
    /// The slug under which this repo is connected, or nil. Connect it again to change between read only
    /// and normal.
    public var connectedSlug: String? { audit?.inManifest == true ? audit?.slug : nil }

    /// Whether there is something to connect. Nobody should connect what they could not look at.
    public var canConnect: Bool { plan != nil && !lacksAgents }
    /// MCPScope has to leave out every chosen agent. Without one it can only connect the repo read only.
    public var lacksAgents: Bool { !options.readOnly && agents.isEmpty }
    /// The MCP config files in the folder itself, without the ones in worktrees and in global configs.
    public var files: [AuditSource] { audit?.sources.filter { $0.scope == "repo" } ?? [] }
    /// B3 writes config files here. That can be true together with any `state`.
    public var isManagedByOtherTool: Bool {
        state == .managedByOtherTool || audit?.conflicts.contains { $0.code == "foreign_managed_stub" } == true
    }

    /// The files that MCPScope writes, by agent and seen from the folder. It never changes any other file.
    private static let ownFiles = ["claude": ".mcp.json", "codex": ".codex/config.toml", "opencode": ".opencode/opencode.json",
                                   "agy": ".agents/plugins/mcpscope-repo/mcp_config.json"]

    private func ownFile(of agent: String) -> AuditSource? {
        Self.ownFiles[agent].flatMap { own in files.first { $0.configPath == root + "/" + own } }
    }

    /// The file of this agent that MCPScope does not write, because Git shares it or would see the access token in it.
    /// So MCPScope leaves the agent out.
    public func fileInGit(of agent: String) -> FileNote? {
        if let file = ownFile(of: agent), file.gitTracked {
            return FileNote(agent: agent, path: file.configPath, reason: "Git tracks this file, so MCPScope does not change it")
        }
        // Only the dry run knows a rule in .gitignore, a folder that is a link in Git, and a file in Git that is missing now.
        return agent == "claude" ? refusedClaudeFile : plan?.skippedAgents?.first { $0.agent == agent }
    }

    /// Whether a chosen agent goes to this server directly in a file that MCPScope writes. Connecting repairs that.
    func canRedirect(_ server: String) -> Bool {
        func has(_ file: AuditSource, throughMCPScope: Bool) -> Bool {
            file.servers.contains { $0.name == server && $0.routesThroughProxy == throughMCPScope && $0.disabled != true }
        }
        // Claude Code prefers the entry in its own settings, so the one in .mcp.json does not count then.
        let isCovered = audit?.sources.contains { $0.scope == "claude_project" && has($0, throughMCPScope: true) } == true
        return agents.contains { agent in
            ownFile(of: agent).map { !$0.gitTracked && has($0, throughMCPScope: false) } == true && !(agent == "claude" && isCovered)
        }
    }

    /// Whether to show the option `usesOwnClaudeSettings`.
    public var offersOwnClaudeSettings: Bool { fileInGit(of: "claude") != nil }
    /// Whether the command needs that option. A connected repo can have the choice already, and only a dry run without
    /// the option says so.
    var needsOwnClaudeSettings: Bool { refusedClaudeFile != nil || row == nil && offersOwnClaudeSettings }
    /// The chosen agents without those that MCPScope has to leave out.
    public var agents: [String] {
        options.agents.filter { fileInGit(of: $0) == nil || $0 == "claude" && options.usesOwnClaudeSettings }
    }
    /// The entries in the global settings that MCPScope can remove: those of a chosen agent, for a server that this
    /// agent gets from MCPScope here.
    public var removableEntries: [ShadowConflict] {
        let handled = (row?.servers.map(\.name) ?? []) + (plan?.adoptedServers ?? []), chosen = agents
        return audit?.conflicts.filter { conflict in
            ["global_direct_shadows_or_duplicates", "claude_project_entry_shadows"].contains(conflict.code)
                && chosen.contains(conflict.vendor) && handled.contains(conflict.matchedServer ?? conflict.server ?? "")
        } ?? []
    }
}

/// How to connect a repo.
public struct ConnectOptions: Equatable, Sendable {
    /// MCPScope only watches the repo and changes no file in it.
    public var readOnly: Bool
    /// Also removes the same servers from the global configs of the agents, after a backup. Repos that
    /// MCPScope does not manage lose them too, so the store asks again.
    public var removesGlobalEntries: Bool
    /// Leaves a `.mcp.json` alone that Git shares or would see, and writes to the user's own Claude Code settings
    /// instead. Without it Claude Code does not get the servers there.
    public var usesOwnClaudeSettings: Bool
    /// The agents that get the servers, as IDs of `Agent.connectable`.
    public var agents: [String]

    public init(readOnly: Bool = false, removesGlobalEntries: Bool = false, usesOwnClaudeSettings: Bool = false,
                agents: [String] = Agent.connectable) {
        self.readOnly = readOnly
        self.removesGlobalEntries = removesGlobalEntries
        self.usesOwnClaudeSettings = usesOwnClaudeSettings
        self.agents = Self.inOrder(agents)
    }

    public mutating func setAgent(_ id: String, on: Bool) {
        agents = Self.inOrder(agents.filter { $0 != id } + (on ? [id] : []))
    }

    /// The usual order of the agents. One that only a newer version knows stays, at the end.
    private static func inOrder(_ agents: [String]) -> [String] {
        Agent.connectable.filter(agents.contains) + agents.filter { !Agent.connectable.contains($0) }
    }
}

extension RepoAudit {
    /// What is wrong with a folder outside Git where `git init` would not help: it is a bare repository, or a worktree whose
    /// repository was moved.
    var gitProblem: String? {
        gitRoot?.isEmpty == true && !explanation.isEmpty && !explanation.contains("`git init`") ? explanation : nil
    }
}
