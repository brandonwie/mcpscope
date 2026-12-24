import Foundation
import MCPScopeCore

// MARK: - Health

extension AppStore {
    /// Runs all health checks. The result is in `health`. The checks do not name the config files that are
    /// out of date, so this also loads `configFiles`.
    @discardableResult
    public func loadHealth() -> Task<Void, Never> {
        let files = loadConfigFiles(), checks = load(\.health) { [backend] in try await backend.doctor() }
        return Task {
            await files.value
            await checks.value
        }
    }

    /// Looks if the config files of all connected repos are up to date. It changes none. The result is in
    /// `configFiles`.
    @discardableResult
    public func loadConfigFiles() -> Task<Void, Never> {
        load(\.configFiles) { [backend] in try await backend.checkConfigFiles() }
    }

    /// Checks all connected repos for servers that agents also get from somewhere else, such as a global
    /// config. A pause in MCPScope does not reach those. The result is in `audit`, with one entry per repo.
    @discardableResult
    public func loadAudit() -> Task<Void, Never> {
        load(\.audit) { [backend] in try await backend.audit(repoPath: nil) }
    }

    /// Writes the config files of all connected repos and their worktrees again. Use it when a check
    /// says that they are out of date.
    @discardableResult
    public func rewriteConfigFiles() -> Task<Void, Never> {
        change(.global(.configFiles), failure: "Could not rewrite the config files") { [self] in
            try await backend.renderAll()
            post(.success, "The config files of all repositories are up to date.", about: .global(.configFiles))
            if health.value != nil { loadHealth() }
        }
    }

    /// Reads the versions of the app, the command line tool and the service. The result is in `versions`.
    @discardableResult
    public func loadVersions() -> Task<Void, Never> {
        load(\.versions) { [backend] in try await backend.version() }
    }
}

// MARK: - Backups

extension AppStore {
    /// Reads the list of backups. Every change to config files makes one. The result is in `backups`.
    @discardableResult
    public func loadBackups() -> Task<Void, Never> {
        load(\.backups) { [backend] in try await backend.backups() }
    }

    /// Asks if the change that this backup is from should be taken back. Later work stays, and the restore can
    /// be undone, because MCPScope makes a backup of it too.
    public func askToRestore(_ backup: BackupRecord) {
        askToRestore(backup.id, RestoreQuestion(backup))
    }

    func askToRestore(_ id: String, _ question: RestoreQuestion) {
        ask(question.title, question.message, button: question.button, about: .backup(id)) { [self] in
            change(.backup(id), failure: "Could not restore the backup") { [self] in
                let result = try await backend.restore(backupID: id)
                notices.removeAll { $0.backupID == id }
                // The notice has room for six lines.
                let all = result.skipped, left = all.count > 6 ? all.prefix(5) + ["And \(all.count - 5) more."] : all[...]
                post(.success, question.done, detail: left.isEmpty ? nil : left.joined(separator: "\n"), about: .backup(id),
                     backupID: result.undoBackupID)
                if backups.value != nil { loadBackups() }
                if imports.value != nil { loadImports() }
                if health.value != nil { loadHealth() }
                for repo in scan.value?.repos ?? [] where repo.connectedSlug != nil { await checkAgain(repo.root) }
            }
        }
    }
}
