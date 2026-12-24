import MCPScopeCore
import SwiftUI

/// The repositories in the chosen folder. One is open at once. Of several, the user opens the one to review.
struct FoundRepos: View {
    @Environment(AppStore.self) private var store
    @Environment(\.accessibilityReduceMotion) private var reduceMotion
    let scan: FolderScan
    @State private var openRoot: String?

    init(scan: FolderScan) {
        self.scan = scan
        // The choice is made only once. When it followed the state, a repository would close as soon as it is connected.
        let first = scan.repos.first { $0.canConnect && $0.connectedSlug == nil } ?? scan.repos.first
        _openRoot = State(initialValue: first?.root)
    }

    var body: some View {
        if scan.repos.count == 1, let repo = scan.repos.first {
            Section {
                ReviewRows(repo: repo, choiceNote: choiceNote(for: repo), isListed: false)
            } header: {
                PartHeading(title: repo.name, text: repo.shortPath).contextMenu { RepoMenu(repo: repo) }
            } footer: {
                footer
            }
        } else {
            Section {
                ForEach(scan.repos) { repo in
                    row(repo)
                    if repo.root == openRoot { ReviewRows(repo: repo, choiceNote: choiceNote(for: repo), isListed: true) }
                }
            } header: {
                PartHeading(title: "\(scan.repos.count) Repositories in \((scan.folder.path as NSString).abbreviatingWithTildeInPath)", text: nil)
            } footer: {
                footer
            }
        }
    }

    /// Why a repository can be missing here.
    @ViewBuilder
    private var footer: some View {
        if scan.canHoldMore || !scan.warnings.isEmpty {
            VStack(alignment: .leading, spacing: 4) {
                if scan.canHoldMore {
                    Text("MCPScope looks four levels deep. It skips build folders, and folders such as Downloads. A repository that is "
                        + "not here may have no MCP settings yet: choose its own folder.")
                }
                ForEach(scan.warnings, id: \.self) { Text($0) }
                if let way = FolderScan.wayToAllow(scan.warnings) { Text(way) }
            }
            .font(.detail).foregroundStyle(.detail)
        }
    }

    private func row(_ repo: FoundRepo) -> some View {
        let review = ConnectReview(repo, connected: store.repos), isOpen = repo.root == openRoot
        return Button {
            withAnimation(reduceMotion ? nil : .easeOut(duration: 0.2)) { openRoot = isOpen ? nil : repo.root }
        } label: {
            HStack(spacing: Theme.gap) {
                Image(systemName: "chevron.right")
                    .font(.system(size: 11, weight: .semibold)).foregroundStyle(.secondary)
                    .rotationEffect(.degrees(isOpen ? 90 : 0))
                    .frame(width: 14)
                    .accessibilityHidden(true)
                VStack(alignment: .leading, spacing: 1) {
                    Text(repo.name).fontWeight(isOpen ? .semibold : .regular)
                    if let path = path(of: repo) {
                        Text(path).font(.detail).foregroundStyle(.detail).lineLimit(1).truncationMode(.middle)
                    }
                }
                Spacer(minLength: Theme.gap)
                if review.glyph == .problem { GlyphView(glyph: .problem, size: 13) }
                Text(review.title).font(.detail).foregroundStyle(.detail)
            }
            .contentShape(Rectangle())
        }
        .buttonStyle(.plain)
        .accessibilityElement(children: .combine)
        .accessibilityValue(isOpen ? "Expanded" : "Collapsed")
        .contextMenu { RepoMenu(repo: repo) }
    }

    /// Nil for a repository directly in the chosen folder, because the heading of the list names that one.
    private func path(of repo: FoundRepo) -> String? {
        (repo.root as NSString).deletingLastPathComponent == scan.folder.path ? nil : repo.shortPath
    }

    private func choiceNote(for repo: FoundRepo) -> String? { scan.choiceNote(for: ConnectReview(repo, connected: store.repos)) }
}

private struct RepoMenu: View {
    @Environment(AppStore.self) private var store
    let repo: FoundRepo

    var body: some View {
        FolderMenuItems(path: repo.root)
        CopyCommandButton(store.command(for: .repo(repo.root)))
    }
}

extension FoundRepo {
    var shortPath: String { (root as NSString).abbreviatingWithTildeInPath }
}
