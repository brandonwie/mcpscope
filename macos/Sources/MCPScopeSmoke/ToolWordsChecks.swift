import MCPScopeCore
import MCPScopeUI

// The command line tool speaks to somebody in a terminal. The app repeats its words, without what only a terminal needs.
@MainActor
extension MCPScopeSmoke {
    static func checkToolWords() async throws {
        try checkErrorsOfTool()
        try checkNamesAndAddresses()
        try checkHeaderNames()
        try await checkRefusedSwitch()
        try await checkEmptyCache()
    }

    private static func checkErrorsOfTool() throws {
        func text(_ stderr: String) -> String { CLIRunnerError.executionFailed(code: 2, stderr: stderr).localizedDescription }
        let usage = "\nUsage: mcpscope add <name> [address] [flags] -- [command]...\nHelp:  mcpscope help add\n"

        try expect(text("mcpscope: MCPScope needs the name mcpscope for itself. Choose another one" + usage)
            == "MCPScope needs the name mcpscope for itself. Choose another one", "nobody types a command in the app")
        try expect(text("mcpscope: the header \"Host\" belongs to the protocol, so MCPScope cannot set it" + usage)
            == "The header \"Host\" belongs to the protocol, so MCPScope cannot set it", "a sentence of its own")
        for said in ["nothing was restored, because the backup does not have linear", "not everything is as it was before the change"] {
            try expect(text("mcpscope: \(said)\n") == said.prefix(1).uppercased() + said.dropFirst(), "a sentence too: \(said)")
        }
        try expect(text("mcpscope: wiki is already in MCPScope. Choose another name\n") == "wiki is already in MCPScope. Choose another name", "the name of a server stays")
        try expect(text("mcpscope: open ~/.mcpscope/manifest.json: permission denied\n") == "open ~/.mcpscope/manifest.json: permission denied", "no sentence")
        try expect(text("Another mcpscope command changes the settings. Waiting for it.\nmcpscope: there is no server linear\n") == "There is no server linear",
                   "only the error, and not what came before")
        try expect(text("  \n") == "The command line tool of MCPScope ended with code 2.", "an error without words")
        let keep = "Keep the backup. It may have the only copy of your files. After fixing the problem, run: mcpscope restore backup-7"
        try expect(text("mcpscope: the change was stopped and MCPScope cannot take it back: permission denied. \(keep)\n").hasSuffix(keep),
                   "keep the recovery command and the warning about the only copy")
        try expect(text("mcpscope: nothing was restored, because there is another server called linear now. If you do not need that one, remove it first with: "
                + "mcpscope remove linear\n") == "Nothing was restored, because there is another server called linear now. If you do not need that one, remove it first.",
                   "no command for something that a page of the app does")
        try expect(text("mcpscope: there is no backup \"b-1\". List them with: mcpscope backups\n") == "There is no backup \"b-1\".", "the list is on the page")
        try expect(text("mcpscope: systemd could not start the service. Try again with: mcpscope service install\nno memory\n")
            == "systemd could not start the service. Try again.\nno memory", "and what comes after it stays")
        try expect(text("mcpscope: MCPScope may not change these config files, so nothing changed:\n  ~/web-app/.mcp.json: permission denied.\n"
                + "To leave Claude Code out: mcpscope agents codex agy opencode --repo web-app\n")
            == "MCPScope may not change these config files, so nothing changed:\n  ~/web-app/.mcp.json: permission denied.", "the page has a check box for each agent")

        try expect(text("mcpscope: disk full\nrollback failed (backup b-1): not everything is as it was before the change:\n  ~/web-app/.mcp.json: permission denied\n"
                + "When nothing is in the way any more, take back the rest with: mcpscope restore b-1\n").hasSuffix("denied\nWhen nothing is in the way any more, take back the rest in Backups."),
                   "the page Backups has this change, with Restore")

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

    private static func checkNamesAndAddresses() throws {
        try expect(CLIRunnerError.binaryNotFound.localizedDescription.contains("quit and reopen"), "a repaired installation needs a new lookup")
        var draft = ServerDraft()
        draft.address = "https://mcp.example.com/mcp"
        let names: [(String, String?)] = [
            ("wiki", nil), (" wiki.2_b-c ", nil), (String(repeating: "a", count: 64), nil),
            (String(repeating: "a", count: 65), "A name has 64 characters at most."),
            ("my wiki", "A name has letters, digits, dots, hyphens and underscores, and no spaces."),
            ("-wiki", "A name starts with a letter or a digit."),
            ("linear", "There is a server called linear already."),
        ]
        for (name, problem) in names {
            draft.name = name
            try expect(draft.problem(names: ["linear"]) == problem, "what is wrong with the name \(name): \(draft.problem(names: ["linear"]) ?? "nothing")")
        }
        draft.name = "wiki"
        let addresses: [(String, String?)] = [
            ("https://mcp.example.com", nil), ("http://localhost:3000/mcp", nil),
            ("HTTPS://notion.example.org/Mcp?Page=One", nil), ("http://LOCALHOST:40001/mcp", nil),
            ("http://mcp.example.com/mcp", "The address must start with https://."),
            ("mcp.example.com/mcp", "The address must start with https://."),
            ("https://", "This is not a web address."),
        ]
        for (address, problem) in addresses {
            draft.address = address
            try expect(draft.problem(names: []) == problem, "what is wrong with the address \(address): \(draft.problem(names: []) ?? "nothing")")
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

    /// The notice has the button Review…, so nobody needs the command.
    private static func checkRefusedSwitch() async throws {
        let cli = FakeBackend(), store = AppStore(backend: cli, preferences: AppPreferences(defaults: MemoryDefaults()))
        await store.refresh().value
        let first = "/tmp/web-app/.mcp.json: somebody changed the entry notion after MCPScope wrote it."
        let second = "/tmp/web-app/.codex/config.toml: Git tracks this file, so MCPScope does not change it."
        func refused(_ words: String) async -> Notice? {
            cli.failures["toggle"] = words
            await store.setServer("notion", in: "web-app", on: store.repo("web-app")?.servers.first { $0.name == "notion" }?.enabled == false).value
            return store.notices.last
        }

        var notice = await refused("MCPScope may not change this file:\n  \(first) Repair it with: mcpscope adopt /tmp/web-app --takeover-foreign")
        try expect(notice?.detail == "MCPScope may not change this file: \(first)" && notice?.review == "web-app", "one file: \(store.notices)")
        notice = await refused("MCPScope may not change these 2 files:\n  \(first) Repair it with: mcpscope adopt /tmp/web-app --takeover-foreign\n"
            + "  \(second) Repair it with: mcpscope adopt /tmp/web-app --takeover-foreign")
        try expect(notice?.detail == "MCPScope may not change these 2 files:\n  \(first)\n  \(second)" && notice?.review == "web-app",
                   "a line for each file: \(store.notices)")
        let twice = "/tmp/web-app/.mcp.json: the file has the entry notion twice, and MCPScope does not know which one counts for you. Delete the other one."
        notice = await refused("MCPScope may not change this file:\n  \(twice)")
        try expect(notice?.detail == "MCPScope may not change this file: \(twice)" && notice?.review == nil, "nothing that Review can do: \(store.notices)")
        notice = await refused("MCPScope may not read /tmp/web-app/.mcp.json. Repair it with: chmod u+rw /tmp/web-app/.mcp.json")
        try expect(notice?.detail?.hasSuffix("chmod u+rw /tmp/web-app/.mcp.json") == true && notice?.review == nil,
                   "a command that no button has: \(store.notices)")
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
