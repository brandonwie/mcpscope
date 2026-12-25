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
}
