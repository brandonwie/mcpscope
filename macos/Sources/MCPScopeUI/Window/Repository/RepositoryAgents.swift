import MCPScopeCore
import SwiftUI

/// The agents that get the servers of this repository.
struct RepositoryAgents: View {
    @Environment(AppStore.self) private var store
    let repo: RepoRow

    var body: some View {
        let agents = repo.agentChoices
        Section {
            HStack(spacing: 28) {
                ForEach(agents) { agent in
                    Toggle(agent.name, isOn: Binding(
                        get: { agent.isOn },
                        set: { store.setAgents(repo.agents(turning: agent.id, on: $0), of: repo.slug) }
                    ))
                    .toggleStyle(.checkbox)
                    .disabled(!agent.canChange)
                    .help(agent.explanation(in: repo.slug))
                }
                Spacer(minLength: 0)
                LateProgress(isActive: store.isPending(.repo(repo.slug)))
            }
        } header: {
            Text("Agents")
        } footer: {
            VStack(spacing: 4) {
                Text(repo.agentFiles).detailText()
                if let last = agents.first(where: { !$0.canChange }) { Text(last.explanation(in: repo.slug)).detailText() }
            }
        }
    }
}

extension Worktree {
    var title: String {
        guard let branch, !branch.isEmpty, branch != "detached" else { return "No branch" }
        return branch
    }
    var shortPath: String { (path as NSString).abbreviatingWithTildeInPath }
}

/// The other folders of this repository.
struct RepositoryWorktrees: View {
    let repo: RepoRow

    var body: some View {
        if !repo.worktrees.isEmpty {
            Section {
                ForEach(repo.worktrees) { worktree in
                    HStack(spacing: 12) {
                        HStack(spacing: 24) {
                            Text(worktree.title).lineLimit(1).truncationMode(.middle).help(worktree.title)
                            Spacer(minLength: 0)
                            Text(worktree.shortPath)
                                .font(.detail).foregroundStyle(.detail).lineLimit(1).truncationMode(.middle).help(worktree.shortPath)
                        }
                        .readsAs("\(worktree.title), \(worktree.shortPath)")
                        Button("Show in Finder") {
                            NSWorkspace.shared.activateFileViewerSelecting([URL(fileURLWithPath: worktree.path)])
                        }
                        .controlSize(.small)
                        .accessibilityLabel("Show \(worktree.title) in Finder")
                    }
                    .contextMenu { FolderMenuItems(path: worktree.path) }
                }
            } header: {
                Text("Worktrees")
            } footer: {
                Text("Worktrees use the same servers.").detailText()
            }
        }
    }
}
