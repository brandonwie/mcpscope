import Foundation
import MCPScopeCore

/// The servers that the agents already have, as the Connect page lists them.
public struct ImportList: Equatable, Sendable {
    public struct Row: Equatable, Identifiable, Sendable {
        public let candidate: OnboardCandidate
        public let isSelected: Bool
        public let canSelect: Bool
        /// Why the user cannot choose it, or the name that it gets.
        public let note: String?

        public var id: String { candidate.id }
        public var agents: String { candidate.agents.inWords }
    }

    /// Servers that can be chosen come first, then those that need their key. This order depends only on the
    /// servers, so no choice of the user moves a row.
    public let rows: [Row]
    /// The servers that MCPScope knows already.
    public let known: [String]
    /// Each of them once. Two servers can have the same problem.
    public let warnings: [String]
    private let draft: ImportDraft

    public init(_ draft: ImportDraft) {
        self.draft = draft
        warnings = (draft.plan.warnings ?? []).reduce(into: []) { if !$0.contains($1) { $0.append($1) } }
        known = draft.plan.candidates.filter(\.alreadyInCatalog).map(\.id).sorted()
        rows = draft.plan.candidates.filter { !$0.alreadyInCatalog }
            .sorted { (Self.group($0), $0.name.lowercased(), $0.id) < (Self.group($1), $1.name.lowercased(), $1.id) }
            .map { candidate in
                Row(candidate: candidate, isSelected: draft.isSelected(candidate), canSelect: draft.canSelect(candidate),
                    note: Self.note(on: candidate, canSelect: draft.canSelect(candidate)))
            }
    }

    private static func group(_ candidate: OnboardCandidate) -> Int {
        candidate.importable ? 0 : candidate.vaultImportable ? 1 : 2
    }

    private static func note(on candidate: OnboardCandidate, canSelect: Bool) -> String? {
        if canSelect { return candidate.id == candidate.name ? nil : "MCPScope calls it \(candidate.id)." }
        if candidate.vaultImportable { return "This server needs its key. Turn on \u{201C}Also store the keys\u{201D}." }
        return candidate.skipExplanation ?? "MCPScope cannot add this server."
    }

    /// "7 servers found in Claude Code and Codex." Nil when the agents have none.
    public var summary: String? {
        let count = draft.plan.candidates.count
        guard count > 0 else { return nil }
        let agents = Set(draft.plan.candidates.flatMap(\.agents)).sorted()
        return "\(count) \(count == 1 ? "server" : "servers") found in \(agents.inWords)."
    }

    /// What MCPScope does with the files of the agents. Both sentences are short, so that no choice moves the list below.
    public var promise: String { removesEntries ? "An import changes these files." : "MCPScope only reads these files." }
    private var removesEntries: Bool { draft.removesGlobalEntries && draft.offersRemoval }

    /// What stands in the place of the list when nothing is in it.
    public var emptyText: String {
        switch known.count {
        case 0 where !warnings.isEmpty: return "MCPScope found no servers in the files that it could read."
        case 0: return "Your agents have no MCP servers in their global settings."
        case 1: return "\(known[0]) is in MCPScope already."
        default: return "All of them are in MCPScope already."
        }
    }

    /// Whether to offer all servers with one click.
    public var offersAll: Bool { rows.filter(\.canSelect).count > 1 }
    /// The servers that need the option to store keys: their names, or how many they are.
    public var withKeys: String {
        let names = rows.map(\.candidate).filter { !$0.importable && $0.vaultImportable }.map(\.name)
        return names.count > 3 ? "\(names.count) servers" : names.inWords
    }

    public var button: String {
        let count = draft.selected.count
        let title = count == 0 ? "Import" : "Import \(count) \(count == 1 ? "Server" : "Servers")"
        return removesEntries ? title + "…" : title
    }
    public var canImport: Bool { !draft.selected.isEmpty }
}

extension AppStore {
    /// Folders of repos that have servers in the settings of an agent. MCPScope has not opened them, so macOS
    /// asks nothing before the user picks one.
    public var folderHints: [String] {
        let connected = Set(repos.map(\.fullPath))
        return Set((imports.value?.plan.projectHints ?? []).map(\.repoPath))
            .subtracting(connected).subtracting([NSHomeDirectory(), "/", ""]).sorted()
    }
}
