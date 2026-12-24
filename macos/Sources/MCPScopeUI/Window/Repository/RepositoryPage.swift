import Foundation
import MCPScopeCore

/// What the page of a repository shows.
public enum RepositoryPage: Equatable, Sendable {
    /// There is no state yet, or a problem hides it. The first line of the page says which one.
    case noState
    /// No repository is connected.
    case noRepository
    /// No connected repository has this name. A link can ask for one.
    case notConnected(String)
    case missing(RepoRow)
    case readOnly(RepoRow)
    case withoutServers(RepoRow)
    case normal(RepoRow)
}

extension AppStore {
    /// The page for a place in the window. Without a name it shows the repository that the user looked at last.
    public func repositoryPage(for slug: String?) -> RepositoryPage {
        guard !repos.isEmpty else {
            let isHidden = snapshot == nil || loadError != nil || attention.contains { $0.severity == .critical }
            return isHidden ? .noState : .noRepository
        }
        // An older state does not know if the repository is connected now.
        guard let repo = shownRepo(slug) else { return loadError == nil ? .notConnected(slug ?? "") : .noState }
        if repo.isMissing { return .missing(repo) }
        if repo.isReadOnly { return .readOnly(repo) }
        return repo.servers.isEmpty ? .withoutServers(repo) : .normal(repo)
    }

    func shownRepo(_ slug: String?) -> RepoRow? {
        if let slug { return repo(slug) }
        return preferences.lastOpenedRepo.flatMap(repo) ?? reposByName.first
    }

    /// Opens Connect with this repository, so that the user can review its files and connect it again.
    func review(_ repo: RepoRow) {
        show(.connect)
        scan(folder: URL(fileURLWithPath: repo.fullPath))
    }
}
