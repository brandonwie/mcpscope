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
        var problems: [AttentionItem] = []
        let ofRepo = slug.map { " --repo \($0)" } ?? ""
        if var files = configFiles.value?.files, configFiles.error == nil,
           !attention.contains(where: { $0.isAboutConfigFiles && $0.repo == nil }) {
            // The access token is in single files, so `isTold` leaves out only these.
            let told = Set(attention.filter { $0.isAboutConfigFiles || $0.missesConfigFiles || $0.fileRepair != nil && $0.code != "git_sees_token" }.compactMap(\.repo))
            files.removeAll { told.contains($0.repo) || isTold($0) }
            if let slug { files.removeAll { $0.repo != slug } }
            let old = files.filter { $0.state == .outOfDate }, left = files.filter(\.isLeftAlone)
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
        }
        return problems + stillStartedProblems(in: slug)
    }

    /// Config files where an agent still starts a server that is off in MCPScope.
    var stillStartedFiles: [ConfigFile] {
        let checked = configFiles.error == nil ? (configFiles.value?.files.filter(\.stillStarts) ?? []) : []
        let live = checked.filter { toggleStarts[$0.repo] == nil } + toggleStarts.values.flatMap { $0 }
        return live.filter { file in
            guard let repo = repo(file.repo) else { return false }
            let names = file.startedServers
            return names.isEmpty || names.contains { name in
                repo.servers.first { $0.name == name }?.enabled != true
            }
        }
    }

    func stillStartedFiles(of server: String, in slug: String? = nil) -> [ConfigFile] {
        stillStartedFiles.filter { file in
            (slug == nil || file.repo == slug) && file.startedServers.contains(server)
        }
    }

    /// The tool's sentence explaining why an agent still starts this off server and how to end it.
    public func stillStartedNote(of server: String, in slug: String) -> String? {
        let lines = stillStartedFiles(of: server, in: slug).map(\.line)
        return lines.isEmpty ? nil : lines.joined(separator: "\n")
    }

    func stillStartedProblems(in slug: String? = nil) -> [AttentionItem] {
        let started = stillStartedFiles.filter { slug == nil || $0.repo == slug }
        guard !started.isEmpty else { return [] }
        let repos = Set(started.map(\.repo)).sorted()
        let target = slug ?? (repos.count == 1 ? repos[0] : nil)
        let isOne = started.count == 1 && started[0].startedServers.count <= 1
        let title = target.map { isOne ? "An agent in \($0) still starts a server that is off" : "Agents in \($0) still start servers that are off" }
            ?? (isOne ? "An agent still starts a server that is off" : "Agents still start servers that are off")
        let detail = started.count == 1 ? started[0].line
            : "MCPScope kept edited entries in \(repos.inWords). Take them out by hand."
        return [AttentionItem(code: "server_still_starts", severity: .warning, title: title, detail: detail,
                              repo: target, command: "")]
    }

    func recordSwitchRender(_ result: ToggleResult, in repo: String) {
        let hadStarts = toggleStarts[repo]?.isEmpty == false
            || configFiles.value?.files.contains { $0.repo == repo && $0.stillStarts } == true
        let starts = result.render?.files.filter(\.stillStarts) ?? []
        if !starts.isEmpty {
            toggleStarts[repo] = starts
        } else if result.render != nil || hadStarts {
            toggleStarts[repo] = []
        }
        if !starts.isEmpty || hadStarts { recheckConfigFiles() }
    }
}
