import Foundation
import MCPScopeCore

/// What Rewrite has done with the config files, in words.
public struct Rewrite: Equatable, Sendable {
    public let written: Int
    /// The files that MCPScope has not written, because somebody else has changed or made them.
    public let left: [ConfigFile]
    /// What it has found out besides that.
    public let news: [ConfigFile]
    /// Why MCPScope could not write one of the others. It has not come to the files after that one.
    public let problem: String?

    public init(_ report: ConfigFilesReport) {
        written = report.files.filter { ["updated", "removed"].contains($0.status) }.count
        left = report.files.filter(\.isLeftAlone)
        news = report.files.filter(\.isNews)
        problem = report.problem
    }

    public var title: String {
        if problem != nil { return "Could not rewrite all config files." }
        let stay = left.count == 1 ? "stays as it is" : "stay as they are"
        if left.isEmpty && !news.isEmpty { return "Check the config files before you continue." }
        if left.isEmpty { return "The config files of all repositories are up to date." }
        return written == 0 ? "\(ConfigFile.count(left.count)) \(stay)." : "Rewrote \(ConfigFile.count(written)). \(left.count) \(stay)."
    }

    /// Why it did not work, which files stay as they are, and the news. Nil when all files are new.
    public var detail: String? { noticeDetail([problem].compactMap { $0 } + left.map(Rewrite.reason) + news.map(\.line)) }

    private static func reason(_ file: ConfigFile) -> String {
        file.state == .changedByHand ? "\((file.path as NSString).abbreviatingWithTildeInPath) was changed by hand." : file.line
    }
}

extension ConfigFile {
    /// The file or the folder, what is with it, and what the user has to do.
    var line: String {
        "\((path as NSString).abbreviatingWithTildeInPath): \(detail ?? "MCPScope did not make it")." + (effect.map { " \($0)" } ?? "")
    }

    /// "1 config file" or "15 config files".
    static func count(_ number: Int) -> String { number == 1 ? "1 config file" : "\(number) config files" }

    /// What the Overview and Health say about the files that MCPScope must write again.
    static func outOfDate(_ number: Int) -> String { count(number) + (number == 1 ? " is out of date" : " are out of date") }

    /// MCPScope does not write over these files, so a person has to look at them.
    static func needLook(_ number: Int) -> String { number == 1 ? "needs a look" : "need a look" }
}

/// The bar shows only a few lines. Keep all of them for its help and Copy.
func noticeDetail(_ lines: [String]) -> String? {
    lines.isEmpty ? nil : lines.map(\.withoutCommands).joined(separator: "\n")
}
