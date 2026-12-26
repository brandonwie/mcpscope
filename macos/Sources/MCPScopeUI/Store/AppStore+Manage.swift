import Foundation
import MCPScopeCore

// MARK: - The catalog

extension AppStore {
    /// Adds a server to the catalog. It is off in every repo until the user turns it on. The result is true
    /// when it worked, so that a form can close. The reason for a failure is an error notice about
    /// `.server(name)`, which a form shows itself, because it covers the notices of the window.
    @discardableResult
    public func addServer(_ draft: ServerDraft) -> Task<Bool, Never> {
        let server = draft.server
        return attempt(.server(server.name), failure: "Could not add \(server.name)") { [self] in
            try await backend.addServer(server)
            post(.success, "Added \(server.name).", detail: "Turn it on in a repository to use it.", about: .server(server.name))
            Task { await checkFoundRepos() }
        }
    }

    /// Asks if a server should leave the catalog and every repo.
    public func askToRemoveServer(_ name: String, after news: String? = nil) {
        let seen = seen(.server(name))
        ask("Remove \(name) from MCPScope?", lossOfRemoval(of: name), after: news, button: "Remove", isDestructive: true,
            about: .server(name)) { [self] in
            change(.server(name), failure: "Could not remove \(name)") { [self] in
                if let news = try await whatChanged(since: seen) { return askToRemoveServer(name, after: news) }
                let result = try await backend.removeServer(name: name)
                if preferences.lastOpenedServer == name { preferences.lastOpenedServer = nil }
                if route == .servers(name) { route = .servers() }
                connectionTests = connectionTests.filter { $0.key.server != name }
                let repo = repoToReview(for: result.left)
                post(result.left?.isEmpty == false ? .warning : .success, "Removed \(name).", detail: noticeDetail(result.lines(reviewed: repo?.fullPath)),
                     about: .server(name), backupID: result.backupID, review: repo?.slug)
                Task { await checkFoundRepos() }
            }
        }
    }

    /// Who loses what with a server, and what a restore brings back.
    private func lossOfRemoval(of name: String) -> String {
        let use = use(of: name), signIn = server(name)?.signIn, undo = "MCPScope makes a backup first, so you can take this back."
        let loss: String
        if signIn == .byAgent {
            loss = "Each agent connects to it by itself, and MCPScope does not change that."
        } else {
            loss = use.active.isEmpty ? "\(use.sentence), so no agent loses it." : "It is on in \(use.active.inWords). Agents there lose it."
        }
        switch signIn {
        case .signedIn: return "\(loss) MCPScope deletes its sign-in from this Mac. \(undo) You then sign in again."
        // The backup has the key, but it never has a sign-in.
        case .secretStored: return "\(loss) MCPScope deletes its key from this Mac. \(undo) The backup keeps the key, encrypted."
        default: return "\(loss) \(undo)"
        }
    }

    /// Saves the key that a server wants in a header. The result is true when it worked. Before a key takes the place of a
    /// sign-in, ask the user.
    /// - Parameters:
    ///   - seen: The server as the form showed it.
    ///   - update: Another program has changed the server since then, so nothing was saved. The form has to show the new state.
    @discardableResult
    public func storeKey(_ key: String, header: String, for server: String, replacesSignIn: Bool = false, seen: Seen? = nil,
                         update: @escaping @MainActor () -> Void = {}) -> Task<Bool, Never> {
        attempt(.server(server), failure: "Could not save the key of \(server)") { [self] in
            if let seen, let news = try await whatChanged(since: seen) {
                let isElsewhere = self.seen(.server(server)).address != seen.address
                post(.error, news + (isElsewhere ? " If the key is for the new one, save it again." : ""), about: .server(server))
                update()
                throw CancellationError()
            }
            try await backend.storeKey(server: server, header: header, key: key, replacesSignIn: replacesSignIn)
            post(.success, "Saved the key of \(server).", about: .server(server))
        }
    }

    /// Asks if the saved key of this server should be deleted. The state does not tell if the key took the place of a sign-in,
    /// or if the server also lets somebody in without a key.
    public func askToRemoveKey(of server: String, after news: String? = nil) {
        let seen = seen(.server(server))
        ask("Remove the saved key for \(server)?",
            "MCPScope deletes the key and cannot show it again. Every repository and every agent on this Mac loses \(server) until you "
                + "enter a key again, unless \(server) also has a sign-in or needs none.",
            after: news, button: "Remove Key", isDestructive: true, about: .server(server)) { [self] in
            change(.server(server), failure: "Could not remove the key for \(server)") { [self] in
                if let news = try await whatChanged(since: seen) {
                    guard self.server(server)?.authTier == "vaulted_header" else { return post(.warning, news, about: .server(server)) }
                    return askToRemoveKey(of: server, after: news)
                }
                try await backend.removeKeys(of: server)
                post(.success, "Removed the key for \(server).", about: .server(server))
            }
        }
    }

