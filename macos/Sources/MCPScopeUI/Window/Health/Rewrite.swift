import Foundation
import MCPScopeCore

/// What Rewrite has done with the config files, in words.
public struct Rewrite: Equatable, Sendable {
    public let written: Int
    /// The files that MCPScope has not written, because somebody else has changed or made them.
    public let left: [ConfigFile]

    public init(_ report: ConfigFilesReport) {
        written = report.files.filter { ["updated", "removed"].contains($0.status) }.count
        left = report.files.filter(\.isLeftAlone)
    }

    public var title: String {
        func files(_ count: Int) -> String { count == 1 ? "1 config file" : "\(count) config files" }
        let stay = left.count == 1 ? "stays as it is" : "stay as they are"
        if left.isEmpty { return "The config files of all repositories are up to date." }
        return written == 0 ? "\(files(left.count)) \(stay)." : "Rewrote \(files(written)). \(left.count) \(stay)."
    }

    /// Which files stay as they are, and why. Nil when there are none.
    public var detail: String? { noticeDetail(left.map(Rewrite.reason)) }

    private static func reason(_ file: ConfigFile) -> String {
        let path = (file.path as NSString).abbreviatingWithTildeInPath
        switch file.state {
        case .changedByHand: return "\(path) was changed by hand."
        case .sharedInGit: return "\(path) is shared in Git."
        default: return "\(path): \(file.detail ?? "MCPScope did not make it")."
        }
    }
}

extension ConfigFile {
    /// MCPScope does not write over this file, so a person has to look at it.
    var isLeftAlone: Bool { [.changedByHand, .foreign, .sharedInGit].contains(state) }
}

/// The lines of a list below a notice, which has room for six. Nil when there are none.
func noticeDetail(_ lines: [String]) -> String? {
    let shown = lines.count > 6 ? lines.prefix(5) + ["And \(lines.count - 5) more."] : lines[...]
    return shown.isEmpty ? nil : shown.joined(separator: "\n")
}
