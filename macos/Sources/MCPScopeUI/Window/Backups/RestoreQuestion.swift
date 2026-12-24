import Foundation
import MCPScopeCore

/// The question before a restore. A restore takes back what one change did and nothing that came later: the files
/// of a repo get their saved content, global settings get only their entries back, and sign-ins, keys and other repos
/// stay as they are now.
public struct RestoreQuestion: Equatable, Sendable {
    public let title: String
    public let message: String
    public let button: String
    /// What the notice says afterwards.
    public let done: String

    /// For Undo right after a change, when nobody has read the list of backups yet.
    static let undo = RestoreQuestion(title: "Undo this change?", message: """
        MCPScope takes back only what this change did. Config files go back to how they were before it, and later edits \
        to them go away.

        Everything else stays as it is now. You can undo this too.
        """, button: "Undo", done: "The change is undone.")
}

extension RestoreQuestion {
    public init(_ backup: BackupRecord) {
        let time = backup.date.map { " (\(DayWords.short($0, inSentence: true)))" } ?? "", words = Words(backup)
        let message = [words.effect, words.files, words.kept + " You can undo this."].compactMap { $0 }.joined(separator: "\n\n")
        switch backup.reason {
        case .restoredRepo, .restoredImport, .restoredHome:
            self.init(title: "Undo this restore\(time)?", message: message, button: "Undo", done: "The restore is undone.")
        default:
            self.init(title: "Take back “\(backup.change)”\(time)?", message: message, button: "Restore", done: "Took back “\(backup.change)”.")
        }
    }
}

/// The three parts of the message. The first says what happens to the servers and repos.
private struct Words {
    let effect: String?
    let files: String?
    var kept = "Other repositories, sign-ins and keys stay as they are now."

    init(_ backup: BackupRecord) {
        let agents = Set(backup.files.filter(\.isGlobal).compactMap(\.agent)).sorted().formatted(.list(type: .and))
        let global = agents.isEmpty ? nil : "the global settings of \(agents)"
        var parts = [Words.sentence(about: backup.files.filter { !$0.isGlobal }), global.map { "In \($0), only the changes of MCPScope go back." }]
        let before = "gets back the agents and switches that it had before, or leaves MCPScope if it was not connected then."
        switch backup.reason {
        case let .connectedRepo(slug):
            effect = "\(slug) \(before) Servers that came with it leave too, unless a repository uses them."
        case let .restoredRepo(slug):
            effect = "\(slug) \(before)"
            // The backup of a restore does not say which files the restore made.
            if backup.items.contains(where: { $0.kind == "repo_stub" && $0.entryType == "absent" }) {
                parts.append("Config files that the restore made go away, unless they have other entries now.")
            }
        case let .madeReadOnly(slug):
            effect = "\(slug) gets back the agents and switches that it had, and MCPScope writes its config files again."
        case let .disconnectedRepo(slug):
            effect = "\(slug) is connected again, with the agents and switches that it had."
        case .importedServers:
            effect = "The servers and keys that this import added leave MCPScope, except servers that a repository uses now."
            parts = [global.map { "The entries that it removed from \($0) come back." }]
            kept = "Repositories, sign-ins and other keys stay as they are now."
        case .restoredImport:
            effect = "The servers and keys that the restore removed come back."
            parts = [global.map { "The entries that it put back into \($0) go away again." }]
            kept = "Repositories, sign-ins and other keys stay as they are now."
        case .movedHome, .restoredHome:
            // The new folder is in use, so only the repos go back.
            effect = nil
            parts = ["The config files of your repositories go back to how they were before, and later edits go away."]
            kept = "MCPScope stays in its new folder, with all repositories, sign-ins and keys."
        }
        let sentences = parts.compactMap { $0 }
        files = sentences.isEmpty ? nil : sentences.joined(separator: " ")
    }

    /// Nil when the change touched no file of a repo.
    private static func sentence(about files: [BackedUpFile]) -> String? {
        let saved = files.filter { !$0.wasNew }.count
        let back = saved == 1 ? "1 config file goes back to how it was" : "\(saved) config files go back to how they were"
        // A file that somebody else uses by now stays, without the entries of MCPScope.
        let new = "New config files go away, unless they have other entries now."
        switch (saved > 0, saved < files.count) {
        case (false, false): return nil
        case (false, true): return new
        case (true, let hasNew): return back + ", and later edits go away." + (hasNew ? " " + new : "")
        }
    }
}
