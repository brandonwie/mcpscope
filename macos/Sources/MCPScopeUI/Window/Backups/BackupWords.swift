import Foundation
import MCPScopeCore

// A backup in words for people.
extension BackupRecord {
    /// How the change ended that this backup is from.
    public enum Outcome: Equatable, Sendable {
        case finished
        /// It failed, and it was taken back.
        case takenBack
        /// It failed, or MCPScope was stopped in the middle of it. A part of it can be left.
        case unfinished
    }

    public var outcome: Outcome {
        // Version 0.2 never says if a change was finished. Its backups hold none of MCPScope's own records.
        let canSay = isNewKind || items.contains { ["receipt", "vault", "source"].contains($0.kind) }
        if completedAt != nil || !canSay { return .finished }
        return restoredAt == nil ? .unfinished : .takenBack
    }

    /// What happened, such as "Connected web-app" or "Connecting web-app failed".
    public var changeTitle: String { outcome == .finished ? change : change + " failed" }

    /// The change without how it ended: "Connected web-app", or "Connecting web-app" when it failed.
    var change: String { outcome == .finished ? words.done : words.doing }

    /// The change inside a question, such as "connecting web-app".
    var doing: String { words.doing.prefix(1).lowercased() + words.doing.dropFirst() }

    private var words: (done: String, doing: String) {
        switch reason {
        case let .connectedRepo(slug): return ("Connected \(slug)", "Connecting \(slug)")
        case let .madeReadOnly(slug): return ("Made \(slug) read only", "Making \(slug) read only")
        case let .disconnectedRepo(slug): return ("Disconnected \(slug)", "Disconnecting \(slug)")
        case let .changedAgents(slug): return ("Changed agents of \(slug)", "Changing agents of \(slug)")
        case let .copiedServers(slug): return ("Copied your servers in \(slug)", "Copying your servers in \(slug)")
        case let .lostServers(slug): return ("Kept \(lost) of \(slug)", "Keeping \(lost) of \(slug)")
        case let .foundServers(slug): return ("Put back \(lost) of \(slug)", "Putting back \(lost) of \(slug)")
        case .importedServers: return ("Imported servers", "Importing servers")
        case .movedHome: return ("Moved the old data folders", "Moving the old data folders")
        case let .removedServer(name): return ("Removed \(name)", "Removing \(name)")
        case .startedOver: return ("Started over", "Starting over")
        case let .trustedRepo(slug): return ("Let Codex trust \(slug)", "Letting Codex trust \(slug)")
        case let .globalServer(name): return ("Changed global settings for \(name)", "Changing global settings for \(name)")
        case let .restoredRepo(name), let .restoredServer(name): return ("Restored \(name)", "Restoring \(name)")
        case let .restoredGlobalServer(name): return ("Restored Global for \(name)", "Restoring Global for \(name)")
        case .restoredImport: return ("Took back an import", "Taking back an import")
        case .restoredHome: return ("Took back the move of the old data", "Taking back the move of the old data")
        case .restoredSettings: return ("Brought the old settings back", "Bringing the old settings back")
        case let .restoredTrust(slug): return ("Took back Codex’s trust in \(slug)", "Taking back Codex’s trust in \(slug)")
        case let .other(slug): return ("Changed \(slug ?? "the settings")", "Changing \(slug ?? "the settings")")
        }
    }

    /// The servers of the user that went away with a config file, or that a restore put back.
    var lostServers: [String] { Set(items.flatMap(\.lostServers)).sorted() }
    private var lost: String { lostServers.count == 1 ? "a lost server" : "lost servers" }

    /// A few words beside the title. Nil when there is nothing more to say.
    public var note: String? {
        switch outcome {
        case .finished: return restoredDate.map { "\(restoredWord) \(DayWords.short($0, inSentence: true))" }
        case .takenBack: return "Taken back"
        case .unfinished: return nil
        }
    }

    /// What happened to the change later. The backup of a restore can only undo that restore.
    var restoredWord: String { kind == "restore" ? "Undone" : "Restored" }

    /// Whether a restore can help. The tool says it since version 0.4. For an older one: a change that was taken back leaves
    /// nothing to restore. When a later change of the same thing has worked, a restore of the failed one could only break
    /// what works now.
    public func canRestore(among all: [BackupRecord]) -> Bool {
        if let isRestorable { return isRestorable }
        // Older tools cannot tell us whether the original entry is still in place.
        if ahead == true && onlyCopyOf.isEmpty { return false }
        switch outcome {
        case .finished: return true
        case .takenBack: return false
        case .unfinished:
            guard let date else { return true }
            return !all.contains { $0.outcome == .finished && $0.subject == subject && $0.date.map { $0 > date } == true }
        }
    }

    /// The repo that the change was about. An import, a server and the settings have no folder.
    private var subject: String {
        if let globalServer { return "Global \(globalServer)" }
        return repoPath.isEmpty ? "\(repoSlug) \(server ?? "")" : repoPath
    }

