import Foundation
import MCPScopeCore

// Codex ignores the settings in a folder that it does not trust, also those that MCPScope writes. It asks about that only in
// a terminal, so the app has to ask for it.

extension AttentionItem {
    /// The repository whose settings Codex ignores, when this row is about that. `AppStore.fix(_:)` can change it.
    var ignoredByCodex: String? { code == "codex_not_trusted" ? repo : nil }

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
    /// Asks if Codex may use all settings in this repository. Only the button of the question changes something.
    func askToLetCodexUse(_ slug: String, about row: AttentionItem, after news: String? = nil) {
        let seen = seen(.codexTrust(slug), row)
        ask("Let Codex use the settings of \(slug)?",
            "Codex then uses all settings in the .codex folder of this repository, not only the ones of MCPScope."
                + (row.isRefusal ? "\n\nYou told Codex before not to trust this folder." : ""),
            after: news, button: "Let Codex Use It", about: .codexTrust(slug)) { [self] in
            repeatTests(in: slug, after: letCodexUse(slug, seen))
        }
    }

    private func letCodexUse(_ slug: String, _ seen: Seen) -> Task<Void, Never> {
        change(.codexTrust(slug), failure: "Could not let Codex use the settings of \(slug)") { [self] in
            if let news = try await whatChanged(since: seen) {
                let found = scan.value?.repos.first { $0.connectedSlug == slug }
                guard let row = attention.first(where: { $0.ignoredByCodex == slug }) ?? found.flatMap(rowAboutCodex) else {
                    return post(.warning, news, about: .codexTrust(slug))
                }
                return askToLetCodexUse(slug, about: row, after: news)
            }
            postCodexTrust(try await backend.trustCodex(repo: slug), of: slug)
            // The service reports no change of the settings of Codex, so nobody else reads these again. Until the new checks are
            // there, the page shows the old ones, and this one is not true any more.
            health.value?.checks.removeAll { $0.name == "codex.trust" }
            if health.value != nil { loadHealth() }
            if backups.value != nil { loadBackups() }
            for found in scan.value?.repos ?? [] where found.connectedSlug == slug { await checkAgain(found.root) }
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
}
