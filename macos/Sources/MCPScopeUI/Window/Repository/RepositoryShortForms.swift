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
                Text(repo.servers.map(\.name).formatted(.list(type: .and))).fixedSize(horizontal: false, vertical: true)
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

/// The repository is connected, and it has no server yet.
struct RepositoryWithoutServers: View {
    @Environment(AppStore.self) private var store
    let repo: RepoRow

    var body: some View {
        if store.answer(for: .repo(repo.slug)).headline.glyph == .fine {
            EmptyPage(title: "No Servers Yet", symbol: "server.rack", text: "Add the first one for \(repo.agents.formatted(.list(type: .and))).") {
                AddServerMenu(repo: repo) { Text("Add Server…") }.menuStyle(.button).buttonStyle(.borderedProminent)
            }
        } else {
            PageForm {
                Section { AnswerBlock(scope: .repo(repo.slug)) }
                RepositoryServers(repo: repo)
            }
        }
    }
}

/// There is no repository to show.
struct RepositoryInvitation: View {
    @Environment(AppStore.self) private var store
    let title: String
    let text: String

    var body: some View {
        EmptyPage(title: title, symbol: "folder", text: text) {
            Button("Connect Repository…") { store.chooseFolder() }.buttonStyle(.borderedProminent)
        }
        .navigationTitle("Repositories")
    }
}

/// A page with a few words and one button in its middle.
private struct EmptyPage<Action: View>: View {
    let title: String
    let symbol: String
    let text: String
    @ViewBuilder let action: Action

    var body: some View {
        GeometryReader { page in
            // The scroll view gives the page the same toolbar as every other page.
            ScrollView {
                ContentUnavailableView {
                    Label { Text(title).foregroundStyle(.primary) } icon: { Image(systemName: symbol) }
                } description: {
                    Text(text).foregroundStyle(.detail)
                } actions: {
                    action
                }
                .frame(maxWidth: .infinity, minHeight: page.size.height)
            }
            .scrollBounceBehavior(.basedOnSize)
        }
    }
}
