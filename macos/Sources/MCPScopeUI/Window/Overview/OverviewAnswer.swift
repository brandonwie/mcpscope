import Foundation
import MCPScopeCore

extension AppStore {
    /// The answer at the top of the Overview. The status does not look at the config files, but the facts below do.
    /// Without a line about them the page would say that everything works, above a fact that needs somebody.
    public var overviewAnswer: Answer {
        var lines = answer().lines
        for index in lines.indices where lines[index].id == "unreadable" { lines[index].button = "Try Again" }
        let files = snapshot == nil || isServiceStarting ? [] : fileProblems.map(line)
        guard !files.isEmpty else { return Answer(lines: lines) }
        lines.removeAll { $0.glyph == .fine }
        // The pauses come last, because the user has chosen them.
        lines.insert(contentsOf: files, at: lines.firstIndex { $0.glyph == .paused } ?? lines.count)
        return Answer(lines: lines)
    }

    /// What is wrong with the config files. The Health page names them and repairs them. A newer status says it itself.
    private var fileProblems: [AttentionItem] {
        guard let files = configFiles.value?.files, configFiles.error == nil, !attention.contains(where: \.isAboutConfigFiles) else { return [] }
        let old = files.filter { $0.state == .outOfDate }, left = files.filter(\.isLeftAlone)
        var problems: [AttentionItem] = []
        if !old.isEmpty {
            let repos = Set(old.map(\.repo)).sorted().formatted(.list(type: .and))
            problems.append(AttentionItem(code: "files_old", severity: .warning,
                                          title: old.count == 1 ? "1 config file is out of date" : "\(old.count) config files are out of date",
                                          detail: "Agents in \(repos) still get the old settings.", command: "mcpscope render"))
        }
        if !left.isEmpty {
            let them = left.count == 1 ? "it" : "them"
            problems.append(AttentionItem(code: "file_changed", severity: .warning,
                                          title: left.count == 1 ? "1 config file needs a look" : "\(left.count) config files need a look",
                                          detail: "MCPScope does not write over \(them). Agents that read \(them) may not follow the switches.",
                                          command: "mcpscope render --check"))
        }
        return problems
    }
}
