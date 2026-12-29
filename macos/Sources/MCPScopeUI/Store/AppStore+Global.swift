import Foundation
import MCPScopeCore

/// The verified outcome of applying a previewed global server change.
public enum GlobalApplyOutcome: Equatable, Sendable {
    case applied(GlobalServerResult)
    case blocked(GlobalServerResult)
    case stalePreview(String)
    case failed(String)
}

extension AppStore {
    /// Catalog servers sorted for the Global screen: Global ON first, then eligible servers, then blocked rows.
    public var globalCatalogServers: [CatalogServerRow] {
        servers.sorted { lhs, rhs in
            let leftRank = lhs.globalSortRank
            let rightRank = rhs.globalSortRank
            if leftRank != rightRank { return leftRank < rightRank }
            return lhs.name.localizedCaseInsensitiveCompare(rhs.name) == .orderedAscending
        }
    }

    /// Connectable agent IDs that `server` is allowed to run on globally.
    public func allowedGlobalAgents(for server: CatalogServerRow) -> [String] {
        guard let allowed = server.allowedAgents else { return Agent.connectable }
        let set = Set(allowed)
        return Agent.connectable.filter(set.contains)
    }

    /// Initial agent selection for enabling or updating `server` globally: uses `global_agents` from status
    /// (current selection when global/used, or CLI suggestion), falling back to all allowed connectable agents.
    public func initialGlobalAgents(for server: CatalogServerRow) -> [String] {
        let allowed = allowedGlobalAgents(for: server)
        let selected = Set(server.globalAgents)
        let matching = allowed.filter(selected.contains)
        return matching.isEmpty ? allowed : matching
    }

    /// Keep the saved switch fixed while any agent in the project uses Global.
    public func globalOwner(of server: RepoServerRow, in repo: RepoRow) -> String? {
        if let owner = server.coveredByGlobal { return owner }
        // A listed row already says which agents are covered.
        if repo.servers.contains(where: { $0.name == server.name }) { return nil }
        return globalOwner(ofCatalogServer: server.name, in: repo)
    }

    /// Also works before the first status refresh that includes the project row.
    public func globalOwner(ofCatalogServer name: String, in repo: RepoRow) -> String? {
        if let row = repo.servers.first(where: { $0.name == name }) {
            return row.coveredByGlobal
        }
        guard !repo.isReadOnly, !repo.vendors.isEmpty, let catalog = server(name) else { return nil }
        let owner = catalog.isGlobal ? catalog.name : catalog.coveredByGlobal
        guard let owner else { return nil }
        let agents = server(owner)?.globalAgents ?? catalog.globalAgents
        guard repo.vendors.contains(where: { agents.contains($0) && catalog.allowedAgents?.contains($0) != false }) else { return nil }
        return owner
    }

    /// True while Global manages at least one agent in this repository.
    public func isCoveredByGlobal(_ server: RepoServerRow, in repo: RepoRow) -> Bool {
        globalOwner(of: server, in: repo) != nil
    }

    /// Concise one-line summary of which repositories keep `server` on if Global is turned off.
    public func globalKeepersLine(for server: CatalogServerRow) -> String? {
        let keepers = server.projectOn
        if keepers.isEmpty {
            return server.isGlobal ? "Off in all projects when Global ends" : "Off in all projects"
        }
        let summary = keepers.count > 3
            ? "\(keepers.prefix(3).joined(separator: ", ")) and \(keepers.count - 3) more"
            : keepers.inWords
        return server.isGlobal ? "Stays on in \(summary) when Global ends" : "On in \(summary)"
    }

    /// Runs a read-only `--dry-run` preview of turning `server` on or off globally.
    public func previewGlobal(
        server: String,
        enabled: Bool,
        agents: [String] = [],
        replace: Bool = false
    ) async throws -> GlobalServerResult {
        let orderedAgents = enabled ? Agent.connectable.filter(Set(agents).contains) : []
        return try await backend.setGlobal(
            server: server,
            enabled: enabled,
            agents: orderedAgents,
            replace: enabled && replace,
            planSHA: nil,
            dryRun: true
        )
    }