    public var onlyCopyWarning: String? {
        onlyCopyOf.isEmpty ? nil : "This backup holds the only copy of \(onlyCopyOf.inWords)."
    }

    /// What a restore does, for the page. The question before it says more.
    public func explanation(canRestore: Bool) -> String {
        if !canRestore, outcome == .unfinished, let later {
            return "This change did not finish. Restore the later backup \(later) first."
        }
        if !canRestore, let whyNot { return whyNot }
        switch (outcome, reason) {
        case (.finished, .copiedServers):
            return canRestore ? "MCPScope made this copy in advance. A restore puts back missing servers and keeps later edits."
                : "MCPScope made this copy in advance because Git ignores the config files. There is nothing to restore now."
        case (.finished, .lostServers):
            let isOne = lostServers.count == 1, isOneFile = files.count == 1
            let gone = "Git or somebody else replaced or deleted \(isOneFile ? "this file" : "these files"). "
            let restore = "A restore puts your \(isOne ? "server" : "servers") back into \(isOneFile ? "it" : "them"), and you can undo it."
            return gone + restore
        case (.finished, _): return "A restore takes back only this change, and you can undo it."
        case (.takenBack, _): return "This change failed, and MCPScope took it back. There is nothing to restore."
        case (.unfinished, _) where !canRestore: return "This change did not finish, and a later one worked. There is nothing to restore."
        case let (.unfinished, .connectedRepo(slug)), let (.unfinished, .restoredRepo(slug)):
            return "This change did not finish. A restore puts back what was there before, and that disconnects \(slug) if it was not connected then."
        case (.unfinished, _): return "This change did not finish. A restore puts back what was there before."
        }
    }

    public var files: [BackedUpFile] {
        let paths = Set(configFiles)
        return items.filter { paths.contains($0.originalPath) || $0.isLost }.map(BackedUpFile.init)
    }
}

extension AppStore {
    /// Whether the page offers to restore this backup.
    public func canRestore(_ backup: BackupRecord) -> Bool { backup.canRestore(among: backups.value ?? []) }
}

/// A config file of an agent in a backup.
public struct BackedUpFile: Identifiable, Equatable, Sendable {
    public var id: String { path }
    public let path: String
    /// The heading above the file: the folder of the repo or worktree, or "Global Settings".
    public let group: String
    /// The path in that folder, such as `.codex/config.toml`. Global settings are in many places and keep the whole path.
    public let name: String
    /// The agent that reads the file. Nil when nobody can tell.
    public let agent: String?
    /// It belongs to all repos of the user, so a restore puts back single entries and not the whole file.
    public let isGlobal: Bool
    /// The file was not there before the change, so a restore removes it.
    public let wasNew: Bool
    /// The backup has only these servers of the file.
    public let lostServers: [String]

    init(_ item: BackupItem) {
        path = item.originalPath
        isGlobal = item.isGlobalConfig
        wasNew = item.entryType == "absent"
        let vendor = item.vendor.flatMap { $0.isEmpty ? nil : $0 } ?? BackedUpFile.vendor(of: path)
        agent = vendor.map(Agent.name(of:))
        lostServers = item.lostServers
        guard !isGlobal else {
            (group, name) = ("Global Settings", (path as NSString).abbreviatingWithTildeInPath)
            return
        }
        // Every agent keeps its files in a hidden folder at the top of the repo, or in a hidden file there.
        let parts = path.split(separator: "/", omittingEmptySubsequences: false)
        let start = parts.lastIndex { $0.hasPrefix(".") } ?? parts.count - 1
        group = (parts[..<start].joined(separator: "/") as NSString).abbreviatingWithTildeInPath
        name = parts[start...].joined(separator: "/")
    }

    /// The backup of an import names no agent, but every agent has its own path.
    private static func vendor(of path: String) -> String? {
        let known = [
            ("/.claude", "claude"), ("/.codex/", "codex"), ("/.cursor/", "cursor"), ("/.gemini/", "agy"),
            ("/opencode/", "opencode"), ("/Code/User/", "vscode"), ("/claude_desktop_config.json", "claude_desktop"),
        ]
        return known.first { path.contains($0.0) }?.1
    }
}

/// The backups of one day, newest first.
public struct BackupDay: Identifiable, Equatable, Sendable {
    public var id: Date { start }
    public let start: Date
    public let title: String
    public let backups: [BackupRecord]

    /// The newest day first.
    public static func days(of backups: [BackupRecord], now: Date = Date(), calendar: Calendar = .current) -> [BackupDay] {
        Dictionary(grouping: backups) { $0.date.map(calendar.startOfDay(for:)) ?? .distantPast }
            .sorted { $0.key > $1.key }
            .map { start, backups in
                BackupDay(start: start, title: start == .distantPast ? "Unknown date" : DayWords.day(start, now: now, calendar: calendar),
                          backups: backups.sorted { ($0.date ?? .distantPast) > ($1.date ?? .distantPast) })
            }
    }
}
