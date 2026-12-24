import Foundation
import MCPScopeCore

/// The repos in one folder that the user chose, with what connecting each of them would mean.
public struct FolderScan: Equatable, Sendable {
    public let folder: URL
    /// The chosen folder first when it is a repo itself, then the others by path. Empty when the folder
    /// holds no repo and no MCP config.
    public internal(set) var repos: [FoundRepo]
    /// Protected and build folders that the scan did not open.
    public let skippedFolders: Int
    /// Folders that could not be read, and why.
    public let warnings: [String]
}

/// A repo that was found in a folder. Connect it with `AppStore.connect(_:options:)`.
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

    public var id: String { root }
    public let root: String
    public var name: String { URL(fileURLWithPath: root).lastPathComponent }
    /// The MCP config files in the repo with their servers.
    public let configs: [DiscoveredConfig]
    /// What MCPScope found out. Its `conflicts` have the details. Nil when the check failed, see
    /// `checkError`.
    public internal(set) var audit: RepoAudit?
    public internal(set) var checkError: String?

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
    /// What `state` means for the user.
    public var explanation: String {
        if let checkError { return checkError }
        if let worktreeOf { return "This is a worktree of \(worktreeOf). MCPScope keeps it up to date already." }
        switch state {
        case .clean:
            return "It has no MCP config yet. MCPScope adds its own files, and Git ignores them."
        case .hasOwnConfig:
            return "It has its own MCP config. MCPScope backs it up and takes over the remote servers. The other servers stay as they are."
        case .overlapsGlobalConfig:
            return "Agents also get some of these servers from a global config. A switch in MCPScope does not reach those."
        case .managedByOtherTool:
            return "Another tool writes the MCP config of this repository and could undo the changes of MCPScope."
        case .trackedInGit:
            return "Its MCP config is in Git, so other people use it too. MCPScope does not change it."
        case .usesMCPScope:
            return connectedSlug == nil ? "Its config files point at MCPScope, but it is not connected." : "It is connected already."
        }
    }
    /// The slug under which this repo is connected, or nil. Connect it again to change between read only
    /// and normal.
    public var connectedSlug: String? { audit?.inManifest == true ? audit?.slug : nil }
    /// The connected repo that this folder is a worktree of. MCPScope already keeps it up to date, so
    /// there is no need to connect it.
    public var worktreeOf: String? { audit?.worktreeOf }
    /// A config file holds a key or a password in plain text. That server stays as it is.
    public var hasInlineSecrets: Bool { configs.contains(where: \.containsSecrets) }

    /// Whether to offer Connect. False when all its config files are in Git and none can be left alone:
    /// then only the read-only way is open. False also while nothing is known about the repo.
    public var canConnect: Bool { audit != nil && (state != .trackedInGit || hasTrackedClaudeConfig) }
    /// Whether to show the options and what happens before the user connects. A clean repo needs no review.
    public var needsReview: Bool { state != .clean }
    /// Whether to show the option `keepsTrackedClaudeConfig`.
    public var hasTrackedClaudeConfig: Bool {
        configs.contains { $0.gitTracked == true && $0.configPath.hasSuffix("/.mcp.json") }
    }
    /// The options to start a review with. Read only is the safe start when another tool writes the files.
    public var suggestedOptions: ConnectOptions {
        let keepsClaudeConfig = state == .trackedInGit && hasTrackedClaudeConfig
        return ConnectOptions(readOnly: audit?.recommendedAction == "track_only" && !keepsClaudeConfig,
                              keepsTrackedClaudeConfig: keepsClaudeConfig)
    }
}

/// How to connect a repo.
public struct ConnectOptions: Equatable, Sendable {
    /// MCPScope only watches the repo and changes no file in it.
    public var readOnly: Bool
    /// Also removes the same servers from the global configs of the agents, after a backup. Repos that
    /// MCPScope does not manage lose them too, so the store asks again.
    public var removesGlobalEntries: Bool
    /// Leaves a `.mcp.json` that is in Git alone and writes to the user's own Claude Code config instead.
    public var keepsTrackedClaudeConfig: Bool

    public init(readOnly: Bool = false, removesGlobalEntries: Bool = false, keepsTrackedClaudeConfig: Bool = false) {
        self.readOnly = readOnly
        self.removesGlobalEntries = removesGlobalEntries
        self.keepsTrackedClaudeConfig = keepsTrackedClaudeConfig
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
        return load(\.scan) { [self] in
            let report = try await backend.scan(rootPath: folder.path, depth: 4)
            let configs = Dictionary(grouping: report.configs.filter { !$0.repoRoot.isEmpty }, by: \.repoRoot)
            var roots = configs.keys.sorted()
            // The chosen folder can be a repo without any MCP config. That is the easiest one to connect.
            let chosen = report.rootsScanned.first ?? folder.path
            if FileManager.default.fileExists(atPath: chosen + "/.git") {
                roots = [chosen] + roots.filter { $0 != chosen }
            }
            let checks = await Self.check(roots, with: backend)
            try Task.checkCancellation()
            return FolderScan(folder: folder, repos: roots.map { root in
                var repo = FoundRepo(root: root, configs: configs[root] ?? [])
                switch checks[root] {
                case let .success(audit): repo.audit = audit
                case let .failure(error): repo.checkError = describe(error)
                case nil: break
                }
                return repo
            }, skippedFolders: report.skippedDirs, warnings: report.warnings ?? [])
        }
    }

    /// Stops a scan that takes too long. The last result stays.
    public func cancelScan() {
        cancelLoad(\.scan)
    }

    private struct NoAudit: LocalizedError {
        var errorDescription: String? { "MCPScope could not check this folder." }
    }

