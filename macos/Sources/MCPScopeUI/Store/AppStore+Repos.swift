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
/// It is always a whole repository. MCPScope writes into the main folder and into every worktree, so nobody
/// can connect a subfolder or a single worktree.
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
    /// The repo in the list of connected ones, as it was at the last check.
    var row: RepoRow?
    /// Counts the checks after the scan. Only the newest one may change this repo.
    var checks = 0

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

// MARK: - Finding repos

extension AppStore {
    /// Opens the window at Connect, lets the user pick a folder and scans it.
    @discardableResult
    public func chooseFolder() -> Task<Void, Never> {
        show(.connect)
        return Task {
            guard let folder = await host?.chooseFolder(
                title: "Choose a Repository or a Folder with Repositories",
                message: "MCPScope looks for MCP config files in it. It changes nothing and runs no commands."
            ) else { return }
            await scan(folder: folder).value
        }
    }

    /// Looks for repos and MCP config files in a folder, for example one that the user dropped on the
    /// window. It only reads. The result is in `scan`. A new scan ends the one before it.
    @discardableResult
    public func scan(folder: URL) -> Task<Void, Never> {
        cancelScan()
        scannedFolder = folder
        // An old error is about another folder, or about an older try.
        scan.error = nil
        return load(\.scan) { [self] in
            guard folder.standardizedFileURL.path != NSHomeDirectory() else { throw HomeFolder() }
            do {
                return try await look(into: folder)
            } catch where describe(error).hasSuffix("no such file or directory") {
                // The settings of an agent can name a folder that is gone.
                throw MissingFolder()
            }
        }
    }

    /// Scans the folder that the user has dropped on the window, or the one that a link leads to. False when there is none, or
    /// more than one.
    public func scan(dropped items: [URL]) -> Bool {
        let folders = items.filter { (try? $0.resolvingSymlinksInPath().resourceValues(forKeys: [.isDirectoryKey]).isDirectory) == true }
        guard let folder = folders.first else { return false }
        guard folders.count == 1 else {
            post(.info, "Drop one folder, or the folder that holds them.")
            return false
        }
        scan(folder: folder)
        return true
    }

    private func look(into folder: URL) async throws -> FolderScan {
        // The scan names only folders with config files. The chosen folder can be a repo without any, and
        // that is the easiest one to connect. It can also be a part of a repo.
        async let chosen = backend.audit(repoPath: folder.path).repos.first
        let report = try await backend.scan(rootPath: folder.path, depth: 4)
        var found = Self.repos(with: report.configs), chosenPart: FoundRepo.Part?
        do {
            if let place = try await chosen, let gitRoot = place.gitRoot, !gitRoot.isEmpty {
                var main = Self.mainFolder(place.mainWorktree, gitRoot) ?? gitRoot
                if place.inManifest, place.repoPath == gitRoot, main != gitRoot {
                    // A worktree that is connected by itself is a repo of its own for MCPScope. Its files are the
                    // only reason why the scan names the main folder.
                    found.removeAll { $0.root == main }
                    main = gitRoot
                }
                let known = found.firstIndex { $0.root == main }.map { found.remove(at: $0) }
                found.insert(known ?? FoundRepo(root: main), at: 0)
                if main != place.repoPath { chosenPart = .init(path: place.repoPath, isWorktree: place.repoPath == gitRoot) }
            }
        } catch where !found.isEmpty {
            // Every repo gets its own check below, and shows when that fails. Without a repo this error is the result.
        }
        let repos = await checkAll(found)
        try Task.checkCancellation()
        return FolderScan(folder: folder, repos: repos, chosenPart: chosenPart, skippedFolders: report.skippedDirs,
                          warnings: report.warnings ?? [])
    }

    /// Stops a scan that takes too long. The last result stays.
    public func cancelScan() {
        cancelLoad(\.scan)
    }

    private struct HomeFolder: LocalizedError {
        var errorDescription: String? {
            "This is your home folder. MCPScope does not search all of it, because macOS would ask you for access to "
                + "many places. Choose the folder of a repository, or one that holds your repositories."
        }
    }

    private struct MissingFolder: LocalizedError {
        var errorDescription: String? { "This folder is not there any more." }
    }

    private struct NoAudit: LocalizedError {
        var errorDescription: String? { "MCPScope could not check this folder." }
    }

    /// The folder to connect. Nil outside Git, and when an older CLI does not say it.
    private static func mainFolder(_ mainWorktree: String?, _ gitRoot: String?) -> String? {
        [mainWorktree, gitRoot].compactMap { $0 }.first { !$0.isEmpty }
    }

