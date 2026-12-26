import Foundation
import MCPScopeCore

/// The servers that the agents on this Mac already use, and which of them the user wants to import.
///
/// Read it from `AppStore.imports`, and change it with `setImport(_:selected:)` and the methods next
/// to it.
public struct ImportDraft: Equatable, Sendable {
    /// What MCPScope found. Show its `candidates` and `warnings`. `projectHints` names repos whose
    /// servers are in the config of an agent. Scan those folders to connect them.
    public let plan: OnboardPlan
    /// MCPScope may copy keys from the global configs into its encrypted vault. Servers that need
    /// this can be selected only while it is on.
    public internal(set) var storesSecrets = false {
        didSet { chosen = storesSecrets ? chosen.union(secretIDs) : chosen.subtracting(secretIDs) }
    }
    /// The imported servers leave the global configs of the agents, after a backup.
    public internal(set) var removesGlobalEntries = false
    var chosen: Set<String>

    /// The choices of `old` stay for the servers that are still there. The two options count only for the
    /// list that the user has seen, so they start again when it is another one.
    init(plan: OnboardPlan, after old: ImportDraft? = nil) {
        self.plan = plan
        chosen = Set(plan.candidates.filter { $0.importable && !$0.alreadyInCatalog }.map(\.id))
        guard let old else { return }
        chosen = chosen.subtracting(old.plan.candidates.map(\.id)).union(old.chosen)
        if old.plan.candidates == plan.candidates {
            (storesSecrets, removesGlobalEntries) = (old.storesSecrets, old.removesGlobalEntries)
        }
    }

    private var secretIDs: [String] {
        plan.candidates.filter { !$0.alreadyInCatalog && !$0.importable && $0.vaultImportable }.map(\.id)
    }

    /// Whether the user can select this server. If not, its `skipExplanation` says why.
    public func canSelect(_ candidate: OnboardCandidate) -> Bool {
        !candidate.alreadyInCatalog && (candidate.importable || storesSecrets && candidate.vaultImportable)
    }
    public func isSelected(_ candidate: OnboardCandidate) -> Bool {
        canSelect(candidate) && chosen.contains(candidate.id)
    }
    public var selected: [OnboardCandidate] { plan.candidates.filter(isSelected) }
    /// For a button that changes between Select All and Select None.
    public var isEverythingSelected: Bool { !selected.isEmpty && selected.count == plan.candidates.filter(canSelect).count }

    /// Whether to show the option `storesSecrets`.
    public var offersSecrets: Bool { plan.candidates.contains { !$0.alreadyInCatalog && $0.vaultImportable } }
    /// Whether to show the option `removesGlobalEntries`. MCPScope removes only servers that it signs
    /// in to itself, and only from agents that it can give them back to.
    public var offersRemoval: Bool {
        selected.contains { candidate in
            ["broker", "vaulted_header"].contains(candidate.suggestedAuthTier)
                && candidate.sources.contains { ["claude", "codex", "agy"].contains($0.vendor) }
        }
    }
}

extension AppStore {
    /// Looks for servers in the global configs of the agents. It only reads, and it does not touch
    /// folders that make macOS ask for permission. The result is in `imports`. For a new user the store
    /// does this by itself.
    @discardableResult
    public func loadImports() -> Task<Void, Never> {
        load(\.imports) { [self] in try await settled { try await readImports() } }
    }

    private func readImports() async throws -> ImportDraft {
        let plan = try await backend.onboardPlan()
        return ImportDraft(plan: plan, after: imports.value)
    }

    /// Selects a server for the import or leaves it out.
    public func setImport(_ candidate: OnboardCandidate, selected: Bool) {
        if selected {
            imports.value?.chosen.insert(candidate.id)
        } else {
            imports.value?.chosen.remove(candidate.id)
        }
    }

    /// Selects every server that can be selected, or none.
    public func setAllImports(selected: Bool) {
        guard let draft = imports.value else { return }
        imports.value?.chosen = selected ? Set(draft.plan.candidates.filter(draft.canSelect).map(\.id)) : []
    }

    /// Lets MCPScope copy keys into its vault, and selects the servers that need this.
    public func setImportStoresSecrets(_ on: Bool) {
        imports.value?.storesSecrets = on
    }

    /// Removes the imported servers from the global configs of the agents. The store asks again before
    /// it does that.
    public func setImportRemovesGlobalEntries(_ on: Bool) {
        imports.value?.removesGlobalEntries = on
    }

    /// Adds the selected servers to the catalog. They are off in every repo until the user turns them on.
    ///
    /// When the global configs changed after the check, nothing is imported. The store shows the new list
    /// and asks the user to review it.
    public func importSelected() {
        // An import uses up its plan, so a second click could only fail.
        guard let draft = imports.value, !draft.selected.isEmpty, !isPending(.global(.importing)) else { return }
        guard draft.removesGlobalEntries, draft.offersRemoval else {
            runImport(draft, removing: false)
            return
        }
        let only = draft.selected.count == 1 ? draft.selected[0].name : nil
        ask("Add \(only ?? "these servers") and remove \(only == nil ? "them" : "it") from your global settings?",
            "MCPScope makes a backup first. Then it removes \(only ?? "the chosen remote servers") from the global settings of Claude Code, "
                + "Codex and Antigravity. Every repository that MCPScope does not manage loses \(only == nil ? "them" : "it").\n\n"
                + "\(only == nil ? "Local servers stay. " : "")The settings of Cursor, VS Code and Claude Desktop do not change.",
            button: "Import and Remove", isDestructive: true, about: .global(.importing)) { [self] in
            runImport(draft, removing: true)
        }
    }

    private func runImport(_ draft: ImportDraft, removing: Bool) {
        change(.global(.importing), failure: "Could not import the servers") { [self] in
            do {
                let result = try await backend.onboardApply(
                    planSHA: draft.plan.planSHA256, servers: draft.selected.map(\.id).sorted(),
                    vaultHeaders: draft.storesSecrets, pruneGlobal: removing
                )
                expireFoundRepos()
                let count = result.importedServers.count, secrets = result.vaultedServers.count, them = count == 1 ? "it" : "them"
                let next = "Turn \(them) on in a repository to use \(them)."
                    + (secrets == 0 ? "" : " \(secrets) \(secrets == 1 ? "key is" : "keys are") in the key store now.")
                // The page has shown the other warnings before the import, and it still does.
                let news = (result.warnings ?? []).filter { draft.plan.warnings?.contains($0) != true }
                    + (result.skippedServers.isEmpty ? [] : ["MCPScope left out \(result.skippedServers.inWords)."])
                post(news.isEmpty ? .success : .warning, "Imported \(count) \(count == 1 ? "server" : "servers").",
                     detail: noticeDetail([next] + news), about: .global(.importing), backupID: result.backupID)
            } catch where isStaleImport(error) {
                // This plan can never succeed again.
                guard var draft = try? await readImports() else { throw error }
                (draft.storesSecrets, draft.removesGlobalEntries) = (false, false)
                imports.value = draft
                post(.warning, "The MCP settings changed since you looked.",
                     detail: "Here is the current state. Please check it and import again.", about: .global(.importing))
                return
            }
            // The import ends with the new list. With the old one its button would come back for a moment, and a click there could
            // only fail.
            if let draft = try? await readImports() { imports.value = draft } else { loadImports() }
            Task { await checkFoundRepos() }
        }
    }

    private func isStaleImport(_ error: any Error) -> Bool {
        let text = describe(error)
        return ["plan SHA mismatch", "sources changed before apply", "config changed during apply"].contains(where: text.contains)
    }
}
