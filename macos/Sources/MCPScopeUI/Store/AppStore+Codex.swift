import Foundation
import MCPScopeCore

// Codex ignores the settings in a folder that it does not trust, also those that MCPScope writes. It asks about that only in
// a terminal, so the app has to ask for it.

extension AttentionItem {
    /// The repository whose settings Codex ignores, when this row is about that. `AppStore.fix(_:)` can change it.
    var ignoredByCodex: String? { code == "codex_not_trusted" ? repo : nil }

    /// With a yes Codex would not start there, because its own settings reach a server in another way. The command takes that
    /// server out of them first. The app runs no command of Codex, so the user has to.
    var wouldStopCodex: Bool { ignoredByCodex != nil && command.hasPrefix("codex ") }

    /// The user has told Codex not to trust the folder. The row has no field for that, but this sentence.
    var isRefusal: Bool { detail.hasPrefix("You told Codex") }

    /// The row in the words of the status, which has none while no server is on in the repository.
    fileprivate init(ignoredByCodex slug: String, isRefusal: Bool) {
        self.init(code: "codex_not_trusted", severity: .info, title: "Codex does not use the servers of \(slug)",
                  detail: isRefusal ? "You told Codex not to trust the folder, so it ignores the settings in it."
                      : "It ignores the settings of a folder that it does not trust. Codex asks for that in a terminal, and other apps do not.",
                  repo: slug, command: "mcpscope trust \(slug)")
    }
}

extension AppStore {
    /// Asks if Codex may use all settings in this repository. Only the button of the question changes something, and only for
    /// the folder that the question names.
    func askToLetCodexUse(_ slug: String, about row: AttentionItem, after news: String? = nil) {
        guard let repo = repo(slug) else { return }
        let seen = seen(.codexTrust(slug), row)
        ask("Let Codex use the settings of \(slug)?",
            "Codex then uses all settings in the .codex folder of this repository, not only the ones of MCPScope."
                + (row.isRefusal ? "\n\nYou told Codex before not to trust this folder." : ""),
            after: news, command: repo.shortPath, button: "Let Codex Use It", about: .codexTrust(slug)) { [self] in
            letCodexUse(slug, in: repo.fullPath, seen)
        }
    }

    private func letCodexUse(_ slug: String, in folder: String, _ seen: Seen) {
        change(.codexTrust(slug), failure: "Could not let Codex use the settings of \(slug)") { [self] in
            // While the question was open, Codex can have heard a no, and another folder can have got the name.
            if let news = try await whatChanged(since: seen) {
                guard let row = rowAboutCodex(slug) else { return post(.warning, news, about: .codexTrust(slug)) }
                return askToLetCodexUse(slug, about: row, after: news)
            }
            postCodexTrust(try await backend.trustCodex(repoPath: folder), of: slug)
            if backups.value != nil { loadBackups() }
            await readAgainAboutCodex(in: [slug]).value
        }
    }

    /// Codex trusts these repositories now. The service reports no change of the settings of Codex, so nobody else reads these
    /// again. Until the new checks are there, the page shows the old ones, and this one is not true any more.
    @discardableResult
    func readAgainAboutCodex(in slugs: [String]) -> Task<Void, Never> {
        guard !slugs.isEmpty else { return Task {} }
        health.value?.checks.removeAll { $0.name == "codex.trust" }
        // The first checks can be on their way, from before the yes.
        if health.value != nil || health.isLoading { loadHealth() }
        return Task {
            for found in scan.value?.repos ?? [] where found.connectedSlug.map(slugs.contains) == true { await checkAgain(found.root) }
        }
    }

    private func postCodexTrust(_ result: TrustResult, of slug: String) {
        let item = PendingItem.codexTrust(slug)
        switch result.codexTrust {
        case .trusted? where result.backupID?.isEmpty == false:
            post(.success, "Codex trusts \(slug) now, and uses its settings from the next chat on.", about: item, backupID: result.backupID)
        case .trusted?:
            post(.info, "Codex uses the settings of \(slug) already, so nothing changed.", about: item)
        case .unknown?:
            post(.info, "Codex has no settings on this Mac yet, so nothing changed.",
                 detail: "It asks whether it can trust the folder when you start it there in a terminal.", about: item)
        default:
            post(.info, "Nothing changed.", about: item)
        }
    }

    /// The row about a found repository that is connected now. Without a server that is on there, the status has no such row.
    /// Then the answer of the command line tool about connecting it says the same.
    package func rowAboutCodex(in found: FoundRepo) -> AttentionItem? {
        guard let slug = found.connectedSlug, let repo = repo(slug), repo.vendors.contains("codex") else { return nil }
        if let row = attention.first(where: { $0.ignoredByCodex == slug }) { return row }
        guard !repo.servers.contains(where: \.enabled) else { return nil }
        switch found.plan?.codexTrust {
        case .notTrusted?: return AttentionItem(ignoredByCodex: slug, isRefusal: false)
        case .refused?: return AttentionItem(ignoredByCodex: slug, isRefusal: true)
        default: return nil
        }
    }

    /// What the pages say about Codex in this repository now.
    private func rowAboutCodex(_ slug: String) -> AttentionItem? {
        attention.first { $0.ignoredByCodex == slug }
            ?? scan.value?.repos.first { $0.connectedSlug == slug }.flatMap { rowAboutCodex(in: $0) }
    }

    /// The status says nothing about this found repository, only its last check does. Codex can have heard a yes since then.
    func hasOldAnswerAboutCodex(_ found: FoundRepo) -> Bool {
        guard let slug = found.connectedSlug, !attention.contains(where: { $0.ignoredByCodex == slug }) else { return false }
        return found.audit?.conflicts.contains { $0.code == "codex_missing_trust_row" } == true
    }
}
