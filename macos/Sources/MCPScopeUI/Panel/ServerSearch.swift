import Foundation
import MCPScopeCore

/// Finds servers in repositories by a few letters. Every word must fit the name of the server or the name of
/// the repository, so "github web" finds github in web-app.
package struct ServerSearch {
    private let words: [String]

    package init(_ text: String) {
        words = HangulKeys.latin(text).lowercased().split(whereSeparator: \.isWhitespace).map(String.init)
    }

    /// How well the words fit, higher is better. Nil when one of them fits neither name.
    package func score(server: String, repo: String) -> Int? {
        var sum = 0
        for word in words {
            // The same fit counts a little more in the name of the server, because servers are what people look for.
            let best = max(2 * Self.fit(word, server.lowercased()), 2 * Self.fit(word, repo.lowercased()) - 1)
            guard best > 0 else { return nil }
            sum += best
        }
        return sum
    }

    /// A branch can only lead to switches that actually apply to that checkout. Don't combine
    /// words from two different branches into a match.
    package func score(server: String, repo: String, worktrees: [Worktree]) -> Int? {
        var best = score(server: server, repo: repo)
        for tree in worktrees where tree.owner == repo {
            let folder = (tree.path as NSString).lastPathComponent
            let branch = tree.branch == "detached" ? nil : tree.branch
            for name in [folder, branch].compactMap({ $0 }) where !name.isEmpty {
                if let fit = score(server: server, repo: name), fit > (best ?? 0) { best = fit }
            }
        }
        return best
    }

    /// 4 for the whole name, 3 for its beginning, 2 for the beginning of a part of it, 1 for any other place.
    private static func fit(_ word: String, _ name: String) -> Int {
        if name == word { return 4 }
        if name.hasPrefix(word) { return 3 }
        let startsPart = name.indices.contains { "-_./".contains(name[$0]) && name[name.index(after: $0)...].hasPrefix(word) }
        return startsPart ? 2 : name.contains(word) ? 1 : 0
    }
}

/// One line of the search: a server in a repository where the user can switch it.
package struct SearchResult: Identifiable {
    package let server: RepoServerRow
    package let repo: RepoRow
    package var id: PanelRow { .server(server.name, repo: repo.slug) }
}
