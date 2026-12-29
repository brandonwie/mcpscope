import Foundation
import MCPScopeCore

/// The question before a restore. A restore takes back what one change did and nothing that came later: in a config file
/// that somebody has edited since then, only the entries of the change go back. Sign-ins, keys and other repos stay as
/// they are now.
public struct RestoreQuestion: Equatable, Sendable {
    public let title: String
    public let message: String
    public let button: String
    /// What the notice says afterwards.
    public let done: String

    /// For Undo when MCPScope cannot read the backup. It says only what is true for every change.
    static let undo = RestoreQuestion(title: "Undo this change?", message: """
        MCPScope takes back only what this change did. Everything else stays as it is now.

        You can undo this too.
        """, button: "Undo", done: "The change is undone.")
}

extension RestoreQuestion {
    /// - Parameter isUndo: The user asks right after the change, so its time would say nothing new.
    public init(_ backup: BackupRecord, isUndo: Bool = false) {
        let words = Words(backup), time = isUndo ? nil : backup.date.map { " (\(DayWords.short($0, inSentence: true)))" }
        let last = [words.kept, "You can undo this."].compactMap { $0 }.joined(separator: " ")
        let isRestore = backup.kind == "restore"
        let change = words.title ?? "Take back “\(backup.change)”"
        title = (isRestore ? "Undo this restore" : isUndo ? "Undo \(backup.doing)" : change) + (time ?? "") + "?"
        message = [words.effect, words.files, last].compactMap { $0 }.joined(separator: "\n\n")
        button = isRestore || isUndo ? "Undo" : "Restore"
        done = isRestore ? "The restore is undone." : words.done ?? "Took back “\(backup.change)”."
    }
}

/// The three parts of the message. The first says what happens to the servers and repos.
private struct Words {
    let effect: String?
    let files: String?
    var kept: String? = "Other repositories, sign-ins and keys stay as they are now."
    /// What the notice says afterwards, when the name of the change would promise too much.
    var done: String?
    /// The question, when there is no change to take back.
    var title: String?

    init(_ backup: BackupRecord) {
        let agents = Set(backup.files.filter(\.isGlobal).compactMap(\.agent)).sorted().inWords
        let global = agents.isEmpty ? nil : "the global settings of \(agents)"
        var parts = [Words.sentence(about: backup.files.filter { !$0.isGlobal }), global.map { "In \($0), only the changes of MCPScope go back." }]
        let before = "gets back the agents and switches that it had before, or leaves MCPScope if it was not connected then."
        let lost = backup.lostServers, isOne = lost.count == 1, isOneFile = backup.files.count == 1
        let servers = lost.isEmpty ? "Your servers" : lost.inWords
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
        case let .changedAgents(slug):
            effect = "\(slug) gets back the agents that it had. A server that this change opened for an agent closes again, "
                + "also in other repositories, unless a newer repository needs it."
            // The backup can also have files of these other repositories, so nobody counts the files.
            parts = ["The config files of \(slug) go back to how they were, but later edits stay."]
            kept = "Everything else stays as it is now."
        case let .copiedServers(slug):
            title = "Restore missing servers in \(slug)"
            effect = "MCPScope puts back only the missing entries from this copy. Later edits stay."
            parts = []
            done = "Restored the missing servers in \(slug)."
        case let .lostServers(slug):
            title = "Put back the lost \(isOne ? "server" : "servers") of \(slug)"
            effect = "\(servers) \(isOne ? "comes" : "come") back into the \(isOneFile ? "file" : "files") that Git or somebody else replaced or deleted. "
                + "What \(isOneFile ? "this file has" : "these files have") now stays."
            parts = []
            kept = "Everything else stays as it is now."
            done = "The lost \(isOne ? "server of \(slug) is" : "servers of \(slug) are") back."
        case let .foundServers(slug):
            effect = "\(servers) \(isOne ? "leaves" : "leave") the config \(isOneFile ? "file" : "files") of \(slug) again, and later edits stay."
            parts = []
            kept = "Everything else stays as it is now."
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
            parts = ["The config files of your repositories go back to how they were before, but later edits stay."]
            kept = "MCPScope stays in its new folder, with all repositories, sign-ins and keys."
            done = "The config files are as they were before the move."
        case let .removedServer(name):
            effect = ["\(name) comes back, in the repositories that used it.",
                      backup.keysRel?.isEmpty == false || backup.items.contains { $0.kind == "vault" } ? "Its saved key comes back too." : nil,
                      backup.signedOut == true ? "Then sign in to it again." : nil].compactMap { $0 }.joined(separator: " ")
            parts = [backup.files.isEmpty ? nil : "Their config files get its entry again, and later edits stay."]
            kept = "Other servers, sign-ins and keys stay as they are now."
        case let .restoredServer(name):
            effect = "\(name) leaves MCPScope again, unless another repository uses it now or somebody changed it."
            parts = [backup.files.isEmpty ? nil : "The config files lose its entry again, and later edits stay."]
            kept = "Other servers, sign-ins and keys stay as they are now."
        case .startedOver:
            effect = "All old settings come back: servers, repositories and switches. What you have added since then stays."
            parts = []
            kept = "Config files, sign-ins and keys stay as they are now."
        case .restoredSettings:
            effect = "The settings from before the restore come back. What you have added since then stays."
            parts = []
            kept = "Config files, sign-ins and keys stay as they are now."
        case let .trustedRepo(slug):
            effect = "Codex ignores the settings of \(slug) again."
            kept = "Everything else stays as it is now."
            done = effect
        case let .restoredTrust(slug):
            effect = "Codex uses the settings of \(slug) again."
            kept = "Everything else stays as it is now."
        case let .restoredGlobalServer(name):
            effect = "MCPScope brings back the Global setting and selected agents that \(name) had before this restore."
            kept = "Other servers, sign-ins and keys stay as they are now."
        case let .globalServer(name):
            effect = "MCPScope takes back the global change for \(name)."
            kept = "Other servers, sign-ins and keys stay as they are now."
        case .other:
            effect = "This app does not know this kind of change, so it cannot say what comes back."
            parts = []
            kept = nil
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
        case (true, let hasNew): return back + ", but later edits stay." + (hasNew ? " " + new : "")
        }
    }
}
