import Foundation
import MCPScopeCore

/// The last switch or pause that the user made, and how things were before.
public struct SwitchUndo: Equatable, Identifiable, Sendable {
    enum Before: Equatable, Sendable {
        /// `wasOn` is nil when the repo did not have the server.
        case server(String, repo: String, wasOn: Bool?, exposure: Exposure?)
        case pause(String, wasPaused: Bool)
    }

    public let id = UUID()
    public let date = Date()
    /// What the user did, such as "linear is off in web-app".
    public internal(set) var text: String
    public let item: PendingItem
    let before: Before
}

extension AppStore {
    /// Takes back the last switch or pause. Does nothing when there is none.
    public func undoLastSwitch() {
        guard let undo = lastSwitch else { return }
        switch undo.before {
        case let .server(name, repo, wasOn?, exposure):
            setServer(name, in: repo, on: wasOn, exposure: exposure)
        case let .server(name, repo, nil, _):
            takeOff(name, from: repo)
        case let .pause(name, wasPaused):
            setPaused(wasPaused, server: name)
        }
        // Undo is not an action that somebody wants to undo again.
        switches = []
    }

    /// True after a switch that only new sessions of the agents see, until a surface opens again.
    public func waitsForNewSession(_ server: String, in repo: String) -> Bool {
        newSessionSwitches.contains(ServerInRepo(server: server, repo: repo))
    }

    /// Offers Undo for a minute.
    func remember(_ undo: SwitchUndo) {
        switches.append(undo)
        Task { [timing] in
            try? await Task.sleep(for: timing.undo)
            forget(undo)
        }
    }

    /// Takes the offer back, because its minute is over or because the switch has failed.
    func forget(_ undo: SwitchUndo) {
        switches.removeAll { $0.id == undo.id }
    }
}
