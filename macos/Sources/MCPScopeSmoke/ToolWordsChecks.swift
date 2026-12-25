import MCPScopeCore
import MCPScopeUI

// The command line tool speaks to somebody in a terminal. The app repeats its words, without what only a terminal needs.
@MainActor
extension MCPScopeSmoke {
    static func checkToolWords() async throws {
        try checkErrorsOfTool()
        try checkHeaderNames()
        try await checkEmptyCache()
    }

    private static func checkErrorsOfTool() throws {
        func text(_ stderr: String) -> String { CLIRunnerError.executionFailed(code: 2, stderr: stderr).localizedDescription }
        let usage = "\nUsage: mcpscope add <name> [address] [flags] -- [command]...\nHelp:  mcpscope help add\n"

        try expect(text("mcpscope: MCPScope needs the name mcpscope for itself. Choose another one" + usage)
            == "MCPScope needs the name mcpscope for itself. Choose another one", "nobody types a command in the app")
        try expect(text("mcpscope: the header \"Host\" belongs to the protocol, so MCPScope cannot set it" + usage)
            == "The header \"Host\" belongs to the protocol, so MCPScope cannot set it", "a sentence of its own")
        try expect(text("mcpscope: wiki is already in MCPScope. Choose another name\n") == "wiki is already in MCPScope. Choose another name", "the name of a server stays")
        try expect(text("mcpscope: open ~/.mcpscope/manifest.json: permission denied\n") == "open ~/.mcpscope/manifest.json: permission denied", "no sentence")
        try expect(text("  \n") == "mcpscope exited with code 2", "an error without words")

        // Both forms have a field for the header and one for the key.
        try expect(text("mcpscope: the address has something that looks like a key, and the settings never hold one. Leave it out and name the header for it: "
                + "mcpscope add wiki <address> --key-header <header>. MCPScope then asks for the key and encrypts it" + usage)
            == "The address has something that looks like a key, and the settings never hold one. Leave it out, and enter it as the key of a header",
                   "a key in the address")
        for command in ["--key-header", "set-header"] {
            try expect(text("mcpscope: \(command) takes only the name of the header, such as X-Api-Key. MCPScope asks for the key itself" + usage)
                == "This looks like a key in the place of the header. A header has a name such as X-Api-Key", "a key in the wrong field")
        }
    }

    private static func checkHeaderNames() throws {
        var draft = ServerDraft(), entries = KeyEntries(headers: [])
        (draft.name, draft.address, draft.usesKey, draft.key) = ("wiki", "https://mcp.example.com/mcp", true, "abc")
        entries[""] = "abc"
        for (name, isRight) in [("X-Api-Key", true), (" X-Api-Key ", true), ("x_key.2", true), ("X Api Key", false), ("Authorization:", false), ("", false)] {
            (draft.keyHeader, entries.newHeader) = (name, name)
            try expect((draft.problem(names: []) == nil) == isRight && draft.problem(names: []) == entries.missing, "the same rule in both forms: \(name)")
        }
    }

    private static func checkEmptyCache() async throws {
        let shelf = Shelf()
        let store = await shelf.open()
        await store.clearCache(of: "linear").value
        try expect(store.notices.last?.kind == .success && store.notices.last?.text.hasPrefix("Cleared ") == true, "what is gone: \(store.notices)")
        shelf.cachedAnswers = 0
        await store.clearCache(of: "linear").value
        try expect(store.notices.last?.kind == .info && store.notices.last?.text == "Nothing was cached.", "nothing to clear: \(store.notices)")
    }
}