    /// The repositories that hold these config files, by path.
    private static func repos(with configs: [DiscoveredConfig]) -> [FoundRepo] {
        var repos: [String: FoundRepo] = [:]
        for config in configs where !config.repoRoot.isEmpty {
            let main = mainFolder(config.mainWorktree, config.gitRoot) ?? config.repoRoot
            let part = FoundRepo.Part(path: config.repoRoot, isWorktree: config.repoRoot == config.gitRoot)
            var repo = repos[main] ?? FoundRepo(root: main)
            repo.isInGit = config.gitRoot != ""
            if part.path != main, !repo.parts.contains(part) { repo.parts.append(part) }
            repos[main] = repo
        }
        return repos.values.sorted { $0.root < $1.root }.map { repo in
            var repo = repo
            repo.parts.sort { $0.path < $1.path }
            return repo
        }
    }

    /// Four at a time: each check runs Git several times, and a folder can hold many repos.
    private func checkAll(_ repos: [FoundRepo]) async -> [FoundRepo] {
        await withTaskGroup(of: (Int, FoundRepo).self) { group in
            var checked = repos, waiting = repos.indices.makeIterator()
            func checkNext() {
                guard let index = waiting.next() else { return }
                group.addTask { (index, await self.check(repos[index])) }
            }
            for _ in 0..<4 { checkNext() }
            for await (index, repo) in group {
                checked[index] = repo
                checkNext()
            }
            return checked
        }
    }

    /// Reads the current state of a repo, and finds out what connecting it would do.
    private func check(_ old: FoundRepo) async -> FoundRepo {
        var repo = old
        (repo.audit, repo.checkError, repo.plan, repo.refusal, repo.blockedFiles, repo.refusedClaudeFile) = (nil, nil, nil, nil, [], nil)
        do {
            guard let audit = try await backend.audit(repoPath: repo.root).repos.first else { throw NoAudit() }
            repo.audit = audit
            repo.isInGit = audit.gitRoot.map { !$0.isEmpty } ?? repo.isInGit
            repo.row = repo.connectedSlug.flatMap(self.repo)
        } catch {
            repo.checkError = describe(error)
            return repo
        }
        // Nobody can have chosen anything before the first answer, or while there was no choice.
        let isFirstLook = old.audit == nil || old.isInGit != repo.isInGit
        if isFirstLook {
            repo.options = firstOptions(for: repo)
        } else if let row = repo.row, row.vendors != old.row?.vendors {
            // It is connected in another way now, for example after Undo. The older choices were made for the way before.
            repo.options = ConnectOptions(readOnly: row.isReadOnly, usesOwnClaudeSettings: old.options.usesOwnClaudeSettings,
                                          agents: row.isReadOnly ? old.options.agents : row.vendors)
        }
        // Outside Git there may be something to look at, but nothing to change.
        guard repo.isInGit || !repo.files.isEmpty else { return repo }
        return await plan(repo, after: old, isFirstLook: isFirstLook)
    }

    /// Finds out what connecting a repo with its options would do.
    private func plan(_ checked: FoundRepo, after old: FoundRepo, isFirstLook: Bool) async -> FoundRepo {
        var repo = checked
        // The files of a folder that somebody has moved or copied still lead to its old entry. The agents of that entry
        // are the first choice here too, and only the CLI knows them.
        let hasOldEntry = isFirstLook && repo.row == nil && repo.files.contains { !$0.gitTracked && $0.servers.contains(where: \.routesThroughProxy) }
        // The CLI takes no agent for "those from before" or for "all of them". Here it means that the user has to choose one,
        // and until then everything else about the plan stays true.
        guard hasOldEntry || !repo.lacksAgents else {
            repo.plan = old.plan
            return repo
        }
        do {
            let plan = try await adopt(repo, agents: hasOldEntry ? [] : repo.agents, dryRun: true)
            if hasOldEntry, let agents = plan.agents, !agents.isEmpty {
                repo.options = ConnectOptions(usesOwnClaudeSettings: repo.options.usesOwnClaudeSettings,
                                              agents: agents + (plan.skippedAgents ?? []).map(\.agent))
            }
            repo.plan = plan
        } catch let blocked as BlockedFiles where repo.refusedClaudeFile == nil && blocked.files.contains(where: \.offersOwnClaudeSettings) {
            repo.refusedClaudeFile = blocked.files.first(where: \.offersOwnClaudeSettings)
            // Claude Code is the agent that most people use, so the other way is the first choice. Then the user decides.
            if old.refusedClaudeFile == nil { repo.options.usesOwnClaudeSettings = true }
            return await plan(repo, after: old, isFirstLook: isFirstLook)
        } catch {
            repo.refusal = describe(error)
            repo.blockedFiles = (error as? BlockedFiles)?.files ?? []
        }
        return repo
    }

