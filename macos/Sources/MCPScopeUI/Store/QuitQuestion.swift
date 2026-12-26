import Foundation

/// The question before the app quits together with the service that it has started.
public struct QuitQuestion: Equatable, Sendable {
    public let title = "Quit MCPScope?"
    public let text: String
    /// Whether the service can go on without the app.
    public let offersToKeepService: Bool
    /// The service would not come back with the app. So Return must not quit.
    public let isDestructive: Bool
}

extension AppStore {
    public var quitQuestion: QuitQuestion {
        // The service that goes on without the app is a new one. It would not start either.
        let obstacle = startObstacle
        return QuitQuestion(
            text: "The service stops with the app, and your agents lose these tools."
                + (obstacle.map { " \($0.afterRestart.withCapital). \($0.title)." } ?? ""),
            offersToKeepService: canKeepRunning && obstacle == nil,
            isDestructive: obstacle != nil
        )
    }

    /// Waits until everything is written that the user has seen on the screen, also what he changes meanwhile. False when the app has
    /// to stay, because a change did not work or asks something. The window is open then, and it says so.
    public func finishChanges() async -> Bool {
        let start = Date(), asked = questions.map(\.id)
        let news = Notice(kind: .info, text: "MCPScope quits as soon as your last changes are written.", detail: nil, item: nil, backupID: nil)
        let late = Task {
            try? await Task.sleep(for: timing.quit)
            guard !Task.isCancelled else { return }
            notices.append(news)
            host?.openWindow()
        }
        await changesEnd()
        late.cancel()
        dismiss(news)
        let hasNews = notices.contains { [.warning, .error].contains($0.kind) && $0.date >= start }
        guard hasNews || questions.contains(where: { !asked.contains($0.id) }) else { return true }
        host?.openWindow()
        return false
    }
}
