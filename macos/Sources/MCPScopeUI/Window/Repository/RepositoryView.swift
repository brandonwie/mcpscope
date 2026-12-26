import MCPScopeCore
import SwiftUI

/// The page of one connected repository. Without a slug it shows the one that the user looked at last.
struct RepositoryView: View {
    @Environment(AppStore.self) private var store
    let slug: String?

    var body: some View {
        switch store.repositoryPage(for: slug) {
        case .noState:
            PageForm { Section { AnswerBlock() } }.navigationTitle(Route.Section.repos.title)
        case .noRepository:
            RepositoryInvitation(title: "No Repository Yet", text: "Connect one to choose its servers.")
        case let .notConnected(name):
            RepositoryInvitation(title: "\(name) Is Not Connected", text: "Connect it to choose its servers.")
                .loadsResults { store.loadConfigFiles() }
        case let .missing(repo):
            PageForm { MissingRepository(repo: repo) }.isPage(of: repo, store)
        case let .readOnly(repo):
            PageForm { ReadOnlyRepository(repo: repo) }.isPage(of: repo, store)
        case let .withoutServers(repo), let .normal(repo):
            PageForm {
                let answer = store.answer(for: .repo(repo.slug))
                if answer.headline.glyph != .fine || answer.lines.count > 1 {
                    Section { AnswerBlock(answer: answer) }
                }
                RepositoryServers(repo: repo)
                RepositoryAgents(repo: repo)
                RepositoryWorktrees(repo: repo)
            }
            .isPage(of: repo, store)
        }
    }
}

private extension View {
    func isPage(of repo: RepoRow, _ store: AppStore) -> some View {
        // Each repository starts at the top of its page. The toolbar stays.
        id(repo.slug)
            .navigationTitle(repo.slug)
            .navigationSubtitle(repo.hasSwitches ? repo.scopeSummary : repo.shortPath)
            .toolbar { RepositoryToolbar(store: store, repo: repo) }
            .loadsResults { store.loadConfigFiles() }
    }
}