    /// Takes back the permission to run the command of a local server. Where the server was live, agents
    /// get it in new sessions again.
    @discardableResult
    public func disallowCommand(of server: String) -> Task<Void, Never> {
        change(.server(server), failure: "Could not take back the permission of \(server)") { [self] in
            let result = try await backend.disallow(server: server), repo = repoToReview(for: result.left)
            post(result.isIncomplete ? .warning : .success,
                 result.stillRuns == nil ? "MCPScope no longer runs the command of \(server)."
                     : "The permission of \(server) is gone, but its command can still run.",
                 detail: noticeDetail(result.lines(reviewed: repo?.fullPath)), about: .server(server), review: repo?.slug)
        }
    }

    /// Runs a change and says whether it worked.
    private func attempt(_ item: PendingItem, failure: String, _ work: @escaping @MainActor () async throws -> Void) -> Task<Bool, Never> {
        final class Result { var worked = false }
        let result = Result()
        let task = change(item, failure: failure) {
            try await work()
            result.worked = true
        }
        return Task {
            await task.value
            return result.worked
        }
    }
}

// MARK: - A repo

extension AppStore {
    /// Takes a server off the list of a repo. Off alone keeps it in the list.
    /// - Parameter seen: What the user has added before, for Undo.
    @discardableResult
    public func takeOff(_ server: String, from slug: String, since seen: Seen? = nil) -> Task<Void, Never> {
        let item = PendingItem.serverInRepo(server: server, repo: slug)
        let row = repo(slug)?.servers.first { $0.name == server }
        var after = self.seen(item)
        after.expected = .init(enabled: nil, mode: nil)
        let undo = SwitchUndo(text: "\(server) is no longer in \(slug)", item: item,
                              before: .server(server, repo: slug, wasOn: row?.enabled, exposure: row?.exposure.flatMap(Exposure.init)),
                              seen: after)
        remember(undo)
        return change(item, failure: "Could not take \(server) off \(slug)", edit: {
            $0.snapshot?.takeOff(server, from: slug)
            $0.newSessionSwitches.remove(ServerInRepo(server: server, repo: slug))
        }) { [self] in
            do {
                try await checkNothingElse(since: seen)
                let result = try await backend.takeOff(server: server, repo: slug)
                recordSwitchRender(result, in: slug)
                warn(undo.text, about: item, after: result)
            } catch {
                forget(undo)
                throw error
            }
        }
    }

    /// Chooses which agents get the servers of this repo. Pass the IDs that `RepoRow.vendors` uses. The choice itself needs
    /// no notice, but a file that stays does, and so does a change that the choice before cannot bring back.
    @discardableResult
    public func setAgents(_ agents: [String], of slug: String) -> Task<Void, Never> {
        change(.repo(slug), failure: "Could not change the agents of \(slug)", edit: { $0.snapshot?.setAgents(agents, of: slug) }) { [self] in
            let result = try await backend.setAgents(repo: slug, agents: agents)
            guard result.backupID?.isEmpty == false || !result.lines.isEmpty else { return }
            post(result.leavesFiles ? .warning : .success, "Changed the agents of \(slug).", detail: noticeDetail(result.lines),
                 about: .repo(slug), backupID: result.backupID)
        }
    }
}

extension StatusSnapshot {
    mutating func takeOff(_ server: String, from slug: String) {
        guard let r = repos.firstIndex(where: { $0.slug == slug }) else { return }
        repos[r].servers.removeAll { $0.name == server }
        if let c = catalog.firstIndex(where: { $0.name == server }) { catalog[c].usedBy.removeAll { $0 == slug } }
    }

    mutating func setAgents(_ agents: [String], of slug: String) {
        guard let r = repos.firstIndex(where: { $0.slug == slug }) else { return }
        repos[r].vendors = agents
    }
}

// MARK: - Backups and old data

extension AppStore {
    /// Asks if these backups should be deleted.
    public func askToDelete(_ records: [BackupRecord]) {
        // A selection can hold some that are on their way out already.
        askToDelete(records.filter { !isPending(.backup($0.id)) }, after: nil)
    }

