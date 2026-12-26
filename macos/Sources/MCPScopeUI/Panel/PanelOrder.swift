import MCPScopeCore

/// The rows that the panel had when it opened. They keep their places until it opens again, and rows that come
/// later go to the end, so that nothing moves away under the pointer.
package struct PanelOrder {
    private let repos: [String]
    private let servers: [String: [String]]

    /// - Parameter first: The repository that the user opened last. It stands at the top.
    package init(_ repos: [RepoRow], first: String?) {
        let slugs = repos.map(\.slug)
        self.repos = slugs.filter { $0 == first } + slugs.filter { $0 != first }
        servers = Dictionary(repos.map { ($0.slug, $0.servers.map(\.name)) }) { first, _ in first }
    }

    package func arrange(_ now: [RepoRow]) -> [RepoRow] { Self.arrange(now, like: repos) }

    package func servers(of repo: RepoRow) -> [RepoServerRow] { Self.arrange(repo.servers, like: servers[repo.slug] ?? []) }

    /// Whether the repository had this server in its list, on or off.
    package func had(_ server: String, in repo: String) -> Bool { servers[repo]?.contains(server) ?? false }

    private static func arrange<Row: Identifiable>(_ now: [Row], like before: [Row.ID]) -> [Row] {
        before.compactMap { id in now.first { $0.id == id } } + now.filter { !before.contains($0.id) }
    }
}
