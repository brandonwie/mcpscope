import Foundation
import MCPScopeCore

// What a change has left behind, for the lines below its notice. The tool ends well also when it leaves a file alone.

private let repairWords = "Repair it with: "

extension Notice {
    /// It has a command for the Terminal, which nobody wants to type.
    var namesRepair: Bool { detail?.contains(repairWords) == true }
}

extension FileNote {
    /// The repair of the tool is to use the user's own Claude Code settings instead of this file.
    var offersOwnClaudeSettings: Bool { repair?.hasSuffix("--claude-local-fallback") == true }

    /// The file, why it stays, and what helps.
    func line(byHand: String? = nil) -> String {
        let help = repair.flatMap { $0.isEmpty ? nil : repairWords + $0 } ?? byHand
        return "\((path as NSString).abbreviatingWithTildeInPath): \(reason)." + (help.map { " \($0)" } ?? "")
    }
}

extension RemoveRepoResult {
    var lines: [String] {
        let main = worktreeOf ?? ""
        return (main.isEmpty ? [] : ["It is a worktree of \(main), so its agents get the servers of \(main) now."]) + (left ?? []).map { $0.line() }
    }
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
