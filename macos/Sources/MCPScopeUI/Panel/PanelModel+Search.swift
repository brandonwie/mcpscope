import MCPScopeCore

/// Something that the search has found although it has no switch, and where the window shows it.
package struct SearchMiss: Equatable {
    /// The server or the repository.
    package let name: String
    package let reason: String
    package let place: Route
}

extension PanelModel {
    package var isSearching: Bool { query.contains { !$0.isWhitespace } }

    /// Every server in every repository where it can be switched, the best match first.
    package var results: [SearchResult] {
        guard isSearching else { return [] }
        let search = ServerSearch(query), places = places, selected = openRepo?.slug
        var found: [(result: SearchResult, rank: [Int])] = []
        let worktrees = Dictionary(grouping: Set(repos.flatMap(\.worktrees)), by: \.owner)
        for (place, repo) in repos.enumerated() where repo.hasSwitches {
            for server in store.switchRows(in: repo) where store.hasSwitch(server, in: repo) {
                guard let score = search.score(server: server.name, repo: repo.slug, worktrees: worktrees[repo.slug] ?? []) else { continue }
                // The visible list stays still as repositories open. Return follows the current choice.
                let isNew = !places.had(server.name, in: repo.slug)
                found.append((SearchResult(server: server, repo: repo), [-score, repo.slug == selected ? 0 : 1, isNew ? 1 : 0, place]))
            }
        }
        return found.sorted { a, b in
            a.rank == b.rank ? a.result.server.name < b.result.server.name : a.rank.lexicographicallyPrecedes(b.rank)
        }.prefix(12).map(\.result)
    }

    /// The best match for a search that finds no switch. Without it the panel would seem not to know the name.
    package var miss: SearchMiss? {
        guard isSearching, results.isEmpty else { return nil }
        let search = ServerSearch(query)
        var best: (miss: SearchMiss, score: Int)?
        for repo in repos {
            // The repository alone comes first, because the search can be for that.
            for server in [nil] + store.servers {
                guard let score = search.score(server: server?.name ?? "", repo: repo.slug), score > best?.score ?? 0,
                      let found = missingSwitch(of: server, in: repo) else { continue }
                best = (found, score)
            }
        }
        return best?.miss
    }

    /// Why the panel has no switch for this server in this repository. Without a server it is about the repository alone.
    private func missingSwitch(of server: CatalogServerRow?, in repo: RepoRow) -> SearchMiss? {
        // This is so in every repository, so it is no matter in which one.
        if let server, server.signIn == .byAgent {
            return SearchMiss(name: server.name, reason: "\(server.name) signs in inside each agent, so it has no switch.", place: .servers(server.name))
        }
        let reason: String
        if repo.isMissing {
            reason = "The folder of \(repo.slug) is missing, so it has no switches."
        } else if repo.isReadOnly {
            reason = "\(repo.slug) is read only, so it has no switches."
        } else if store.servers.isEmpty {
            reason = "MCPScope has no servers yet."
        } else {
            return nil
        }
        return SearchMiss(name: repo.slug, reason: reason, place: .repos(repo.slug))
    }

    /// What Return does now. Only a search needs these words, because there a row is highlighted by itself.
    package var hint: String? {
        guard isSearching else { return nil }
        guard case let .server(name, slug)? = current else { return "Escape clears the search" }
        return "Return turns \(isOn(name, in: slug) ? "off" : "on") \(name) in \(slug)"
    }

    /// The place that the window opens at, with its name: where the user looks now. Nil when that is nowhere in particular.
    package var placeToOpen: (name: String, route: Route)? {
        guard isSearching else { return openRepo.map { ($0.slug, .repos($0.slug)) } }
        if case let .server(_, slug)? = chosen { return (slug, .repos(slug)) }
        return miss.map { ($0.name, $0.place) }
    }
}