    private func askToDelete(_ records: [BackupRecord], after news: String?) {
        guard let first = records.first else { return }
        let isOne = records.count == 1, lost = records.flatMap(\.onlyCopyOf)
        var message = "You cannot go back to \(isOne ? "this state" : "these states") any more."
        if !lost.isEmpty { message += "\n\nYou will lose \(lost.inWords) for good." }
        ask(isOne ? "Delete this backup?" : "Delete \(records.count) backups?", message, after: news,
            button: lost.isEmpty ? "Delete" : "Delete Permanently", isDestructive: true, about: .backup(first.id)) { [self] in
            let others = records.dropFirst().map { PendingItem.backup($0.id) }
            others.forEach(begin)
            let deletion = change(.backup(first.id), failure: isOne ? "Could not delete the backup" : "Could not delete all backups") { [self] in
                // Some of them can be gone also when the command ends with an error.
                defer { loadBackups() }
                guard let deleted = try await deleteBackups(records) else { return }
                let all = backups.value ?? []
                backups.value?.removeAll { deleted.contains($0.id) }
                notices.removeAll { $0.backupID.map(deleted.contains) == true }
                // The page goes on with the next backup. A selection of several ones is not in the route.
                if case let .backups(selected) = route, selected.map(deleted.contains) ?? !isOne {
                    route = .backups(backup(besides: deleted, in: all)?.id)
                }
            }
            Task {
                await deletion.value
                others.forEach(end)
            }
        }
    }

    /// The tool's confirmation covers every ID in the command. Keep ordinary backups out of that permission.
    private func deleteBackups(_ records: [BackupRecord]) async throws -> Set<String>? {
        let ordinary = records.filter { $0.onlyCopyOf.isEmpty }, protected = records.filter { !$0.onlyCopyOf.isEmpty }
        let news = "The list of backups has changed. Check what you will lose before you delete."
        var deleted = Set<String>()
        if !ordinary.isEmpty {
            do {
                deleted = Set(try await backend.deleteBackups(ids: ordinary.map(\.id), confirmLost: false).deleted)
            } catch {
                // The tool checks again under the lock. Never turn its refusal into permission.
                guard case let CLIRunnerError.executionFailed(_, stderr) = error, stderr.contains("--confirm lost") else { throw error }
                let ids = Set(records.map(\.id))
                let current = try await backend.backups().filter { ids.contains($0.id) }
                guard current.contains(where: { !$0.onlyCopyOf.isEmpty }) else { throw error }
                askToDelete(current, after: news)
                return nil
            }
        }
        if !protected.isEmpty {
            // The names may have changed while the question was open.
            let ids = protected.map(\.id)
            let current = try await backend.backups().filter { ids.contains($0.id) }
            guard current.map(\.id) == ids, current.map(\.onlyCopyOf) == protected.map(\.onlyCopyOf) else {
                askToDelete(current, after: news)
                return nil
            }
            deleted.formUnion(try await backend.deleteBackups(ids: ids, confirmLost: true).deleted)
        }
        return deleted
    }

    /// The backup that takes the place of deleted ones in a list: the next one, or else the one before them.
    private func backup(besides deleted: Set<String>, in all: [BackupRecord]) -> BackupRecord? {
        let last = all.lastIndex { deleted.contains($0.id) } ?? 0
        return all[last...].first { !deleted.contains($0.id) } ?? all.last { !deleted.contains($0.id) }
    }

    /// Says what the move of an old installation changes, and asks before it starts.
    @discardableResult
    public func askToMoveData() -> Task<Void, Never> {
        let item = PendingItem.global(.migration)
        return change(item, failure: "Could not look at the old data") { [self] in
            let plan = try await backend.migrateHome(dryRun: true)
            let files = plan.migratedFiles.count, old = plan.cleanedLegacyStubs.count
            ask("Move your MCPScope data to \((plan.homeDir as NSString).abbreviatingWithTildeInPath)?",
                "MCPScope makes a backup, copies its settings, sign-ins and keys (\(files) \(files == 1 ? "file" : "files")), and updates the "
                    + "config files of your repositories."
                    + (old == 0 ? "" : " It removes \(old) old MCPScope \(old == 1 ? "file" : "files") from them.")
                    + " The service restarts. The old folders stay.",
                button: "Move", about: item) { [self] in migrateLegacyHome() }
        }
    }
}
