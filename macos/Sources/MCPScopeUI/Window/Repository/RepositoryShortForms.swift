import MCPScopeCore
import SwiftUI

/// MCPScope only looks at this repository, so there is nothing to switch.
struct ReadOnlyRepository: View {
    @Environment(AppStore.self) private var store
    let repo: RepoRow

    var body: some View {
        if store.loadError != nil { Section { AnswerBlock(scope: .repo(repo.slug)) } }
        Section {
            HStack(spacing: 12) {
                VStack(alignment: .leading, spacing: 2) {
                    Text("Read only").font(.pageHeadline).accessibilityAddTraits(.isHeader)
                    Text("MCPScope changes no file here. The agents use the config files of the repository.")
                        .font(.callout).foregroundStyle(.detail)
                }
                .fixedSize(horizontal: false, vertical: true)
                Spacer(minLength: 0)
                Button("Connect Fully…") { store.review(repo) }.buttonStyle(.borderedProminent)
            }
            .frame(minHeight: 44)
        }
        if !repo.servers.isEmpty {
            Section("Servers in Its Config Files") {
                Text(repo.servers.map(\.name).inWords).fixedSize(horizontal: false, vertical: true)
            }
        }
    }
}

/// The folder of the repository is gone.
struct MissingRepository: View {
    let repo: RepoRow

    var body: some View {
        Section {
            AnswerBlock(scope: .repo(repo.slug))
        } footer: {
            Text("When you have moved the folder, connect it again at its new place.").detailText()
        }
    }
}

/// There is no repository to show.
struct RepositoryInvitation: View {
    @Environment(AppStore.self) private var store
    let title: String
    let text: String

    var body: some View {
        EmptyPage(title, symbol: "folder", text: text) {
            Button("Connect Repository…") { store.chooseFolder() }.buttonStyle(.borderedProminent)
        }
        .asPage()
        .navigationTitle(Route.Section.repos.title)
    }
}
