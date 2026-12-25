import MCPScopeCore

/// What the menu bar icon says: with its shape, and in words for the tooltip and for VoiceOver.
public struct MenuBarState: Equatable, Sendable {
    public enum Shape: Sendable {
        case running
        /// A problem needs the user. A server that the user has paused is none.
        case needsUser
        case stopped
    }

    public let shape: Shape
    /// The answer first. When something is wrong, a line for each problem follows.
    public let lines: [String]

    /// - Parameter others: What else there is to say. A tooltip does not scroll, so it names only the first ones.
    init(_ shape: Shape, _ first: String, _ others: [PanelLine] = []) {
        let rest = others.count - 4
        self.shape = shape
        lines = [first] + others.prefix(4).map(\.title) + (rest > 0 ? ["and \(rest) more"] : [])
    }
}

extension AppStore {
    /// The icon opens the panel, so it has the words of the lines at the top there.
    public var menuBarState: MenuBarState {
        let lines = panelLines, first = nameOfApp(before: lines[0]), others = lines.dropFirst()
        func isProblem(_ line: PanelLine) -> Bool { line.problem.map { $0.severity != .info } ?? false }
        switch overall {
        case .starting:
            return MenuBarState(.running, first)
        case .fine:
            // A pause beside servers that work is a choice of the user, and no news.
            let hasNews = lines.contains { $0.problem?.isNotice == true } || lines[0].problem != nil
            return MenuBarState(.running, first, hasNews ? Array(others) : [])
        case let .needsAttention(count):
            return MenuBarState(.needsUser, "MCPScope: \(count) \(count == 1 ? "problem" : "problems")", lines.filter(isProblem))
        case .stopped:
            return MenuBarState(serviceState == .unknown ? .needsUser : .stopped, first, others.filter(isProblem))
        case .unreadable:
            // The problems of an older state are left out: nobody knows if they are still there.
            return MenuBarState(.needsUser, first)
        }
    }

    /// A tooltip in the menu bar stands alone, so it says which app it is about.
    private func nameOfApp(before line: PanelLine) -> String {
        if line.title.hasPrefix("MCPScope") { return line.title }
        let startsWithName = line.problem?.server != nil || line.problem?.repo != nil
        return "MCPScope: " + (startsWithName ? line.title : line.title.prefix(1).lowercased() + line.title.dropFirst())
    }
}
