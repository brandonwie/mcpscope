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
}

extension AppStore {
    public var menuBarState: MenuBarState {
        switch overall {
        case .starting:
            return MenuBarState(shape: .running, lines: ["MCPScope: \(isServiceStarting ? "starting the service" : "reading the state")"])
        case .fine:
            return MenuBarState(shape: .running, lines: ["MCPScope: everything works"])
        case let .needsAttention(count):
            let titles = attention.filter { $0.severity != .info }.map(\.title), rest = titles.count - 4
            return MenuBarState(shape: .needsUser, lines: ["MCPScope: \(count) \(count == 1 ? "problem" : "problems")"]
                + titles.prefix(4) + (rest > 0 ? ["and \(rest) more"] : []))
        case .stopped:
            return MenuBarState(shape: .stopped, lines: ["MCPScope: the service is stopped"])
        case .unreadable:
            // The problems of an older state are left out: nobody knows if they are still there.
            return MenuBarState(shape: .needsUser, lines: ["MCPScope cannot read its state"])
        }
    }
}