    /// Applies a previously previewed global change using its latest `planSHA256`.
    /// Never applies if blocked, never reports false success, refreshes status, and posts a notice with `backupID`
    /// so the existing undo path can restore the change.
    @discardableResult
    public func applyGlobal(
        preview: GlobalServerResult,
        replaceApproved: Bool = false
    ) -> Task<GlobalApplyOutcome, Never> {
        guard !preview.isBlocked else {
            return Task { .blocked(preview) }
        }
        guard !preview.planSHA256.isEmpty else {
            return Task { .stalePreview("This preview is missing a plan hash. Refresh the preview and try again.") }
        }
        let orderedAgents = preview.enabled ? Agent.connectable.filter(Set(preview.agents).contains) : []
        if preview.enabled, orderedAgents.isEmpty {
            return Task { .failed("Select at least one agent before turning \(preview.server) on globally.") }
        }
        let wasGlobal = server(preview.server)?.isGlobal == true
        let item = PendingItem.server(preview.server)
        let failureTitle = preview.enabled
            ? (wasGlobal ? "Could not update global agents for \(preview.server)" : "Could not turn \(preview.server) on globally")
            : "Could not turn \(preview.server) off globally"

        @MainActor final class OutcomeBox {
            var outcome: GlobalApplyOutcome = .failed("The global change did not finish.")
        }
        let box = OutcomeBox()

        let task = change(item, failure: failureTitle) { [self] in
            do {
                let result = try await backend.setGlobal(
                    server: preview.server,
                    enabled: preview.enabled,
                    agents: orderedAgents,
                    replace: preview.enabled && replaceApproved,
                    planSHA: preview.planSHA256,
                    dryRun: false
                )
                guard !result.dryRun else {
                    box.outcome = .failed("MCPScope only previewed the change and did not apply it.")
                    return
                }
                guard !result.isBlocked else {
                    box.outcome = .blocked(result)
                    return
                }
                guard result.enabled == preview.enabled else {
                    box.outcome = .failed("MCPScope reported an unexpected global state for \(preview.server).")
                    return
                }
                connectionTests = connectionTests.filter { $0.key.server != preview.server }
                if backups.value != nil { loadBackups() }
                if configFiles.value != nil { loadConfigFiles() }
                if imports.value != nil { loadImports() }
                Task { await checkFoundRepos() }
                postGlobalApplied(result, wasGlobal: wasGlobal, item: item)
                box.outcome = .applied(result)
            } catch is CancellationError {
                box.outcome = .failed("The change was cancelled.")
            } catch {
                let message = describe(error)
                if Self.isStaleGlobalPreviewError(message) {
                    box.outcome = .stalePreview(message)
                } else {
                    box.outcome = .failed(message)
                }
            }
        }
        return Task {
            await task.value
            return box.outcome
        }
    }

    /// True when the CLI error indicates that config files or settings changed since the dry-run preview.
    public static func isStaleGlobalPreviewError(_ message: String) -> Bool {
        let lower = message.lowercased()
        return lower.contains("plan-sha")
            || lower.contains("changed after the preview")
            || lower.contains("plan_sha")
            || lower.contains("plan sha")
            || lower.contains("changed since")
            || lower.contains("stale")
            || (lower.contains("preview") && lower.contains("mismatch"))
    }

    private func postGlobalApplied(_ result: GlobalServerResult, wasGlobal: Bool, item: PendingItem) {
        let title: String
        var details: [String] = []
        if result.enabled {
            title = wasGlobal ? "Updated global agents for \(result.server)." : "\(result.server) is on globally."
            if !result.agents.isEmpty {
                details.append("Active for \(result.agents.map(Agent.name(of:)).inWords).")
            }
        } else {
            title = "\(result.server) is off globally."
            if !result.projectOn.isEmpty {
                details.append("Still on in \(result.projectOn.inWords) via repository settings.")
            }
        }
        details += result.notes.map { $0.withoutBackticks.asSentence }
        post(.success, title, detail: details.isEmpty ? nil : details.joined(separator: "\n"), about: item, backupID: result.backupID)
    }
}

private extension CatalogServerRow {
    var globalSortRank: Int {
        if isGlobal { return 0 }
        if globalBlockReason == nil { return 1 }
        return 2
    }
}

extension RepoServerRow {
    /// An absent switch disappears from the project when Global is turned off.
    var savedProjectLabel: String {
        switch savedEnabled {
        case true: return "Restores on"
        case false: return "Restores off"
        case nil: return "Leaves project list"
        }
    }

    func partialScope(in repo: RepoRow) -> String? {
        guard partialGlobalBy != nil else { return nil }
        let project = repo.vendors.filter { !globalAgents.contains($0) && allowedAgents?.contains($0) != false }
        let state = savedEnabled == nil ? "no project entry" : enabled ? "on in project" : "off in project"
        return "Global for \(globalAgents.map(Agent.name(of:)).inWords) · \(project.map(Agent.name(of:)).inWords) \(state)"
    }
}
