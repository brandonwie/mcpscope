import Foundation
import MCPScopeCore

// Finding repos in a folder, and what connecting each of them would do.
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
            guard !Self.isHome(folder) else { throw HomeFolder() }
            do {
                return try await look(into: folder)
            } catch where describe(error).hasSuffix("no such file or directory") {
                // The settings of an agent can name a folder that is gone.
                throw MissingFolder()
            }
        }
    }

    /// This choice is the one exception to a scan's usual preference for the main folder.
    /// Never search below the worktree or substitute another folder, even on retry.
    @discardableResult
    package func reviewWorktree(_ worktree: Worktree, in repo: RepoRow) -> Task<Void, Never> {
        let path = worktree.path, review = FoundRepo.WorktreeReview(owner: repo.slug, ownerPath: repo.fullPath)
        guard !repo.slug.isEmpty, worktree.owner == repo.slug, path.hasPrefix("/"), path != repo.fullPath,
              review.includes(path, in: repo), let current = self.repo(repo.slug), review.includes(path, in: current) else {
            post(.warning, WorktreeChanged().localizedDescription)
            return Task {}
        }
        guard show(.connect) else { return Task {} }
        cancelScan()
        let folder = URL(fileURLWithPath: path)
        scannedFolder = folder
        scan.value = nil
        scan.error = nil
        return load(\.scan) { [self] in
            var found = FoundRepo(root: path)
            found.worktreeReview = review
            let checked = try await settled { await check(found) }
            return FolderScan(folder: folder, repos: [checked], chosenPart: nil, skippedFolders: 0, warnings: [])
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
            let place = try await chosen
            if let place, let gitRoot = place.gitRoot, !gitRoot.isEmpty {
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
            } else if let place, place.gitProblem != nil, !found.contains(where: { $0.root == place.repoPath }) {
                // The user has chosen a repository, but one that nobody can connect like this. The review says what helps.
                found.insert(FoundRepo(root: place.repoPath), at: 0)
            }
        } catch where !found.isEmpty {
            // Every repo gets its own check below, and shows when that fails. Without a repo this error is the result.
        }
        let repos = try await settled { await checkAll(found) }
        try Task.checkCancellation()
        return FolderScan(folder: folder, repos: repos, chosenPart: chosenPart, skippedFolders: report.skippedDirs,
                          warnings: report.warnings ?? [])
    }

    /// Stops a scan that takes too long. The last result stays.
    public func cancelScan() {
        cancelLoad(\.scan)
    }

    /// Also a link to it, which leads to the same place.
    static func isHome(_ folder: URL) -> Bool {
        folder.resolvingSymlinksInPath().path == URL(fileURLWithPath: NSHomeDirectory()).resolvingSymlinksInPath().path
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

    struct WorktreeChanged: LocalizedError {
        var errorDescription: String? { "MCPScope could not verify this worktree. Refresh the repository and choose the worktree again." }
    }

    /// Ownership can change while the review or its confirmation is open. A bare repository's
    /// first connected worktree can own the others, so Git's main folder alone cannot tell us.
    func checkedAudit(for repo: FoundRepo) async throws -> RepoAudit {
        if let review = repo.worktreeReview {
            let rows = try await backend.status().repos
            guard rows.contains(where: { review.includes(repo.root, in: $0) }),
                  !rows.contains(where: { $0.fullPath == repo.root }) else { throw WorktreeChanged() }
        }
        let audits = try await backend.audit(repoPath: repo.root).repos
        guard let audit = audits.first else { throw NoAudit() }
        if let review = repo.worktreeReview {
            guard audits.count == 1, audit.repoPath == repo.root, audit.gitRoot == repo.root,
                  !audit.inManifest, audit.worktreeOf == review.owner, !audit.planSHA256.isEmpty,
                  !audit.sources.contains(where: { $0.scope == "worktree" }) else { throw WorktreeChanged() }
        }
        return audit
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
                group.addTaskUnlessCancelled { (index, await self.check(repos[index])) }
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
        repo.folderToUse = nil
        do {
            let audit = try await checkedAudit(for: repo)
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
        if repo.audit?.gitProblem?.contains("`mcpscope adopt ") == true {
            repo.folderToUse = await folderToUse(insteadOf: repo)
        }
        // Outside Git there may be something to look at, but nothing to change.
        guard repo.isInGit || !repo.files.isEmpty else { return repo }
        return await plan(repo, after: old, isFirstLook: isFirstLook)
    }

    /// The worktree that the tool names when somebody tries to connect a bare repository.
    private func folderToUse(insteadOf bare: FoundRepo) async -> String? {
        var repo = bare
        repo.options.readOnly = false
        do {
            _ = try await adopt(repo, dryRun: true)
            return nil
        } catch {
            return (error as? WrongFolder)?.folderToUse
        }
    }

    /// Finds out what connecting a repo with its options would do.
    private func plan(_ checked: FoundRepo, after old: FoundRepo, isFirstLook: Bool) async -> FoundRepo {
        var repo = checked
        // The files of a folder that somebody has moved or copied still lead to its old entry. The agents of that entry
        // are the first choice here too, and only the CLI knows them.
        let hasOldEntry = isFirstLook && repo.row == nil && (repo.worktreeReview != nil
            || repo.files.contains { !$0.gitTracked && $0.servers.contains(where: \.routesThroughProxy) })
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
        } catch let blocked as BlockedFiles where !Task.isCancelled && repo.refusedClaudeFile == nil
            && blocked.files.contains(where: \.offersOwnClaudeSettings) {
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
                       agents: repo.row.flatMap { $0.isReadOnly ? nil : $0.vendors }
                           ?? repo.worktreeReview.flatMap { self.repo($0.owner)?.vendors } ?? Agent.connectable)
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
        expireFoundRepo(repo.root)
        return Task { await checkAgain(repo.root) }
    }

    /// Reads one found repo again, for example after the user has repaired something in it. The choices of the
    /// user stay.
    @discardableResult
    public func checkAgain(_ repo: FoundRepo) -> Task<Void, Never> {
        change(.repo(repo.root), failure: "Could not check \(repo.name)") { [self] in await checkAgain(repo.root) }
    }

    /// Reads the found repos again that are connected in another way than before, or that Codex can trust by now. That
    /// happens on the page of a repo, in the Terminal and in Codex.
    package func checkChangedRepos() async {
        // The page that asks for this can go away. A check that ends halfway would look like one that has failed.
        await Task {
            // A change of the app itself looks at the repo when it is done.
            for found in scan.value?.repos ?? [] where !isPending(.repo(found.root)) {
                let now = repos.first { $0.fullPath == found.root } ?? found.connectedSlug.flatMap(repo)
                if now?.vendors != found.row?.vendors || hasOldAnswerAboutCodex(found) { await checkAgain(found.root) }
            }
        }.value
    }

    /// Reads all found repos again after a change to the catalog or to the global settings. All of them share those, so
    /// what the page says about any of them can be old, and connecting it would fail.
    func checkFoundRepos(except done: String? = nil) async {
        expireFoundRepos(except: done)
        let roots = (scan.value?.repos ?? []).map(\.root).filter { $0 != done }
        await withTaskGroup(of: Void.self) { group in
            for (index, root) in roots.enumerated() {
                // Four at a time, like a scan.
                if index >= 4 { await group.next() }
                group.addTask { await self.checkAgain(root) }
            }
        }
    }

    /// Nobody can connect a found repo with its old plan from now on. Call this right after a change that they share, because
    /// `checkFoundRepos` reads the last of them much later.
    func expireFoundRepos(except done: String? = nil) {
        for repo in scan.value?.repos ?? [] where repo.root != done { expireFoundRepo(repo.root) }
    }

    /// No check that runs now may change this repo any more.
    private func expireFoundRepo(_ root: String) {
        self[found: root]?.newestCheck = nextID()
        self[found: root]?.isBeingChecked = true
    }

    @discardableResult
    func checkAgain(_ root: String) async -> FoundRepo? {
        expireFoundRepo(root)
        guard let repo = self[found: root] else { return nil }
        var checked = await check(repo)
        checked.isBeingChecked = false
        // A later check knows more: the user has changed an option, or a change has finished. After a new scan of the folder, the
        // repo has the first plan of that scan.
        if self[found: root]?.newestCheck == repo.newestCheck { self[found: root] = checked }
        return checked
    }
}