    /// Connecting again keeps the choices. For a new repo read only is the safe start when another tool writes
    /// the files, and the only way outside Git. One that is connected read only can only be connected fully.
    private func firstOptions(for repo: FoundRepo) -> ConnectOptions {
        ConnectOptions(readOnly: !repo.isInGit || repo.isManagedByOtherTool && repo.row == nil,
                       usesOwnClaudeSettings: repo.offersOwnClaudeSettings,
                       agents: repo.row.flatMap { $0.isReadOnly ? nil : $0.vendors } ?? Agent.connectable)
    }

    subscript(found root: String) -> FoundRepo? {
        get { scan.value?.repos.first { $0.root == root } }
        set {
            guard let newValue, let index = scan.value?.repos.firstIndex(where: { $0.root == root }) else { return }
            scan.value?.repos[index] = newValue
        }
    }

    /// Changes how a found repo would be connected, and finds out what that does.
    @discardableResult
    public func setOptions(_ options: ConnectOptions, of repo: FoundRepo) -> Task<Void, Never> {
        guard let old = self[found: repo.root], old.options != options else { return Task {} }
        self[found: repo.root]?.options = options
        return Task { await checkAgain(repo.root) }
    }

    /// Reads one found repo again, for example after the user has repaired something in it. The choices of the
    /// user stay.
    @discardableResult
    public func checkAgain(_ repo: FoundRepo) -> Task<Void, Never> {
        change(.repo(repo.root), failure: "Could not check \(repo.name)") { [self] in await checkAgain(repo.root) }
    }

    /// Reads the found repos again that are connected in another way than before. That happens on the page of a repo and
    /// in the Terminal.
    func checkChangedRepos() async {
        // The page that asks for this can go away. A check that ends halfway would look like one that has failed.
        await Task {
            // A change of the app itself looks at the repo when it is done.
            for found in scan.value?.repos ?? [] where !isPending(.repo(found.root)) {
                let now = repos.first { $0.fullPath == found.root } ?? found.connectedSlug.flatMap(repo)
                if now?.vendors != found.row?.vendors { await checkAgain(found.root) }
            }
        }.value
    }

    /// Reads all found repos again after a change to the catalog or to the global settings. All of them share those, so
    /// what the page says about any of them can be old, and connecting it would fail.
    func checkFoundRepos(except done: String? = nil) async {
        let roots = (scan.value?.repos ?? []).map(\.root).filter { $0 != done }
        await withTaskGroup(of: Void.self) { group in
            for (index, root) in roots.enumerated() {
                // Four at a time, like a scan.
                if index >= 4 { await group.next() }
                group.addTask { await self.checkAgain(root) }
            }
        }
    }

    func checkAgain(_ root: String) async {
        self[found: root]?.checks += 1
        guard let repo = self[found: root] else { return }
        let checked = await check(repo)
        // A later check knows more: the user has changed an option, or a change has finished.
        if self[found: root]?.checks == repo.checks { self[found: root] = checked }
    }
}

// MARK: - Connecting and disconnecting

extension AppStore {
    /// Connects a found repo with its `options`. MCPScope backs up its config files first, and the notice
    /// offers Undo.
    ///
    /// Two things can come up on the way, and the store handles both:
    ///
    /// - The change has an effect outside of the repo, such as removing a server from a global config.
    ///   Then a question names each effect, and nothing changes before the user accepts.
    /// - The config files changed after the scan. Then the store checks the repo again, updates it in
    ///   `scan` and asks the user to review it once more. It never connects files that the user has not seen.
    @discardableResult
    public func connect(_ repo: FoundRepo) -> Task<Void, Never> {
        // It uses up the plan of the scan, so a second click could only fail.
        guard repo.canConnect, !isPending(.repo(repo.root)) else { return Task {} }
        return connect(repo, accepted: [])
    }

