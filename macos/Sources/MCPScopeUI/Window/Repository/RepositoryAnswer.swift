import MCPScopeCore

extension Answer.Line {
    /// The ID of the line about failed tests.
    static let failedTests = "tests"
}

extension AppStore {
    /// What the page of a repository knows beyond the `attention` of the status. Without these lines it would say that
    /// everything works, and the rows below would say something else.
    func findings(in scope: Answer.Scope, besides known: [AttentionItem]) -> [Answer.Line] {
        if case let .server(name) = scope {
            let kept = stillStartedFiles(of: name)
            guard !kept.isEmpty else { return [] }
            let repos = Set(kept.map(\.repo)).sorted().inWords
            return [.init(id: "starts \(name)", glyph: .problem,
                          title: "An agent still starts \(name) in \(repos)",
                          detail: kept.map(\.line).joined(separator: "\n"))]
        }
        guard case let .repo(slug) = scope, let repo = repo(slug), !repo.isReadOnly, !repo.isMissing else { return [] }
        let on = repo.servers.filter { server in server.enabled && !known.contains { $0.isTrouble(of: server.name) } }
        let failed = on.filter { !repo.isCutOff($0) && testResult(of: $0.name, in: slug)?.problems.isEmpty == false }.map(\.name)
        // The Overview says it in the same words. Here the line can have the button that repairs it.
        var lines = fileProblems(in: slug).map { line($0, in: scope) }
        if !failed.isEmpty {
            lines.append(.init(
                id: Answer.Line.failedTests, glyph: .problem,
                title: failed.count == 1 ? "The connection test of \(failed[0]) failed" : "\(failed.count) connection tests failed",
                detail: "The list below says why."
            ))
        }
        return lines
    }

    /// On the page that Show Details opens, offer the repair itself. Explain a command only beside Copy Command.
    func line(_ item: AttentionItem, in scope: Answer.Scope) -> Answer.Line {
        var line = line(item), more = item.effect
        // The button of this one asks a question, and that works on every page.
        if item.ignoredByCodex != nil, !item.wouldStopCodex { return line }
        switch scope {
        case .server where item.code == "gateway_off":
            line.button = nil
            more = "Choose In New Sessions below."
        case .server where item.isRemark:
            break
        case let .repo(slug) where item.repo == slug && item.server == nil && item.action == nil:
            if item.missesConfigFiles || item.isAboutConfigFiles {
                // MCPScope leaves files alone that somebody has changed, so another try would end the same way.
                line.repair = item.code == "file_changed" || !filesThatStay(in: slug).isEmpty ? .review : .rewriteFiles
            } else {
                line.repair = item.fileRepair
            }
            line.button = line.repair?.title
            // The row of the server has a menu that does what the command does.
            if item.code == "gateway_off" { more = "Choose In New Sessions below." }
        default:
            return line
        }
        if let more, !item.command.isEmpty {
            line.detail = [line.detail, more].compactMap { $0 }.joined(separator: " ")
        }
        return line
    }

    /// Does what the button of a line says.
    package func repair(_ line: Answer.Line) {
        if let repair = line.repair, let repo = line.problem?.repo.flatMap(repo) {
            if repair == .review { review(repo) } else { rewriteConfigFiles(of: repo.slug) }
        } else if let problem = line.problem {
            fix(problem)
        } else {
            // Without an item of the status the only thing to do is to read the state again.
            refresh()
        }
    }

    /// The repair has begun, so a second click makes no sense. Only a sign-in can start again.
    func isRepairing(_ line: Answer.Line) -> Bool {
        if line.repair != nil { return isPending(.global(.configFiles)) }
        return line.glyph != .working && line.problem.map(isFixing) == true
    }

    /// The repairs that the first lines of the page offer for the whole repository, or for one of its servers. No row needs the
    /// same button.
    package func repairsInAnswer(for repo: RepoRow, server: String? = nil) -> Set<TestProblem.Repair> {
        let lines = answer(for: .repo(repo.slug)).lines
        let items = lines.compactMap(\.problem).filter { $0.server == server }
        let known = TestProblem.Repair.allCases.filter { repair in repair.action != nil && items.contains { $0.action == repair.action } }
        return Set(known).union(server == nil ? lines.compactMap(\.repair) : [])
    }
}
