import Foundation
import MCPScopeCore

// MARK: - Health

extension AppStore {
    /// Runs all health checks. The result is in `health`.
    @discardableResult
    public func loadHealth() -> Task<Void, Never> {
        load(\.health) { [backend] in try await backend.doctor() }
    }

    /// Checks all connected repos for servers that agents also get from somewhere else, such as a global
    /// config. A pause in MCPScope does not reach those. The result is in `audit`, with one entry per repo.
    @discardableResult
    public func loadAudit() -> Task<Void, Never> {
        load(\.audit) { [backend] in try await backend.audit(repoPath: nil) }
    }

    /// Writes the config files of all connected repos and their worktrees again, or only those of one repo.
    /// Use it when a check says that they are out of date.
    @discardableResult
    public func rewriteConfigFiles(of repo: String? = nil) -> Task<Void, Never> {
        change(.global(.configFiles), failure: "Could not rewrite the config files\(repo.map { " of \($0)" } ?? "")") { [self] in
            if let repo { try await backend.render(repo: repo) } else { try await backend.renderAll() }
            post(.success, "The config files of \(repo ?? "all repositories") are up to date.", about: .global(.configFiles))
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

    /// Asks if this backup should be put back.
    public func askToRestore(_ backup: BackupRecord) {
        let date = backup.date?.formatted(date: .abbreviated, time: .shortened)
        askToRestore(backup.id, "Restore the backup\(date.map { " of \($0)" } ?? "")?", button: "Restore", done: "Restored the backup.")
    }

    func askToRestore(_ id: String, _ title: String, button: String, done: String) {
        // A backup also holds the manifest, so it takes back later switches too.
        ask(title,
            "The config files go back to how they were before that change. So do the servers, repositories and switches "
                + "in MCPScope. Everything that changed since then is lost.",
            button: button, isDestructive: true, about: .backup(id)) { [self] in
            change(.backup(id), failure: "Could not restore the backup") { [self] in
                let result = try await backend.restore(backupID: id)
                let back = result.restoredItems.count, gone = result.removedPaths.count
                notices.removeAll { $0.backupID == id }
                post(.success, done, detail: "\(back) \(back == 1 ? "file is" : "files are") back"
                    + (gone == 0 ? "." : ", and \(gone) that MCPScope had made \(gone == 1 ? "is" : "are") gone."), about: .backup(id))
                if backups.value != nil { loadBackups() }
                if imports.value != nil { loadImports() }
                if health.value != nil { loadHealth() }
                for repo in scan.value?.repos ?? [] where repo.connectedSlug != nil { await checkAgain(repo.root) }
            }
        }
    }
}
