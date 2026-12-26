import Foundation
import MCPScopeCore

extension AppStore {
    /// The answer at the top of the Overview. The status does not look at the config files, but the facts below do.
    /// Without a line about them the page would say that everything works, above a fact that needs somebody.
    public var overviewAnswer: Answer {
        var lines = answer().lines
        let files = snapshot == nil || isServiceStarting ? [] : fileProblems().map(line)
        guard !files.isEmpty else { return Answer(lines: lines) }
        lines.removeAll { $0.glyph == .fine }
        // The pauses and the notices come last, because nothing is wrong there.
        lines.insert(contentsOf: files, at: lines.firstIndex { $0.problem?.severity == .info } ?? lines.count)
        return Answer(lines: lines)
    }

    /// The number beside the Overview in the sidebar: its lines about something that needs the user.
    public var overviewProblemCount: Int {
        overviewAnswer.lines.filter { line in line.problem.map { $0.severity != .info } ?? (line.id == Answer.Line.unreadable) }.count
    }

    /// What is wrong with the config files, of all repositories or of one. The Health page names them and repairs them. A newer
    /// status says it itself.
    func fileProblems(in slug: String? = nil) -> [AttentionItem] {
        guard var files = configFiles.value?.files, configFiles.error == nil,
              !attention.contains(where: { $0.isAboutConfigFiles && $0.repo == nil }) else { return [] }
        // The access token is in single files, so `isTold` leaves out only these.
        let told = Set(attention.filter { $0.isAboutConfigFiles || $0.missesConfigFiles || $0.fileRepair != nil && $0.code != "git_sees_token" }.compactMap(\.repo))
        let ofRepo = slug.map { " --repo \($0)" } ?? ""
        files.removeAll { told.contains($0.repo) || isTold($0) }
        if let slug { files.removeAll { $0.repo != slug } }
        let old = files.filter { $0.state == .outOfDate }, left = files.filter(\.isLeftAlone)
        var problems: [AttentionItem] = []
        if !old.isEmpty {
            let repos = Set(old.map(\.repo)).sorted().inWords
            problems.append(AttentionItem(code: "files_old", severity: .warning, title: ConfigFile.outOfDate(old.count),
                                          detail: "Agents in \(repos) still get the old settings.", repo: slug,
                                          command: "mcpscope render" + ofRepo))
        }
        if !left.isEmpty {
            let them = left.count == 1 ? "it" : "them"
            problems.append(AttentionItem(code: "file_changed", severity: .warning,
                                          title: "\(ConfigFile.count(left.count)) \(ConfigFile.needLook(left.count))",
                                          detail: "MCPScope does not write over \(them). Agents that read \(them) may not follow the switches.",
                                          repo: slug, command: "mcpscope render --check" + ofRepo))
        }
        return problems
    }
}
