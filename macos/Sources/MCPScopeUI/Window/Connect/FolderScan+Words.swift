import Foundation
import MCPScopeCore

extension FoundRepo.Part {
    /// The path below the repo, or only the name of a worktree that is somewhere else.
    func name(in repo: FoundRepo) -> String {
        !isWorktree && path.hasPrefix(repo.root + "/") ? String(path.dropFirst(repo.root.count + 1)) : (path as NSString).lastPathComponent
    }
}

extension FolderScan {
    /// The folder can hold more repositories than the scan has found. False when the user has chosen a single one.
    public var canHoldMore: Bool {
        guard repos.count == 1 else { return true }
        return chosenPart == nil && URL(fileURLWithPath: repos[0].root).resolvingSymlinksInPath().path != folder.resolvingSymlinksInPath().path
    }

    /// Where the user can give access to a folder that MCPScope could not read. Nil when the errors are about something else.
    public static func wayToAllow(_ errors: [String]) -> String? {
        // macOS says this about a place that it protects from apps, such as Documents.
        if errors.contains(where: { $0.contains("operation not permitted") }) {
            return "macOS does not let MCPScope in. Allow it in System Settings > Privacy & Security > Files and Folders."
        }
        guard errors.contains(where: { $0.contains("permission denied") }) else { return nil }
        return "You have no permission to read it. In the Finder, choose File > Get Info and change Sharing & Permissions."
    }

    /// Why the review is about another folder than the chosen one. Nil when it is the same.
    public func choiceNote(for review: ConnectReview) -> String? {
        let repo = review.repo
        guard let part = chosenPart, repo.root == repos.first?.root else { return nil }
        let name = part.name(in: repo)
        guard part.isWorktree else {
            return "You chose \(name), which is a folder in \(repo.name). MCPScope connects the whole repository."
        }
        // MCPScope writes no files into a repo that is connected read only.
        return review.row?.isReadOnly == false
            ? "You chose \(name), a worktree of \(repo.name). MCPScope already keeps it up to date, so you do not need to connect it."
            : "You chose \(name), a worktree of \(repo.name). MCPScope connects the whole repository with all its worktrees."
    }
}
