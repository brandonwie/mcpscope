import Foundation
import MCPScopeCore

// What a change has left behind, for the lines below its notice. The tool ends well also when it leaves a file alone.

private let repairWords = "Repair it with: "

extension Notice {
    /// It has a command for the Terminal, which nobody wants to type.
    var namesRepair: Bool { detail?.contains(repairWords) == true }
}

extension AppStore {
    /// The repo of the first of these files that the Connect page can repair, as the command of the tool does.
    func repoToReview(for files: [FileNote]?) -> String? {
        files?.first { $0.repair?.hasPrefix("mcpscope adopt ") == true }.flatMap { file in
            repos.first { file.path.hasPrefix($0.fullPath + "/") }?.slug
        }
    }
}

extension FileNote {
    /// The repair of the tool is to use the user's own Claude Code settings instead of this file.
    var offersOwnClaudeSettings: Bool { repair?.hasSuffix("--claude-local-fallback") == true }

    /// The file, why it stays, and what helps.
    func line(byHand: String? = nil) -> String { line(place, byHand) }

    /// The same about a file that could not get these servers.
    func line(without servers: String) -> String {
        line("\(place) is out of date, so \(agent.isEmpty ? "its agents do" : "\(Agent.name(of: agent)) does") not get \(servers) there", nil)
    }

    private var place: String { (path as NSString).abbreviatingWithTildeInPath }
    private func line(_ what: String, _ byHand: String?) -> String {
        let help = repair.flatMap { $0.isEmpty ? nil : repairWords + $0 } ?? byHand
        return "\(what): \(reason)." + (help.map { " \($0)" } ?? "")
    }
}

extension RemoveRepoResult {
    var lines: [String] {
        let main = worktreeOf ?? ""
        return (main.isEmpty ? [] : ["It is a worktree of \(main), so its agents get the servers of \(main) now."])
            + (blockedFiles ?? []).map { $0.line(without: "them") } + (notes ?? []) + (left ?? []).map { $0.line() }
    }
    /// Not everything went as one expects.
    var isIncomplete: Bool { ![blockedFiles ?? [], left ?? []].allSatisfy(\.isEmpty) || notes?.isEmpty == false }
}

extension DisallowResult {
    var lines: [String] {
        [stillRuns?.withCapital, changedRepos.isEmpty ? nil : "Agents in \(changedRepos.inWords) start it themselves, in new sessions.",
         outdated?.withCapital].compactMap { $0 }
            + (left ?? []).map { $0.line(without: server) } + (notes ?? [])
    }
    var isIncomplete: Bool { left?.isEmpty == false || notes?.isEmpty == false || stillRuns != nil || outdated != nil }
}

extension RemoveServerResult {
    var lines: [String] { (skipped ?? []) + (left ?? []).map { $0.line(byHand: "Take \(server) out of it by hand.") } }
}

extension AgentsResult {
    /// The files with a detail: MCPScope left its entries in them, or took out what somebody had changed.
    private var notes: [ConfigFile] { files?.files.filter { $0.detail?.isEmpty == false } ?? [] }
    var lines: [String] { notes.map { "\(($0.path as NSString).abbreviatingWithTildeInPath): \($0.detail ?? "")." } }
    var leavesFiles: Bool { notes.contains { $0.status == "kept" } }
}
