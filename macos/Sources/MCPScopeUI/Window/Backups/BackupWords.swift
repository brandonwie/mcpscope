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
        // Version 0.2 never says if a change was finished. Its backups hold none of MCPScope's own records, and it
        // made no backup for the newer kinds of changes.
        let canSay = items.contains { ["receipt", "vault", "source"].contains($0.kind) }
            || ["read_only", "disconnect", "restore"].contains(kind)
        if completedAt != nil || !canSay { return .finished }
        return restoredAt == nil ? .unfinished : .takenBack
    }

    /// What happened, such as "Connected web-app" or "Connecting web-app failed".
    public var changeTitle: String {
        switch outcome {
        case .finished: return change
        case .takenBack: return change + " failed"
        case .unfinished: return change + " did not finish"
        }
    }

    /// The change without how it ended: "Connected web-app", or "Connecting web-app" when it did not finish.
    var change: String {
        let done: String, doing: String
        switch reason {
        case let .connectedRepo(slug): (done, doing) = ("Connected \(slug)", "Connecting \(slug)")
        case let .madeReadOnly(slug): (done, doing) = ("Made \(slug) read only", "Making \(slug) read only")
        case let .disconnectedRepo(slug): (done, doing) = ("Disconnected \(slug)", "Disconnecting \(slug)")
        case .importedServers: (done, doing) = ("Imported servers", "Importing servers")
        case .movedHome: (done, doing) = ("Moved the old data folders", "Moving the old data folders")
        case let .restoredRepo(slug): (done, doing) = ("Restored \(slug)", "Restoring \(slug)")
        case .restoredImport: (done, doing) = ("Took back an import", "Taking back an import")
        case .restoredHome: (done, doing) = ("Took back the move of the old data", "Taking back the move of the old data")
        }
        return outcome == .finished ? done : doing
    }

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

    /// A change that was taken back already leaves nothing to restore.
    public var canRestore: Bool { outcome != .takenBack }

    public var files: [BackedUpFile] {
        let paths = Set(configFiles)
        return items.filter { paths.contains($0.originalPath) }.map(BackedUpFile.init)
    }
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

    init(_ item: BackupItem) {
        path = item.originalPath
        isGlobal = item.kind == "global_config"
        wasNew = item.entryType == "absent"
        let vendor = item.vendor.flatMap { $0.isEmpty ? nil : $0 } ?? BackedUpFile.vendor(of: path)
        agent = vendor.map(Agent.name(of:))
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
