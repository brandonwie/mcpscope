import MCPScopeUI

// What the app shell shows without a view: the menu bar icon and its words.
@MainActor
extension MCPScopeSmoke {
    static func checkMenuBarIcon() async throws {
        let cli = FakeBackend()
        let store = AppStore(backend: cli, preferences: AppPreferences(defaults: MemoryDefaults()))
        func expectIcon(_ shape: MenuBarState.Shape, _ lines: [String], _ what: String) throws {
            let state = store.menuBarState
            try expect(state.shape == shape && state.lines == lines, "\(what), not \(state)")
        }

        try expectIcon(.running, ["MCPScope: reading the state"], "no alarm before the first status")
        await store.refresh().value
        try expectIcon(.needsUser, ["MCPScope: 1 problem", "Sign in to linear"], "one problem in words")

        (cli.signedOut, cli.paused) = ([], ["notion"])
        await store.refresh().value
        try expectIcon(.running, ["MCPScope: everything works"], "the plain icon when the user has paused a server")

        cli.signedOut = ["a", "b", "c", "d", "e", "f"]
        await store.refresh().value
        try expectIcon(.needsUser, ["MCPScope: 6 problems", "Sign in to a", "Sign in to b", "Sign in to c", "Sign in to d", "and 2 more"],
                       "a tooltip that does not grow with the problems")

        cli.isRunning = false
        await store.refresh().value
        try expectIcon(.stopped, ["MCPScope: the service is stopped"], "the stopped service")

        let broken = FakeBackend()
        broken.failures["status"] = "broken"
        let other = AppStore(backend: broken, preferences: AppPreferences(defaults: MemoryDefaults()))
        await other.refresh().value
        try expect(other.menuBarState.shape == .stopped && other.menuBarState.lines == ["MCPScope cannot read its state"],
                   "no answer at all, not \(other.menuBarState)")
    }
}
