import MCPScopeCore
import SwiftUI

/// The agents that get the servers of this repository.
struct RepositoryAgents: View {
    @Environment(AppStore.self) private var store
    let repo: RepoRow

    var body: some View {
        let agents = repo.agentChoices
        Section {
            HStack(spacing: 18) {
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
            Text("Share with")
        } footer: {
            if let last = agents.first(where: { !$0.canChange }) {
                Text(last.explanation(in: repo.slug)).detailText()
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

extension RepoRow {
    /// A separate checkout can appear under several repositories, but has just one owner.
    package var sharedWorktreeCount: Int { worktrees.filter { $0.owner == slug }.count }

    package var scopeSummary: String {
        let count = sharedWorktreeCount
        let trees = count == 0 ? nil : "\(count) shared \(count == 1 ? "worktree" : "worktrees")"
        let agents = "\(vendors.count) \(vendors.count == 1 ? "agent" : "agents")"
        return [agents, trees].compactMap { $0 }.joined(separator: " · ")
    }
}

struct RepositoryWorktrees: View {
    @Environment(AppStore.self) private var store
    let repo: RepoRow

    var body: some View {
        if !repo.worktrees.isEmpty {
            Section("Worktrees") {
                ForEach(repo.worktrees) { tree in
                    HStack(spacing: 10) {
                        Image(systemName: "arrow.triangle.branch").foregroundStyle(.secondary).accessibilityHidden(true)
                        VStack(alignment: .leading, spacing: 2) {
                            Text(tree.title)
                            Text(tree.shortPath).font(.detail).foregroundStyle(.secondary)
                        }
                        .lineLimit(1).truncationMode(.middle)
                        .help(tree.shortPath)
                        .readsAs("\(tree.title), \(tree.shortPath)")
                        Spacer(minLength: 4)
                        if tree.owner == repo.slug {
                            Menu {
                                Button("Use Separate Switches…") { store.reviewWorktree(tree, in: repo) }
                                    .disabled(!store.canUseSettings || store.isPending(.repo(repo.slug)))
                            } label: {
                                RowMenuLabel(title: "Shared", symbol: "chevron.down")
                            }
                            .rowMenu().help("Uses the switches of \(repo.slug). Review separate settings for this worktree.")
                            .accessibilityLabel("\(tree.title) shares switches with \(repo.slug)")
                        } else if let owner = tree.owner, store.repo(owner) != nil {
                            Button("Open \(owner)") { store.show(.repos(owner)) }
                                .buttonStyle(.link).lineLimit(1).truncationMode(.middle)
                                .help("This worktree uses the switches of \(owner).")
                        } else {
                            Text("Scope unknown").font(.detail).foregroundStyle(.secondary)
                                .help("The service did not report a repository managing this folder.")
                        }
                        Button("Show in Finder", systemImage: "folder") {
                            NSWorkspace.shared.activateFileViewerSelecting([URL(fileURLWithPath: tree.path)])
                        }
                        .buttonStyle(.borderless).labelStyle(.iconOnly)
                        .help("Show in Finder").accessibilityLabel("Show \(tree.title) in Finder")
                    }
                    .contextMenu { FolderMenuItems(path: tree.path) }
                }
            }
        }
    }
}
