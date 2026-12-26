import Foundation
import MCPScopeCore

/// The last switch or pause that the user made, and how things were before.
public struct SwitchUndo: Equatable, Identifiable, Sendable {
    enum Before: Equatable, Sendable {
        /// `wasOn` is nil when there was no repository override.
        case server(String, repo: String, wasOn: Bool?, exposure: Exposure?)
        case computerDefault(String, wasOn: Bool)
        case pause(String, wasPaused: Bool)
    }

    public let id = UUID()
    public let date = Date()
    /// What the user did, such as "linear is off in web-app".
    public internal(set) var text: String
    public let item: PendingItem
    let before: Before
    /// The server and the repo of the switch. Another one can have the name by now.
    let seen: Seen
}

extension AppStore {
    /// Takes back the last switch or pause. Does nothing when there is none.
    public func undoLastSwitch() {
        guard let undo = lastSwitch else { return }
        switch undo.before {
        case let .server(name, repo, wasOn?, exposure):
            setServer(name, in: repo, on: wasOn, exposure: exposure, since: undo.seen)
        case let .server(name, repo, nil, _):
            if server(name)?.defaultEnabled != nil {
                inheritServer(name, in: repo, since: undo.seen)
            } else {
                takeOff(name, from: repo, since: undo.seen)
            }
        case let .computerDefault(name, wasOn):
            setDefault(name, on: wasOn, since: undo.seen)
        case let .pause(name, wasPaused):
            setPaused(wasPaused, server: name, since: undo.seen)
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

    /// Drops everything about a server or a repo that is gone, or whose name belongs to another one now. The new one must not
    /// get the Undo, the error or the note of the old one.
    /// - Parameter last: The time of the last look. An error after it can be about this very news, so the user has to read it.
    func forgetReplaced(in fresh: StatusSnapshot, since last: Date?) {
        func isReplaced(_ item: PendingItem) -> Bool {
            // A backup stays what it is.
            if case .backup = item { return false }
            let old = seen(item), new = seen(item, in: fresh)
            return old.address != nil && old.address != new.address || old.folder != nil && old.folder != new.folder
        }
        switches.removeAll { isReplaced($0.item) || !isPending($0.item) && $0.seen.switchChanged(in: fresh) }
        // The message about the removal itself stays.
        func isOld(_ notice: Notice) -> Bool {
            notice.kind == .error && last.map { notice.date < $0 } == true && notice.item.map(isReplaced) == true
        }
        if notices.contains(where: isOld) { notices.removeAll(where: isOld) }
        confirmed.newSessionSwitches = confirmed.newSessionSwitches.filter { !isReplaced(.serverInRepo(server: $0.server, repo: $0.repo)) }
        for slug in refusedFiles.keys where isReplaced(.repo(slug)) { refusedFiles[slug] = nil }
    }
}
