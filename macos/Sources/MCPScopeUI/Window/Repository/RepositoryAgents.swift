import MCPScopeCore
import SwiftUI

/// These choices apply to the entire list of switches below.
struct RepositoryScope: View {
    @Environment(AppStore.self) private var store
    let repo: RepoRow

    var body: some View {
        Section {
            HStack(spacing: 18) {
                ForEach(repo.agentChoices) { agent in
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
            if let main = repo.worktreeOf, store.repo(main)?.hasSwitches == true {
                HStack {
                    Text("Separate from \(main)").lineLimit(1).truncationMode(.middle)
                    Spacer()
                    Button("Use Shared Switches…") { store.askToDisconnect(repo.slug, removingFiles: false) }
                        .controlSize(.small)
                        .disabled(!store.canUseSettings || store.isPending(.repo(repo.slug)))
                        .help("Use the agents and servers of \(main) again")
                }
            }
            if !repo.worktrees.isEmpty {
                DisclosureGroup {
                    ForEach(repo.worktrees) { worktree in
                        WorktreeRow(worktree: worktree, repo: repo)
                    }
                } label: {
                    HStack {
                        Label("Worktrees", systemImage: "arrow.triangle.branch")
                        Spacer()
                        Text(repo.worktreeSummary).font(.detail).foregroundStyle(.detail)
                    }
                }
            }
        } header: {
            Text("Agents").help(repo.agentFiles)
        }
    }
}

extension RepoRow {
    package var sharedWorktreeCount: Int { worktrees.filter { $0.scope == slug }.count }

    package var worktreeSummary: String {
        let shared = sharedWorktreeCount
        guard !worktrees.contains(where: { $0.scope == nil }) else { return "Scope unknown" }
        if shared == 0 { return "These switches apply here only" }
        let count = shared == worktrees.count ? "\(shared)" : "\(shared) of \(worktrees.count)"
        return count + (shared == 1 ? " shares these switches" : " share these switches")
    }
}

extension Worktree {
    var title: String {
        guard let branch, !branch.isEmpty, branch != "detached" else { return "No branch" }
        return branch
    }
    var shortPath: String { (path as NSString).abbreviatingWithTildeInPath }
}

/// Only a folder the CLI identifies as shared may be split from this repository.
private struct WorktreeRow: View {
    @Environment(AppStore.self) private var store
    let worktree: Worktree
    let repo: RepoRow

    var body: some View {
        HStack(spacing: 12) {
            VStack(alignment: .leading, spacing: 2) {
                Text(worktree.title).lineLimit(1).truncationMode(.middle).help(worktree.title)
                Text(worktree.shortPath).font(.detail).foregroundStyle(.detail)
                    .lineLimit(1).truncationMode(.middle).help(worktree.shortPath)
            }
            .readsAs("\(worktree.title), \(worktree.shortPath)")
            Spacer(minLength: 0)
            if worktree.scope == repo.slug {
                Text("Shared").font(.detail).foregroundStyle(.detail)
                Button("Separate…") { store.reviewWorktree(worktree, in: repo) }
                    .disabled(!store.canUseSettings || store.isPending(.repo(repo.slug)))
                    .help("Review separate switches for \(worktree.shortPath)")
            } else if let slug = worktree.scope, let owner = store.repo(slug) {
                Button("Open \(slug)") { store.route = .repos(slug) }
                    .lineLimit(1).truncationMode(.middle).help("Open \(owner.shortPath)")
            } else {
                Text(worktree.scope == "" ? "Unmanaged" : "Scope unknown").font(.detail).foregroundStyle(.detail)
            }
            Button("Show in Finder", systemImage: "folder") {
                NSWorkspace.shared.activateFileViewerSelecting([URL(fileURLWithPath: worktree.path)])
            }
            .labelStyle(.iconOnly).help("Show in Finder")
            .accessibilityLabel("Show \(worktree.title) in Finder")
        }
        .controlSize(.small)
        .contextMenu { FolderMenuItems(path: worktree.path) }
    }
}
