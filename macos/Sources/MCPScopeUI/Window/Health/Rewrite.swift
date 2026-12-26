import Foundation
import MCPScopeCore

/// What Rewrite has done with the config files, in words.
public struct Rewrite: Equatable, Sendable {
    public let written: Int
    /// The files that MCPScope has not written, because somebody else has changed or made them.
    public let left: [ConfigFile]
    /// Why MCPScope could not write one of the others. It has not come to the files after that one.
    public let problem: String?

    public init(_ report: ConfigFilesReport) {
        written = report.files.filter { ["updated", "removed"].contains($0.status) }.count
        left = report.files.filter(\.isLeftAlone)
        problem = report.problem
    }

    public var title: String {
        if problem != nil { return "Could not rewrite all config files." }
        let stay = left.count == 1 ? "stays as it is" : "stay as they are"
        if left.isEmpty { return "The config files of all repositories are up to date." }
        return written == 0 ? "\(ConfigFile.count(left.count)) \(stay)." : "Rewrote \(ConfigFile.count(written)). \(left.count) \(stay)."
    }

    /// Why it did not work, and which files stay as they are. Nil when all files are new.
    public var detail: String? { noticeDetail([problem].compactMap { $0 } + left.map(Rewrite.reason)) }

    private static func reason(_ file: ConfigFile) -> String {
        let path = (file.path as NSString).abbreviatingWithTildeInPath
        return file.state == .changedByHand ? "\(path) was changed by hand." : "\(path): \(file.detail ?? "MCPScope did not make it")."
    }
}

extension ConfigFile {
    /// "1 config file" or "15 config files".
    static func count(_ number: Int) -> String { number == 1 ? "1 config file" : "\(number) config files" }

    /// What the Overview and Health say about the files that MCPScope must write again.
    static func outOfDate(_ number: Int) -> String { count(number) + (number == 1 ? " is out of date" : " are out of date") }

    /// MCPScope does not write over these files, so a person has to look at them.
    static func needLook(_ number: Int) -> String { number == 1 ? "needs a look" : "need a look" }
}

/// The lines of a list below a notice, which has room for six. Nil when there are none.
func noticeDetail(_ lines: [String]) -> String? {
    let shown = lines.count > 6 ? lines.prefix(5) + ["And \(lines.count - 5) more."] : lines[...]
    return shown.isEmpty ? nil : shown.map(\.withoutRestoreCommand).joined(separator: "\n")
}
