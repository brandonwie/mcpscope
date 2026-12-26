import MCPScopeCore

extension AppStore {
    /// Writes the config files of one repository and its worktrees again, and repeats its connection tests.
    /// `rewriteConfigFiles()` writes the files of all repositories.
    ///
    /// MCPScope does not write over a file that somebody else has changed or made. A second try would end the same
    /// way, so the notice and the rows then offer Review instead.
    @discardableResult
    public func rewriteConfigFiles(of slug: String) -> Task<Void, Never> {
        let item = PendingItem.global(.configFiles), failure = "Could not rewrite the config files of \(slug)"
        return repeatTests(in: slug, after: change(item, failure: failure) { [self] in
            refusedFiles[slug] = nil
            defer { recheckConfigFiles() }
            do {
                let rewrite = Rewrite(try await backend.render(repo: slug))
                if let error = rewrite.error {
                    if !rewrite.left.isEmpty { refusedFiles[slug] = rewrite.left }
                    return post(.error, failure + ".", detail: noticeDetail([error] + rewrite.news.map(\.line)),
                                about: item, review: rewrite.left.isEmpty ? nil : slug)
                }
                if !rewrite.left.isEmpty {
                    refusedFiles[slug] = rewrite.left
                    return post(.error, failure + ".", detail: noticeDetail([rewrite.left.whyRefused] + rewrite.news.map(\.line)),
                                about: item, review: slug)
                }
                if let detail = rewrite.detail { return post(.warning, rewrite.title, detail: detail, about: item) }
            } catch {
                let all = try? await backend.checkConfigFiles().files.filter { $0.repo == slug }
                guard let files = all?.filter(\.isLeftAlone), !files.isEmpty else { throw error }
                refusedFiles[slug] = files
                // MCPScope may write a file that is still out of date, so something else has stopped it.
                if all?.contains(where: { $0.state == .outOfDate }) == true { throw error }
                return post(.error, failure + ".", detail: files.whyRefused, about: item, review: slug)
            }
            post(.success, "The config files of \(slug) are up to date.", about: item)
        })
    }
}

extension ConfigFile {
    /// The sentence about it. The name of the settings goes to the place of %@.
    fileprivate var refusal: String {
        switch state {
        case .changedByHand: return "Somebody changed %@ after MCPScope wrote them."
        case .inGit: return "MCPScope does not write %@. \(detail ?? "Git tracks this file")."
        default: return "MCPScope does not write over %@" + (detail.map { ": \($0)." } ?? ".")
        }
    }
}

extension [ConfigFile] {
    /// Why MCPScope does not write these files of one repository: a sentence for each reason.
    var whyRefused: String {
        map(\.refusal).unique.map { refusal in
            let agents = filter { $0.refusal == refusal }.map { Agent.name(of: $0.vendor) }.unique
            let words = refusal.replacing("%@", with: "the \(agents.inWords) settings of \(self[0].repo)")
            return agents.count == 1 ? words : words.replacing("tracks this file, so MCPScope does not change it",
                                                               with: "tracks these files, so MCPScope does not change them")
        }.joined(separator: " ")
    }
}