    /// Four at a time: each check runs Git several times, and a folder can hold many repos.
    private nonisolated static func check(_ roots: [String], with backend: any Backend) async -> [String: Result<RepoAudit, any Error>] {
        @Sendable func check(_ root: String) async -> (String, Result<RepoAudit, any Error>) {
            do {
                guard let audit = try await backend.audit(repoPath: root).repos.first else { throw NoAudit() }
                return (root, .success(audit))
            } catch {
                return (root, .failure(error))
            }
        }
        return await withTaskGroup(of: (String, Result<RepoAudit, any Error>).self) { group in
            var results: [String: Result<RepoAudit, any Error>] = [:]
            var waiting = roots.makeIterator()
            for _ in 0..<4 {
                if let root = waiting.next() { group.addTask { await check(root) } }
            }
            for await (root, result) in group {
                results[root] = result
                if let next = waiting.next() { group.addTask { await check(next) } }
            }
            return results
        }
    }

    /// Reads the current state of one found repo again. True when that worked.
    @discardableResult
    func checkAgain(_ root: String) async -> Bool {
        guard let index = scan.value?.repos.firstIndex(where: { $0.root == root }),
              let audit = try? await backend.audit(repoPath: root).repos.first,
              scan.value?.repos.indices.contains(index) == true, scan.value?.repos[index].root == root else { return false }
        scan.value?.repos[index].audit = audit
        scan.value?.repos[index].checkError = nil
        return true
    }
}

// MARK: - Connecting and disconnecting

extension AppStore {
    /// Connects a found repo. MCPScope backs up its config files first, and the notice offers Undo.
    ///
    /// Two things can come up on the way, and the store handles both:
    ///
    /// - The change has an effect outside of the repo, such as removing a server from a global config.
    ///   Then a question names each effect, and nothing changes before the user accepts.
    /// - The config files changed after the scan. Then the store checks the repo again, updates it in
    ///   `scan` and asks the user to review it once more. It never connects files that the user has not seen.
    @discardableResult
    public func connect(_ repo: FoundRepo, options: ConnectOptions) -> Task<Void, Never> {
        // It uses up the plan of the scan, so a second click could only fail.
        guard !isPending(.repo(repo.root)) else { return Task {} }
        return connect(repo, options: options, accepted: nil)
    }

    @discardableResult
    private func connect(_ repo: FoundRepo, options: ConnectOptions, accepted: [String]?) -> Task<Void, Never> {
        let item = PendingItem.repo(repo.root)
        return change(item, failure: "Could not connect \(repo.name)") { [self] in
            func adopt(confirm: [String], dryRun: Bool) async throws -> AdoptResult {
                try await backend.adopt(
                    repoPath: repo.root, fromConfig: nil, planSHA: repo.audit?.planSHA256,
                    claudeLocalFallback: !options.readOnly && options.keepsTrackedClaudeConfig && repo.hasTrackedClaudeConfig,
                    takeoverForeign: !options.readOnly && repo.state != .clean,
                    pruneGlobal: !options.readOnly && options.removesGlobalEntries,
                    shadowOnly: options.readOnly, confirm: confirm, dryRun: dryRun
                )
            }
            do {
                if accepted == nil, let risks = try await adopt(confirm: [], dryRun: true).risks, !risks.isEmpty {
                    ask("Continue with \(repo.name)?", risks.map(\.message).joined(separator: "\n\n"),
                        button: options.readOnly ? "Connect Read Only" : "Connect with Backup", isDestructive: true, about: item) { [self] in
                        connect(repo, options: options, accepted: risks.map(\.code))
                    }
                    return
                }
                let result = try await adopt(confirm: accepted ?? [], dryRun: false)
                postConnected(result, item)
                await checkAgain(repo.root)
            } catch where describe(error).contains("--plan-sha mismatch") {
                // This plan can never succeed again.
                guard await checkAgain(repo.root) else { throw error }
                post(.warning, "The config files of \(repo.name) changed after the scan.",
                     detail: "You now see how they are at this moment. Review them, then connect again.", about: item)
            }
        }
    }

    private func postConnected(_ result: AdoptResult, _ item: PendingItem) {
        guard result.mode != "track_only" else {
            post(.success, "\(result.slug) is connected read only.", detail: "MCPScope changed no file in it.", about: item)
            return
        }
        let count = result.adoptedServers.count, direct = result.preservedDirect?.count ?? 0
        post(.success, "\(result.slug) is connected. \(count) \(count == 1 ? "server goes" : "servers go") through MCPScope.",
             detail: direct == 0 ? nil : "\(direct) \(direct == 1 ? "server stays" : "servers stay") as before.",
             about: item, backupID: result.backupID)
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
            message = "MCPScope deletes the entries that it wrote in this repository and its worktrees. Servers that it "
                + "replaced do not come back. To get those, restore the backup instead."
        } else {
            message = "The config files stay in the repository, but their MCPScope servers stop working until you connect it again."
        }
        let removesFiles = removingFiles && !isReadOnly
        ask(removesFiles ? "Disconnect \(slug) and remove its MCPScope files?" : "Disconnect \(slug)?", message,
            button: removesFiles ? "Disconnect and Remove" : "Disconnect", isDestructive: true, about: .repo(slug)) { [self] in
            change(.repo(slug), failure: "Could not disconnect \(slug)") { [self] in
                try await backend.removeRepo(slug: slug, clean: removesFiles)
                connectionTests = connectionTests.filter { $0.key.repo != slug }
                if preferences.lastOpenedRepo == slug { preferences.lastOpenedRepo = nil }
                if route == .repos(slug) { route = .repos() }
                post(.success, "Disconnected \(slug).", about: .repo(slug))
                if let root = scan.value?.repos.first(where: { $0.connectedSlug == slug })?.root { await checkAgain(root) }
            }
        }
    }
}
