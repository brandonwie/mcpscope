import Foundation
import MCPScopeCore

/// One line of the Health page about something that is not simply fine.
public struct HealthFinding: Identifiable, Equatable, Sendable {
    /// What the button beside it does.
    public enum Repair: Equatable, Sendable {
        /// The same as in the answer of the Overview and of the panel.
        case fix(AttentionItem)
        case signIn(String)
        case enterKey(String)
        case resume(String)
        /// Reads the state again.
        case readAgain
        case restartService
        /// Writes the entry of the background service again, with the program of this app.
        case repairService
        /// The service reads the list of servers again.
        case tellService
        case rewriteConfigFiles
        /// Moves the data out of the folders of an older version.
        case moveData
        /// Opens Connect with this folder. There the user sees its files before MCPScope changes one.
        case review(folder: String)
        case open(Route)
        case showInFinder(path: String)
    }

    /// A file that the line is about.
    public struct Place: Identifiable, Equatable, Sendable {
        public var id: String { "\(path) \(agent)" }
        public let path: String
        /// The agent that reads the file.
        public let agent: String
        /// Why MCPScope leaves the file alone.
        public var reason: String?
    }

    public let id: String
    /// Nil when nobody has to do anything.
    public let glyph: StateGlyph?
    public let title: String
    public var detail: String?
    public var places: [Place] = []
    public var repair: Repair?
    /// The command that does the same as the button. Without a button only this command repairs it.
    public var command: String?

    /// Nil when there is no button.
    public var button: String? {
        switch repair {
        case nil: return nil
        case let .fix(item): return glyph == .working ? "Open Again" : item.buttonTitle
        case .signIn: return glyph == .working ? "Open Again" : "Sign In"
        case .enterKey: return "Enter Key…"
        case .resume: return "Resume"
        case .readAgain: return "Try Again"
        case .restartService: return "Restart"
        case .repairService: return "Repair"
        case .tellService: return "Tell the Service"
        case .rewriteConfigFiles: return "Rewrite"
        case .moveData: return "Move Data…"
        case .review: return "Review…"
        case .open: return "Show Details"
        case .showInFinder: return "Show in Finder"
        }
    }

    /// The line for VoiceOver.
    var sentence: String { [glyph?.label, title, detail].compactMap { $0 }.joined(separator: ", ") }

    /// The place in the list: first what is wrong, then what the user has chosen, then what needs nobody.
    var rank: Int {
        switch glyph {
        case .critical: return 0
        // A sign-in that has started keeps its place.
        case .problem, .working: return 1
        case .paused: return 2
        case .fine, nil: return 3
        }
    }
}

extension HealthFinding {
    /// The words of a check are from the CLI, so they are the same in both. What stands after a colon, such as the
    /// text of an error or a list of folders, goes into the second line.
    /// - Parameter help: What the user can do. Without a button the CLI has the words for that too.
    init(_ check: DoctorCheck, glyph: StateGlyph? = .problem, help: String? = nil, repair: Repair? = nil) {
        let parts = (check.message ?? "\(check.title): \(check.detail)").trimmedSentence.components(separatedBy: ": ")
        let reason = parts.dropFirst().joined(separator: ": ")
        let detail = [reason, help ?? (repair == nil ? check.remediation : nil) ?? ""].filter { !$0.isEmpty }.joined(separator: "\n")
        self.init(id: check.name, glyph: glyph, title: parts[0], detail: detail.isEmpty ? nil : detail, repair: repair,
                  command: check.advisedCommand)
    }
}

extension AttentionItem {
    /// A newer status can also say that config files are old, or that somebody has changed them.
    var isAboutConfigFiles: Bool { ["files_old", "file_changed"].contains(code) }
}

extension DoctorCheck {
    /// The check wants Codex to trust the folders, but Codex has no settings file at all.
    var isAboutMissingCodexSettings: Bool {
        guard name == "codex.trust", result != .ok, let path = detail.firstMatch(of: #/(?:could not read|in) (.+?\.toml)/#)?.1 else { return false }
        return !FileManager.default.fileExists(atPath: (String(path) as NSString).expandingTildeInPath)
    }

    /// The command at the end of the advice, for Copy Command. Nil when there is none, or a list of several.
    var advisedCommand: String? {
        guard let command = remediation?.firstMatch(of: #/: ((?:mcpscope|cp|mv|chmod) .+)$/#)?.1 else { return nil }
        return command.ranges(of: "mcpscope ").count > 1 ? nil : String(command)
    }
}

extension String {
    /// Without the full stop at the end, for a title.
    fileprivate var trimmedSentence: String { hasSuffix(".") ? String(dropLast()) : self }
}
