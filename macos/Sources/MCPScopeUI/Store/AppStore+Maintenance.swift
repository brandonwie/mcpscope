import Foundation
import MCPScopeCore

// MARK: - Health

extension AppStore {
    /// Runs all health checks. The result is in `health`. The checks do not name the config files that are
    /// out of date, so this also loads `configFiles`.
    @discardableResult
    public func loadHealth() -> Task<Void, Never> {
        let files = loadConfigFiles(), checks = load(\.health) { [self] in try await settled { try await backend.doctor() } }
        return Task {
            await files.value
            await checks.value
        }
    }

    /// Looks if the config files of all connected repos are up to date. It changes none. The result is in
    /// `configFiles`.
    @discardableResult
    public func loadConfigFiles() -> Task<Void, Never> {
        load(\.configFiles) { [self] in
            let report = try await settled { try await backend.checkConfigFiles() }
            toggleStarts = [:]
            return report
        }
    }

    /// Checks all connected repos for servers that agents also get from somewhere else, such as a global
    /// config. A pause in MCPScope does not reach those. The result is in `audit`, with one entry per repo.
    @discardableResult
    public func loadAudit() -> Task<Void, Never> {
        load(\.audit) { [self] in try await settled { try await backend.audit(repoPath: nil) } }
    }

    /// Writes the config files of all connected repos and their worktrees again. Use it when a check
    /// says that they are out of date. MCPScope leaves alone what somebody else has written, and the notice says so.
    @discardableResult
    public func rewriteConfigFiles() -> Task<Void, Never> {
        change(.global(.configFiles), failure: "Could not rewrite the config files") { [self] in
            defer { recheckConfigFiles() }
            let rewrite = Rewrite(try await backend.renderAll())
            refusedFiles = Dictionary(grouping: rewrite.left, by: \.repo)
            let kind: Notice.Kind = rewrite.error != nil ? .error : rewrite.left.isEmpty && rewrite.news.isEmpty ? .success : .warning
            post(kind, rewrite.title, detail: rewrite.detail, about: .global(.configFiles))
        }
    }

    /// Looks again after a rewrite or a restore, if somebody has looked before. Some files can be new also when it has ended
    /// with an error.
    func recheckConfigFiles() {
        if health.hasEnded { loadHealth() } else if configFiles.hasEnded { loadConfigFiles() }
        // It names wrong entries in these files, and servers that got lost with them.
        if audit.hasEnded { loadAudit() }
    }

    /// Reads the versions of the app, the command line tool and the service. The result is in `versions`.
    @discardableResult
    public func loadVersions() -> Task<Void, Never> {
        load(\.versions) { [backend] in try await backend.version() }
    }
}

// MARK: - Backups

extension AppStore {
    /// Reads the list of backups. A connected repo, an import and the move from version 0.2 each made one.
    /// The result is in `backups`.
    @discardableResult
    public func loadBackups() -> Task<Void, Never> {
        load(\.backups) { [self] in try await settled { try await backend.backups() } }
    }

    /// Asks if the change that this backup is from should be taken back. Later work stays, and the restore can
    /// be undone, because MCPScope makes a backup of it too.
    public func askToRestore(_ backup: BackupRecord) {
        askToRestore(backup.id, RestoreQuestion(backup))
    }

    func askToRestore(_ id: String, _ question: RestoreQuestion, after news: String? = nil) {
        let seen = seen(.backup(id))
        ask(question.title, question.message, after: news, button: question.button, about: .backup(id)) { [self] in
            change(.backup(id), failure: "Could not restore the backup") { [self] in
                if let news = try await whatChanged(since: seen) { return askToRestore(id, question, after: news) }
                let result = try await backend.restore(backupID: id)
                expireFoundRepos()
                notices.removeAll { $0.backupID == id }
                if result.restoredItems.isEmpty, result.removedPaths.isEmpty {
                    // Everything was already as it was before the change, or only the user can take it back.
                    let isFine = result.skipped.isEmpty
                    post(isFine ? .info : .warning, isFine ? "Nothing had to change." : "Nothing changed.",
                         detail: noticeDetail(result.skipped), about: .backup(id))
                } else {
                    post(.success, question.done, detail: noticeDetail(result.skipped), about: .backup(id), backupID: result.undoBackupID)
                }
                if backups.value != nil { loadBackups() }
                if imports.value != nil { loadImports() }
                recheckConfigFiles()
                // What the Connect page offers depends on how a repo is connected now.
                await reload().value
                await checkFoundRepos()
            }
        }
    }
}
