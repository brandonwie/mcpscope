import Foundation
import MCPScopeCore

// Connecting and disconnecting repos.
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
        // It uses up the plan of the scan, so a second click could only fail. And a plan that is read again is not the one that
        // the user has seen.
        guard repo.canConnect, !isPending(.repo(repo.root)), self[found: repo.root]?.isBeingChecked != true else { return Task {} }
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
                expireFoundRepos(except: repo.root)
                // The list of connected repos comes first. The other way round, the found repo would say for a
                // moment that it is connected, and nobody would know how.
                await reload().value
                // A single new checkout is ready to use. Keep a batch review or a different page in place.
                if route == .connect, repo.connectedSlug == nil, result.mode != "track_only",
                   scan.value?.repos.count == 1, scan.value?.folder == scannedFolder, self[found: repo.root] != nil,
                   self.repo(result.slug)?.hasSwitches == true, host?.hasOpenSheet != true {
                    route = .repos(result.slug)
                }
                postConnected(result, told: repo.plan?.notes ?? [], item)
                self[found: repo.root]?.options.removesGlobalEntries = false
                await checkAgain(repo.root)
                if imports.value != nil { loadImports() }
                // Connecting again can repair files without a change of any setting, and then no event of the service says so.
                if configFiles.hasEnded { loadConfigFiles() }
                Task { await checkFoundRepos(except: repo.root) }
            } catch {
                // An old plan can never succeed again.
                let now = await checkAgain(repo.root)?.audit
                // The dry run changes nothing, so somebody else has changed the files, no matter how the CLI says it. After the
                // real run only the CLI knows what has happened to them.
                guard isDryRun, let now, now.planSHA256 != repo.audit?.planSHA256 else { throw error }
                post(.warning, "The MCP settings changed since you looked at \(repo.name).",
                     detail: "Here is the current state. Please check it and confirm again.", about: item)
            }
        }
    }

    /// What the command line tool does with a found repo and its options. A dry run only looks.
    func adopt(_ repo: FoundRepo, agents: [String]? = nil, confirm: [String] = [], dryRun: Bool) async throws -> AdoptResult {
        let options = repo.options, writes = !options.readOnly
        return try await backend.adopt(
            repoPath: repo.root, agents: writes ? agents ?? repo.agents : [], fromConfig: nil, planSHA: repo.audit?.planSHA256,
            claudeLocalFallback: writes && options.usesOwnClaudeSettings && repo.needsOwnClaudeSettings,
            // The user has seen the files that MCPScope takes over.
            takeoverForeign: writes, pruneGlobal: writes && options.removesGlobalEntries && !repo.removableEntries.isEmpty,
            shadowOnly: options.readOnly, confirm: confirm, dryRun: dryRun
        )
    }

    /// `told` is what the user could read before he connected it.
    private func postConnected(_ result: AdoptResult, told: [String], _ item: PendingItem) {
        guard result.mode != "track_only" else {
            post(.success, "\(result.slug) is connected read only.", detail: "MCPScope changed no file in it.", about: item,
                 backupID: result.backupID)
            return
        }
        // The result names only the servers that are new in this repo.
        let count = repo(result.slug).map { row in row.servers.filter { $0.enabled && hasSwitch($0, in: row) }.count } ?? result.adoptedServers.count
        let direct = result.preservedDirect?.count ?? 0
        let news = (result.notes ?? []).filter { !told.contains($0) } + (result.leftFiles ?? []).map { $0.line() }
        let lines = (direct == 0 ? [] : ["\(direct) \(direct == 1 ? "server stays" : "servers stay") as before."]) + news
        post(news.isEmpty ? .success : .warning, "\(result.slug) is connected. " + (count == 0 ? "None of its servers is on yet."
                 : "\(count) \(count == 1 ? "server goes" : "servers go") through MCPScope."),
             detail: noticeDetail(lines), about: item, backupID: result.backupID)
    }

    /// Asks if MCPScope should forget this repo.
    ///
    /// - Parameter removingFiles: Also deletes what MCPScope wrote in the repo and its worktrees. Without
    ///   it a connected parent takes over a linked checkout. Otherwise the files stay and the servers stop working.
    ///   Has no effect on a read-only repo.
    public func askToDisconnect(_ slug: String, removingFiles: Bool, after news: String? = nil) {
        let isReadOnly = repo(slug)?.isReadOnly ?? false, seen = seen(.repo(slug))
        let message: String
        let main = repo(slug)?.worktreeOf
        let sharing = main != nil && !removingFiles && !isReadOnly
        if let main, !isReadOnly {
            let clean = removingFiles ? " It also removes the entries it wrote for this checkout." : ""
            message = "MCPScope backs up \(slug) and removes its separate settings." + clean
                + " This worktree will use the agents and servers of \(main) again."
        } else if repo(slug)?.isMissing == true {
            message = "MCPScope forgets this repository. Its folder is not there any more."
        } else if isReadOnly {
            message = "MCPScope forgets this repository. No file in it changes."
        } else if removingFiles {
            message = "MCPScope makes a backup first. Then it deletes the entries that it wrote in this repository and its worktrees. "
                + "Servers of yours that it replaced come back."
        } else {
            message = "The config files stay in the repository, but their MCPScope servers stop working until you connect it again."
        }
        let removesFiles = removingFiles && !isReadOnly
        let title = removesFiles ? "Disconnect \(slug) and remove its MCPScope files?" : "Disconnect \(slug)?"
        let button = removesFiles ? "Disconnect and Remove" : "Disconnect"
        ask(sharing ? "Use shared switches for \(slug)?" : title, message, after: news,
            button: sharing ? "Use Shared Switches" : button, isDestructive: true, about: .repo(slug)) { [self] in
            change(.repo(slug), failure: "Could not disconnect \(slug)") { [self] in
                if let news = try await whatChanged(since: seen) {
                    return askToDisconnect(slug, removingFiles: removingFiles, after: news)
                }
                let result = try await backend.removeRepo(slug: slug, clean: removesFiles)
                connectionTests = connectionTests.filter { $0.key.repo != slug }
                if preferences.lastOpenedRepo == slug { preferences.lastOpenedRepo = nil }
                if route == .repos(slug) {
                    if let owner = result.worktreeOf, !owner.isEmpty { route = .repos(owner) }
                    else { route = .repos() }
                }
                let shared = sharing && !result.isIncomplete && result.worktreeOf == main
                let summary = shared ? "\(slug) uses shared switches again." : "\(slug) is disconnected."
                post(result.isIncomplete ? .warning : .success, summary, detail: noticeDetail(result.lines),
                     about: .repo(slug), backupID: result.backupID)
                if let root = scan.value?.repos.first(where: { $0.connectedSlug == slug })?.root { await checkAgain(root) }
                if imports.value != nil { loadImports() }
            }
        }
    }
}
