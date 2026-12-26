import Foundation
import MCPScopeCore

// MARK: - The service

extension AppStore {
    /// Starts the service. Offer it while `overall` is `.stopped`.
    @discardableResult
    public func startService() -> Task<Void, Never> {
        runService("Could not start the service") { [self] in
            // The app starts its own service, but only launchd starts the one in the background.
            try? await findService()
            if daemon == nil || keepsRunning { _ = try await backend.restartService() }
        }
    }

    /// Restarts the service, for example after an update. Sessions of agents connect again by themselves.
    @discardableResult
    public func restartService() -> Task<Void, Never> {
        runService("Could not restart the service") { [self] in
            try await checkThatItCanStart()
            try await findService()
            if let daemon, !keepsRunning {
                try await daemon.stopForHandoff()
            } else {
                _ = try await backend.restartService()
            }
        }
    }

    /// The service runs in the background, also when the app is closed. For a toggle in the settings, which nobody should
    /// use while `service` is nil: the first look can fail.
    public var keepsRunning: Bool { service?.installed ?? false }

    /// Looks who runs the service when nobody has said so yet. A restart on a guess would leave the service of launchd as it is,
    /// and say that it has worked.
    private func findService() async throws {
        guard canKeepRunning, service == nil else { return }
        confirmed.service = try await backend.serviceStatus()
        publish()
    }

    /// Whether to offer that toggle. Not for an app on a private state folder.
    public var canKeepRunning: Bool { daemon?.supportsLaunchAgent ?? false }

    /// Keeps the service running without the app, or lets it stop together with the app. The task ends
    /// when the service answers again, so an app that wants to quit can wait for it and then read
    /// `keepsRunning`.
    @discardableResult
    public func setKeepsRunning(_ on: Bool) -> Task<Void, Never> {
        guard let daemon, daemon.supportsLaunchAgent else { return Task {} }
        return runService(on ? "Could not keep the service running in the background" : "Could not remove the background service",
                          edit: { $0.service?.installed = on }) { [self] in
            try await checkThatItCanStart()
            // Two services must never run at once: they would fight over the socket.
            if on {
                try await daemon.stopForHandoff()
                _ = try await backend.installService()
            } else {
                _ = try await backend.uninstallService()
                await bringUp(afterUninstall: true)
            }
        }
    }

    private func runService(_ failure: String, edit: Edit? = nil,
                            _ work: @escaping @MainActor () async throws -> Void) -> Task<Void, Never> {
        isServiceStarting = true
        return change(.global(.service), failure: failure, edit: edit) { [self] in
            isServiceStarting = true
            defer { isServiceStarting = false }
            do {
                try await work()
            } catch {
                // The old service may be gone already. Without this the agents would have none.
                await bringUp()
                throw error
            }
            await bringUp()
            guard try await backend.status().brokerReachable else { throw NoAnswer(reason: whyItEnded, socket: snapshot?.socketPath) }
        }
    }

    /// Nothing may stop a service that works and could not start again. This always asks, because what the page knows can be
    /// old: somebody has just repaired the problem, or has just made it, with a mistake in the settings file.
    private func checkThatItCanStart() async throws {
        guard let now = (try? await backend.status()) ?? snapshot, now.brokerReachable else { return }
        if let obstacle = now.attention.first(where: \.keepsServiceFromStarting) { throw WouldNotStart(problem: obstacle) }
    }

    private struct WouldNotStart: LocalizedError {
        let problem: AttentionItem
        var errorDescription: String? { "\(problem.title). The service still works, but \(problem.afterRestart)." }
    }

    private struct NoAnswer: LocalizedError {
        let reason: String?
        /// `<state folder>/run/mcpscope.sock`. The log is in `<state folder>/logs`.
        let socket: String?
        var errorDescription: String? {
            if let reason { return reason }
            let folder = socket.map { (($0 as NSString).deletingLastPathComponent as NSString).deletingLastPathComponent }
            let log = folder.map { " Its log can say why: \(($0 as NSString).abbreviatingWithTildeInPath)/logs/daemon.log" }
            return "The service does not answer.\(log ?? "")"
        }
    }
}

// MARK: - The command line tool

extension AppStore {
    /// Adds the `mcpscope` command to the user's shell, or removes it. `cliLink` says if it is there.
    /// With `cliLink.conflict` another file has its place. Then show that instead of the switch.
    @discardableResult
    public func setCommandLineTool(installed: Bool) -> Task<Void, Never> {
        let item = PendingItem.global(.commandLineTool)
        return change(item, failure: installed ? "Could not install the command line tool" : "Could not remove the command line tool",
                      edit: { $0.cliLink?.installed = installed }) { [self] in
            guard installed else { return try await backend.uninstallCLILink() }
            try await backend.installCLILink()
            let link = await backend.cliLinkStatus()
            guard !link.inShellPath else { return post(.success, "The command mcpscope works in new Terminal windows.", about: item) }
            let folder = ((link.linkPath as NSString).deletingLastPathComponent as NSString).abbreviatingWithTildeInPath
            post(.warning, "Your shell does not find the mcpscope command yet.",
                 detail: "Add \(folder) to the PATH in the settings of your shell.", about: item)
        }
    }
}

// MARK: - The cache

extension AppStore {
    /// Answers a read-only tool call from the cache when an agent asks the same again. A write to the
    /// same server clears its answers. `cache.tier2Enabled` says if this is on.
    @discardableResult
    public func setCachesReadOnlyResults(_ on: Bool) -> Task<Void, Never> {
        change(.global(.cache), failure: "Could not change the cache", edit: { $0.snapshot?.cache?.tier2Enabled = on }) { [self] in
            _ = try await backend.setTier2Cache(enabled: on)
        }
    }

    /// Forgets all cached answers, or only those of one server.
    @discardableResult
    public func clearCache(of server: String? = nil) -> Task<Void, Never> {
        change(.global(.cache), failure: "Could not clear the cache") { [self] in
            let count = try await backend.clearCache(server: server.map { self.server($0)?.brokerKey ?? $0 }).cleared
            guard count > 0 else { return post(.info, "Nothing was cached.", about: .global(.cache)) }
            post(.success, "Cleared \(count) cached \(count == 1 ? "answer" : "answers").", about: .global(.cache))
        }
    }
}

// MARK: - An old installation

extension AppStore {
    /// MCPScope 0.2 kept its files in other folders. Offer `migrateLegacyHome()` while they are there:
    /// the service does not start before that.
    public var hasLegacyHome: Bool { snapshot?.hasLegacyHome ?? false }

    /// Moves the files of an old installation to their new place, after a backup, and restarts the service.
    @discardableResult
    public func migrateLegacyHome() -> Task<Void, Never> {
        let item = PendingItem.global(.migration)
        return change(item, failure: "Could not move the files of the old version") { [self] in
            let result = try await backend.migrateHome(dryRun: false)
            isServiceStarting = daemon != nil
            defer { isServiceStarting = false }
            // The service must open the files at their new place.
            let warning = await daemon?.restartAfterMigration(using: backend)
            let count = result.migratedFiles.count, skipped = result.skipped.count
            let text = result.alreadyMigrated
                ? "The files of the old version are at their new place already."
                : "Moved \(count) \(count == 1 ? "file" : "files") of the old version."
            let details = [skipped == 0 ? nil : "\(skipped) \(skipped == 1 ? "file" : "files") did not move.", warning]
            post(warning == nil ? .success : .warning, text, detail: details.compactMap { $0 }.joined(separator: " "),
                 about: item, backupID: result.backupID)
        }
    }
}