    @discardableResult
    private func connect(_ repo: FoundRepo, accepted: [String]) -> Task<Void, Never> {
        let item = PendingItem.repo(repo.root)
        return change(item, failure: "Could not connect \(repo.name)") { [self] in
            var isDryRun = true
            do {
                let risks = try await adopt(repo, dryRun: true).risks ?? []
                guard risks.allSatisfy({ accepted.contains($0.code) }) else {
                    let question = ConnectQuestion(about: risks, in: repo)
                    ask(question.title, question.message, button: question.button, isDestructive: question.isDestructive,
                        about: item) { [self] in
                        connect(repo, accepted: risks.map(\.code))
                    }
                    return
                }
                isDryRun = false
                let result = try await adopt(repo, confirm: accepted, dryRun: false)
                // The list of connected repos comes first. The other way round, the found repo would say for a
                // moment that it is connected, and nobody would know how.
                await reload().value
                postConnected(result, item)
                self[found: repo.root]?.options.removesGlobalEntries = false
                await checkAgain(repo.root)
                if imports.value != nil { loadImports() }
                Task { await checkFoundRepos(except: repo.root) }
            } catch {
                // An old plan can never succeed again.
                await checkAgain(repo.root)
                // The dry run changes nothing, so somebody else has changed the files, no matter how the CLI says it. After the
                // real run only the CLI knows what has happened to them.
                guard isDryRun, let now = self[found: repo.root]?.audit, now.planSHA256 != repo.audit?.planSHA256 else { throw error }
                post(.warning, "The MCP settings of \(repo.name) changed since you looked.",
                     detail: "Here is the current state. Please check it and confirm again.", about: item)
            }
        }
    }

    private func adopt(_ repo: FoundRepo, agents: [String]? = nil, confirm: [String] = [], dryRun: Bool) async throws -> AdoptResult {
        let options = repo.options, writes = !options.readOnly
        return try await backend.adopt(
            repoPath: repo.root, agents: writes ? agents ?? repo.agents : [], fromConfig: nil, planSHA: repo.audit?.planSHA256,
            claudeLocalFallback: writes && options.usesOwnClaudeSettings && repo.needsOwnClaudeSettings,
            // The user has seen the files that MCPScope takes over.
            takeoverForeign: writes, pruneGlobal: writes && options.removesGlobalEntries && !repo.removableEntries.isEmpty,
            shadowOnly: options.readOnly, confirm: confirm, dryRun: dryRun
        )
    }

    private func postConnected(_ result: AdoptResult, _ item: PendingItem) {
        guard result.mode != "track_only" else {
            post(.success, "\(result.slug) is connected read only.", detail: "MCPScope changed no file in it.", about: item,
                 backupID: result.backupID)
            return
        }
        // The result names only the servers that are new in this repo.
        let count = repo(result.slug).map { row in row.servers.filter { $0.enabled && hasSwitch($0, in: row) }.count } ?? result.adoptedServers.count
        let direct = result.preservedDirect?.count ?? 0, left = result.leftFiles ?? []
        let lines = (direct == 0 ? [] : ["\(direct) \(direct == 1 ? "server stays" : "servers stay") as before."]) + left.map { $0.line() }
        post(left.isEmpty ? .success : .warning, "\(result.slug) is connected. " + (count == 0 ? "None of its servers is on yet."
                 : "\(count) \(count == 1 ? "server goes" : "servers go") through MCPScope."),
             detail: noticeDetail(lines), about: item, backupID: result.backupID)
    }

    /// Asks if MCPScope should forget this repo.
    ///
    /// - Parameter removingFiles: Also deletes what MCPScope wrote in the repo and its worktrees. Without
    ///   it the files stay, but their servers stop working. Has no effect on a read-only repo.
    public func askToDisconnect(_ slug: String, removingFiles: Bool) {
        let isReadOnly = repo(slug)?.isReadOnly ?? false
        let message: String
        if repo(slug)?.isMissing == true {
            message = "MCPScope forgets this repository. Its folder is not there any more."
        } else if isReadOnly {
            message = "MCPScope forgets this repository. No file in it changes."
        } else if removingFiles {
            message = "MCPScope makes a backup first. Then it deletes the entries that it wrote in this repository and its worktrees. "
                + "Servers that it replaced do not come back. To get those, restore the backup from the time when you connected it."
        } else {
            message = "The config files stay in the repository, but their MCPScope servers stop working until you connect it again."
        }
        let removesFiles = removingFiles && !isReadOnly
        ask(removesFiles ? "Disconnect \(slug) and remove its MCPScope files?" : "Disconnect \(slug)?", message,
            button: removesFiles ? "Disconnect and Remove" : "Disconnect", isDestructive: true, about: .repo(slug)) { [self] in
            change(.repo(slug), failure: "Could not disconnect \(slug)") { [self] in
                let result = try await backend.removeRepo(slug: slug, clean: removesFiles)
                connectionTests = connectionTests.filter { $0.key.repo != slug }
                if preferences.lastOpenedRepo == slug { preferences.lastOpenedRepo = nil }
                if route == .repos(slug) { route = .repos() }
                post(result.left?.isEmpty == false ? .warning : .success, "\(slug) is disconnected.", detail: noticeDetail(result.lines),
                     about: .repo(slug), backupID: result.backupID)
                if let root = scan.value?.repos.first(where: { $0.connectedSlug == slug })?.root { await checkAgain(root) }
                if imports.value != nil { loadImports() }
            }
        }
    }
}
