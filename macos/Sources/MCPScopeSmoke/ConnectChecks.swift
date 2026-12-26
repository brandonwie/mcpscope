import Foundation
import MCPScopeCore
import MCPScopeUI

// The Connect page and the settings window: what a folder is, what a button does, and what the user reads about it.
// Every folder here is made up, so nothing depends on the computer.
@MainActor
extension MCPScopeSmoke {
    static func checkConnectPage() async throws {
        try await checkFoundFolders()
        try await checkBlockedFolders()
        try await checkBlockedFiles()
        try await checkClaudeFileInGit()
        try await checkFirstChoices()
        try await checkNewRepos()
        try await checkWorktrees()
        try await checkSeparateSwitches()
        try await checkConnecting()
        try await checkOldReviews()
        try await checkSharedSettings()
        try await checkConnectedRepos()
        try await checkRiskQuestions()
        try await checkImportList()
        try checkOtherCopy()
        try checkSettingsTexts()
    }

    private static func makeStore(_ cli: FolderBackend) -> AppStore {
        AppStore(backend: cli, preferences: AppPreferences(defaults: MemoryDefaults()))
    }

    private static func scan(_ folder: String, _ store: AppStore) async throws -> FolderScan {
        await store.refresh().value
        await store.scan(folder: URL(fileURLWithPath: FolderBackend.path(folder))).value
        guard let scan = store.scan.value, store.scan.error == nil else { throw Failure(description: store.scan.error ?? "expected a scan") }
        return scan
    }

    private static func review(_ folder: String, _ store: AppStore) async throws -> ConnectReview {
        _ = try await scan(folder, store)
        return try currentReview(store)
    }

    private static func currentReview(_ store: AppStore) throws -> ConnectReview {
        guard let repo = store.scan.value?.repos.first else { throw Failure(description: "expected a repo") }
        return ConnectReview(repo, connected: store.repos)
    }

    private static func choose(_ store: AppStore, _ edit: (inout ConnectOptions) -> Void) async throws -> ConnectReview {
        let repo = try currentReview(store).repo
        var options = repo.options
        edit(&options)
        await store.setOptions(options, of: repo).value
        return try currentReview(store)
    }

    // MARK: Finding

    static func checkFoundFolders() async throws {
        let cli = FolderBackend(), store = makeStore(cli)
        cli.configs = [("web-app/packages/api", "web-app", "web-app"), ("web-app", "web-app", "web-app"),
                       ("web-app-fix", "web-app-fix", "web-app"), ("notes", "", "")]
        cli.outsideGit = ["notes"]
        let all = try await scan("", store)
        try expect(all.repos.map(\.name) == ["notes", "web-app"] && all.chosenPart == nil && all.repos[1].parts.map(\.isWorktree) == [true, false]
            && !all.repos[0].isInGit, "whole repositories with their worktrees and subfolders")
        cli.configs = [("web-app", "web-app", "web-app")]
        let around = try await scan("", store), itself = try await scan("web-app", store)
        try expect(around.repos == itself.repos && around.canHoldMore && !itself.canHoldMore,
                   "a word about missing repositories, also when only one is there, but not when the user has chosen that one")

        // The easiest repository to connect has no config file, so the scan does not know it.
        cli.configs = []
        let bare = try await review("api-server", store)
        try expect(bare.title == "Ready" && bare.button == "Connect" && bare.glyph == nil, "a repository without any config file")
        try expect(try await scan("", store).repos.isEmpty, "nothing in a folder without repositories")

        // A part of a repository leads to the whole one.
        cli.facts["web-app/packages/api"] = ["git_root": FolderBackend.path("web-app"), "main_worktree": FolderBackend.path("web-app")]
        cli.facts["web-app-fix"] = ["main_worktree": FolderBackend.path("web-app")]
        let subfolder = try await scan("web-app/packages/api", store)
        try expect(subfolder.repos.map(\.name) == ["web-app"] && !subfolder.canHoldMore && subfolder.choiceNote(for: try currentReview(store))
            == "You chose packages/api, which is a folder in web-app. MCPScope connects the whole repository.", "the repository of a subfolder")
        cli.connect("web-app", agents: [])
        let worktree = try await scan("web-app-fix", store), whole = "MCPScope connects the whole repository with all its worktrees."
        try expect(worktree.repos.map(\.name) == ["web-app"] && worktree.choiceNote(for: try currentReview(store))
            == "You chose web-app-fix, a worktree of web-app. " + whole, "the repository of a worktree, which is connected read only")
        cli.connect("web-app", agents: ["claude"])
        try expect(try await scan("web-app-fix", store).choiceNote(for: try currentReview(store))
            == "You chose web-app-fix, a worktree of web-app. MCPScope already keeps it up to date, so you do not need to connect it.",
            "a worktree that needs nothing")
        cli.facts["web-app-fix"]?["in_manifest"] = true
        cli.configs = [("web-app-fix", "web-app-fix", "web-app")]
        let own = try await scan("web-app-fix", store)
        try expect(own.repos.map(\.name) == ["web-app-fix"] && own.chosenPart == nil, "a worktree that is connected by itself")

        // The settings of an agent can name a folder that is gone.
        cli.configs = []
        cli.errors["audit old"] = "mcpscope: find the folder /tmp/dev/old: lstat /tmp/dev/old: no such file or directory"
        await store.scan(folder: URL(fileURLWithPath: FolderBackend.path("old"))).value
        try expect(store.scan.error == "This folder is not there any more.", "plain words about a missing folder, not \(store.scan.error ?? "none")")

        cli.calls = []
        await store.scan(folder: URL(fileURLWithPath: NSHomeDirectory())).value
        try expect(store.scan.error?.hasPrefix("This is your home folder.") == true && cli.calls.isEmpty, "no look into the home folder")
        let home = FileManager.default.temporaryDirectory.appendingPathComponent("home-\(UUID().uuidString)")
        try FileManager.default.createSymbolicLink(at: home, withDestinationURL: URL(fileURLWithPath: NSHomeDirectory()))
        defer { unlink(home.path) }
        await store.scan(folder: home).value
        try expect(store.scan.error?.hasPrefix("This is your home folder.") == true && cli.calls.isEmpty, "the same through a link to it")

        try await withFolder { folder in
            let one = folder.appendingPathComponent("one"), two = folder.appendingPathComponent("two")
            let link = folder.appendingPathComponent("link"), file = folder.appendingPathComponent("file")
            for repo in [one, two] { try FileManager.default.createDirectory(at: repo, withIntermediateDirectories: false) }
            try FileManager.default.createSymbolicLink(at: link, withDestinationURL: two)
            try Data().write(to: file)
            try expect(!store.scan(dropped: [file]) && store.notices.isEmpty && !store.scan(dropped: [one, two]) && cli.calls.isEmpty
                && store.notices.last?.text == "Drop one folder, or the folder that holds them.", "no silent choice between two folders")
            try expect(store.scan(dropped: [file, one]) && store.scannedFolder == one, "the only folder")
            try expect(store.scan(dropped: [link]) && store.scannedFolder == link, "a link to a folder")
        }
        try expect(FolderScan.wayToAllow(["Skipped a: permission denied", "Skipped b: operation not permitted"])?.contains("System Settings") == true
            && FolderScan.wayToAllow(["open a: permission denied"])?.contains("the Finder") == true && FolderScan.wayToAllow(["no such file"]) == nil,
            "where the user can give access")
    }

    static func checkBlockedFolders() async throws {
        let cli = FolderBackend(), store = makeStore(cli)
        // A check that fails must show, and nobody may connect what nobody could look at.
        cli.errors["audit web-app"] = "mcpscope: permission denied"
        await store.scan(folder: URL(fileURLWithPath: FolderBackend.path("web-app"))).value
        try expect(store.scan.value == nil && store.scan.error == "permission denied", "the reason why a chosen folder cannot be checked")
        cli.configs = [("web-app", "web-app", "web-app")]
        var review = try await self.review("web-app", store)
        try expect(review.isBlocked && review.title == "Could not be checked" && review.text == "permission denied" && review.button == nil
            && cli.adopts.isEmpty, "a failed check")
        cli.errors = [:]
        cli.facts["web-app"] = ["migration_state": "foreign_managed"]
        await store.checkAgain(review.repo).value
        review = try currentReview(store)
        try expect(!review.isBlocked && review.button == "Connect Read Only", "the first choices after the user has repaired it")

        // Outside Git there is nothing to connect. MCPScope can only show what is there.
        cli.outsideGit = ["notes"]
        cli.configs = [("notes", "", "")]
        cli.facts["notes"] = ["sources": [FolderBackend.file("notes/.mcp.json", "claude", ["notion"])], "migration_state": "unmanaged_direct"]
        cli.calls = []
        review = try await self.review("notes", store)
        try expect(review.isBlocked && review.title == "Not a Git repository" && review.button == "Connect Read Only" && !review.isWorthwhile
            && cli.adopts == ["adopt notes dry-run shadow"], "a folder outside Git")
        cli.outsideGit = []
        await store.checkAgain(review.repo).value
        review = try currentReview(store)
        try expect(!review.isBlocked && review.title == "Has its own servers" && review.button == "Connect", "the same folder after git init")

        // The CLI refuses.
        cli.errors["adopt web-app"] = "Rename the server mcpscope in .mcp.json, because MCPScope needs that name for itself."
        cli.facts["web-app"] = nil
        review = try await self.review("web-app", store)
        try expect(review.isBlocked && review.title == "Cannot be connected yet" && review.text.hasPrefix("Rename the server mcpscope")
            && review.button == nil, "a refusal")

        // The check has better words than the dry run. It also sees a file that only a real change could not write.
        cli.facts["web-app"] = ["recommended_action": "none", "explanation": "MCPScope cannot connect this folder yet. Repair .mcp.json."]
        for error in ["reserved for MCPScope Plane B gateway", nil] {
            cli.errors["adopt web-app"] = error
            review = try await self.review("web-app", store)
            try expect(review.isBlocked && review.title == "Cannot be connected yet" && review.text == "Repair .mcp.json." && review.button == nil,
                       "a file in the way")
            review = try await choose(store) { $0.setAgent("claude", on: false) }
            try expect(review.button == (error == nil ? "Connect" : nil) && review.isBlocked == (error != nil), "a way out: leave out the agent of that file")
            try expect(try await choose(store) { $0.readOnly = true }.button == (error == nil ? "Connect Read Only" : nil), "read only needs no file")
        }
        cli.connect("web-app", agents: ["claude"])
        cli.facts["web-app"] = ["recommended_action": "verify", "explanation":
            "web-app is already connected. But MCPScope cannot update its files. Repair .mcp.json."]
        review = try await self.review("web-app", store)
        try expect(review.isBlocked && review.glyph == .problem && review.title == "Connected, with a problem" && review.text == "Repair .mcp.json.",
                   "a file in the way of a connected repository")
        cli.connect("web-app", agents: [])
        cli.errors["adopt web-app"] = "Repair .mcp.json."
        review = try await self.review("web-app", store)
        try expect(review.glyph == .fine && review.title == "Connected read only" && review.button == nil
            && review.text == "MCPScope shows its servers and changes no file there. To connect it fully: Repair .mcp.json.",
            "a file that only matters for more than read only")
    }

    /// The dry run names the files that MCPScope may not write. One way out is to leave their agent out.
    static func checkBlockedFiles() async throws {
        let cli = FolderBackend(), store = makeStore(cli)
        cli.blocked["web-app"] = [FolderBackend.note("claude", "web-app/.mcp.json", "MCPScope may not read this file", "chmod u+rw /tmp/dev/web-app/.mcp.json")]
        var review = try await review("web-app", store)
        try expect(review.isBlocked && review.button == nil && review.leaveOutButton == "Leave Claude Code Out"
            && review.text == ".mcp.json: MCPScope may not read this file. Repair it with: chmod u+rw /tmp/dev/web-app/.mcp.json", "the file, the reason and the repair")

        // The check has shorter words, but it does not name the command.
        cli.facts["web-app"] = ["recommended_action": "none", "explanation": "MCPScope cannot connect this folder yet. Repair .mcp.json: your user may not read it."]
        review = try await self.review("web-app", store)
        try expect(review.text == "Repair .mcp.json: your user may not read it. Repair it with: chmod u+rw /tmp/dev/web-app/.mcp.json", "the words of the check: \(review.text)")

        // Codex does not start with a command and an address for the same server. The settings of Codex belong to the user.
        cli.facts["web-app"] = ["recommended_action": "none", "explanation": "MCPScope cannot connect this folder yet. Codex has a command for linear in "
            + "~/.codex/config.toml, and MCPScope would give it an address. Codex does not start in a folder with both. Remove it there with "
            + "`codex mcp remove linear`, or connect without Codex: `mcpscope adopt /tmp/dev/web-app --vendors claude,agy,opencode`."]
        cli.blocked["web-app"] = [["agent": "codex", "path": NSHomeDirectory() + "/.codex/config.toml", "reason": "it has a command for linear",
                                   "repair": "codex mcp remove linear"]]
        review = try await self.review("web-app", store)
        try expect(review.text.hasSuffix(" Codex does not start in a folder with both. Remove it there with \u{201C}codex mcp remove linear\u{201D}, "
            + "or leave Codex out.")
            && review.leaveOutButton == "Leave Codex Out" && review.agentsInTheWay == ["codex"], "a way out that the page has too: \(review.text)")
        review = try await choose(store) { for agent in review.agentsInTheWay { $0.setAgent(agent, on: false) } }
        try expect(!review.isBlocked && review.button == "Connect" && review.leaveOutButton == nil, "the others without Codex")

        // A repair of MCPScope itself only leaves the agent out. Nobody is left without the last one.
        cli.facts["web-app"] = nil
        cli.blocked["web-app"] = [FolderBackend.note("opencode", "web-app/.opencode/opencode.json", "it is not plain JSON", "mcpscope adopt /tmp/dev/web-app --vendors claude")]
        review = try await self.review("web-app", store)
        try expect(review.text == ".opencode/opencode.json: it is not plain JSON." && review.leaveOutButton == "Leave OpenCode Out", "no command for what a button does")
        review = try await choose(store) { $0.agents = ["opencode"] }
        try expect(review.isBlocked && review.leaveOutButton == nil, "one agent stays")
    }

    /// Git shares .mcp.json, or would see the access token in it. Claude Code can get its servers from its own settings then.
    static func checkClaudeFileInGit() async throws {
        let cli = FolderBackend(), store = makeStore(cli)
        let rule = "because .gitignore has the rule !.mcp.json in line 2"
        cli.blocked["web-app"] = [FolderBackend.note("claude", "web-app/.mcp.json", "Git sees this file, \(rule), so MCPScope does not write its access token into it",
                                                     "mcpscope adopt /tmp/dev/web-app --claude-local-fallback")]
        var review = try await review("web-app", store)
        try expect(!review.isBlocked && review.button == "Connect" && review.agents.map(\.isOn) == [true, true, true, true]
            && cli.adopts == ["adopt web-app dry-run takeover", "adopt web-app dry-run takeover fallback"], "the other way as the first choice: \(cli.adopts)")
        try expect(review.ownClaudeSettings == "Git sees .mcp.json, \(rule), so MCPScope does not write its access token into it. "
            + "This writes the servers to ~/.claude.json instead. Without it, Claude Code is left out.", "why: \(review.ownClaudeSettings ?? "")")
        cli.calls = []
        review = try await choose(store) { $0.usesOwnClaudeSettings = false }
        try expect(review.button == "Connect" && review.agents.map(\.isOn) == [false, true, true, true] && review.ownClaudeSettings != nil
            && cli.adopts.last == "adopt web-app dry-run takeover agents=codex,agy,opencode", "the choice of the user stays: \(cli.adopts)")
        review = try await choose(store) { $0.usesOwnClaudeSettings = true }
        cli.calls = []
        await store.connect(review.repo).value
        try expect(cli.calls.prefix(2) == ["adopt web-app dry-run takeover fallback", "adopt web-app takeover fallback"], "the same way for the real change: \(cli.calls)")

        // MCPScope has the choice now, so nothing is left to repair.
        cli.blocked = [:]
        review = try await self.review("web-app", store)
        try expect(review.title == "Connected" && review.glyph == .fine && !review.isOpen && review.ownClaudeSettings == nil, "nothing to do after it")

        // The file came into Git after the repository was connected.
        cli.connect("docs-site", agents: ["claude", "codex"])
        cli.facts["docs-site"] = ["migration_state": "proxied", "sources": [FolderBackend.file("docs-site/.mcp.json", "claude", ["notion="], isTracked: true)],
                                  "conflicts": [FolderBackend.conflict("git_tracked_team_config", "claude").merging(["repo_config_path": FolderBackend.path("docs-site/.mcp.json")]) { $1 }]]
        cli.blocked["docs-site"] = [FolderBackend.note("claude", "docs-site/.mcp.json", "Git tracks this file, so MCPScope does not change it",
                                                       "mcpscope adopt /tmp/dev/docs-site --claude-local-fallback")]
        review = try await self.review("docs-site", store)
        try expect(review.glyph == .problem && review.isWorthwhile && review.button == "Connect Again" && review.notes.isEmpty
            && review.text == "MCPScope can no longer change .mcp.json. Connect it again to use your own Claude Code settings instead.",
                   "a repair, told once: \(review.text) \(review.notes)")
    }

    // MARK: Choices

    static func checkFirstChoices() async throws {
        let cli = FolderBackend(), store = makeStore(cli)
        // Another tool writes the files, so looking is the safe start. A repository that is connected can only go further.
        cli.facts["web-app"] = ["migration_state": "shadowed", "conflicts": [FolderBackend.conflict("foreign_managed_stub", "claude")]]
        try expect(try await review("web-app", store).button == "Connect Read Only", "read only for a new repository with files of B3")
        cli.connect("web-app", agents: [])
        try expect(try await review("web-app", store).button == "Connect Fully", "the way out of read only")

        // Connecting again keeps the agents, and one of them always stays.
        cli.connect("web-app", agents: ["codex"])
        var review = try await review("web-app", store)
        try expect(review.agents.map(\.isOn) == [false, true, false, false] && review.agents.map(\.canChange) == [true, false, true, true],
                   "the agents of a connected repository")
        review = try await choose(store) { $0.setAgent("claude", on: true) }
        try expect(review.repo.options.agents == ["claude", "codex"] && review.agents.allSatisfy(\.canChange), "one more agent, in the usual order")

        // MCPScope never changes a file that is shared in Git.
        cli.facts["docs-site"] = ["migration_state": "tracked_only", "sources": [
            FolderBackend.file("docs-site/.mcp.json", "claude", ["notion"], isTracked: true),
            FolderBackend.file("docs-site/.codex/config.toml", "codex", ["notion"], isTracked: true),
            FolderBackend.file("docs-site/.cursor/mcp.json", "cursor", ["notion"], isTracked: true),
        ]]
        cli.calls = []
        review = try await self.review("docs-site", store)
        try expect(review.repo.offersOwnClaudeSettings && review.repo.options.usesOwnClaudeSettings && !review.repo.options.readOnly
            && review.leftOut == ["Codex is left out. Git tracks .codex/config.toml, so MCPScope does not change it."]
            && review.ownClaudeSettings == "Git tracks .mcp.json, so MCPScope does not change it. This writes the servers to ~/.claude.json instead. "
                + "Without it, Claude Code is left out."
            && cli.adopts == ["adopt docs-site dry-run takeover fallback agents=claude,agy,opencode"], "a shared .mcp.json stays, and Codex is left out")
        cli.calls = []
        review = try await choose(store) { $0.usesOwnClaudeSettings = false }
        try expect(review.leftOut.count == 1 && review.agents.map(\.isOn) == [false, false, true, true] && !review.agents[0].canChange
            && cli.adopts == ["adopt docs-site dry-run takeover agents=agy,opencode"], "no Claude Code without its own settings")

        // For the command line tool an empty list means "the agents from before", so the page never sends one.
        cli.plans["docs-site"] = ["adopted_servers": ["notion"]]
        _ = try await choose(store) { ($0.usesOwnClaudeSettings, $0.agents) = (true, ["claude"]) }
        cli.calls = []
        review = try await choose(store) { $0.usesOwnClaudeSettings = false }
        await store.connect(review.repo).value
        try expect(review.missingChoice == "Choose at least one agent, or use your own Claude Code settings." && review.button == nil && !review.isBlocked
            && review.handled == ["notion"] && cli.adopts.isEmpty, "a choice that is missing")
        review = try await choose(store) { $0.setAgent("opencode", on: true) }
        try expect(review.missingChoice == nil && review.button == "Connect" && cli.adopts == ["adopt docs-site dry-run takeover agents=opencode"], "the choice")
        cli.connect("docs-site", agents: ["codex"])
        review = try await self.review("docs-site", store)
        try expect(review.isOpen && review.button == nil && review.missingChoice == "Choose at least one agent." && review.glyph == .problem
            && review.title == "Connected, with a problem", "a repository whose only agent has its file in Git now")
        cli.plans = [:]

        // Only the dry run knows that a whole folder is a link in Git.
        cli.plans["web-app"] = ["adopted_servers": ["notion"], "skipped_agents": [["agent": "codex", "path": FolderBackend.path("web-app/.codex"),
                                                                                          "reason": "Git shares this file, so MCPScope does not change it"]]]
        cli.connect("web-app", agents: ["claude"])
        cli.facts["web-app"] = ["migration_state": "proxied", "sources": [FolderBackend.file("web-app/.codex/config.toml", "codex", ["notion"])]]
        review = try await self.review("web-app", store)
        try expect(review.isWorthwhile && review.leftOut == ["Codex is left out. Git shares .codex, so MCPScope does not change it."]
            && !review.agents[1].isOn
            && !review.agents[1].canChange && review.handled.isEmpty, "an agent that the dry run leaves out")
        cli.facts["web-app"] = ["migration_state": "proxied", "sources": [FolderBackend.file("web-app/.mcp.json", "claude", ["notion="])]]
        try expect(try await self.review("web-app", store).glyph == .fine, "nothing is wrong without an agent that MCPScope has never served")
        cli.connect("web-app", agents: ["claude", "codex"])
        review = try await self.review("web-app", store)
        try expect(review.glyph == .problem && review.isWorthwhile && review.button == "Connect Again"
            && review.text == "MCPScope can no longer change the settings of Codex here. Connect it again without Codex.", "an agent that MCPScope served until then")
        cli.connect("web-app", agents: ["claude"])

        // The files of a folder that somebody has moved still lead to its old entry. Only the command line tool knows the agents there.
        cli.facts["moved"] = ["migration_state": "proxied", "sources": [FolderBackend.file("moved/.mcp.json", "claude", ["notion="])]]
        cli.plans["moved"] = ["adopted_servers": ["notion"], "agents": ["agy", "claude"]]
        cli.calls = []
        review = try await self.review("moved", store)
        try expect(review.title == "Already uses MCPScope" && review.handled == ["notion"] && review.agents.map(\.isOn) == [true, false, true, false]
            && cli.adopts == ["adopt moved dry-run takeover agents="], "the agents of the old entry")
        _ = try await choose(store) { $0.setAgent("codex", on: true) }
        try expect(cli.adopts.last == "adopt moved dry-run takeover agents=claude,codex,agy", "the choice of the user after that")
    }

    // MARK: Texts

    static func checkNewRepos() async throws {
        let cli = FolderBackend(), store = makeStore(cli)
        let states = [
            "clean": "Ready", "unmanaged_direct": "Has its own servers", "shadowed": "Also set up globally", "foreign_managed": "Managed by B3",
            "tracked_only": "Shared in Git", "proxied": "Already uses MCPScope",
        ]
        for (state, title) in states {
            cli.facts["web-app"] = ["migration_state": state, "sources": [FolderBackend.file("web-app/.mcp.json", "claude", ["notion"])]]
            let review = try await review("web-app", store)
            try expect(review.title == title && !review.text.isEmpty && review.glyph == nil && review.isWorthwhile, "a title and a text for \(state)")
            guard ["clean", "unmanaged_direct", "proxied"].contains(state) else { continue }
            let reading = try await choose(store) { $0.readOnly = true }
            try expect(reading.text != review.text && !reading.text.contains("backup") && !reading.text.contains("Connect it"),
                       "no promise that read only does not keep, for \(state)")
        }
        // MCPScope leaves such a file behind when it takes its own servers away.
        cli.facts["web-app"] = ["migration_state": "unmanaged_direct", "sources": [FolderBackend.file("web-app/.mcp.json", "claude", [])]]
        try expect(try await review("web-app", store).title == "Ready", "no words about servers in a file without any")

        // A file with an error can hide servers.
        cli.facts["web-app"] = ["recommended_action": "none", "explanation": "MCPScope cannot connect this folder yet. Repair .mcp.json: it is broken.",
                                "sources": [FolderBackend.file("web-app/.mcp.json", "claude", [], error: "it is broken"),
                                            FolderBackend.file("web-app/.cursor/mcp.json", "cursor", [], error: "it is broken")]]
        try expect(try await review("web-app", store).notes == [".cursor/mcp.json has an error, so MCPScope does not know its servers."],
                   "every file that nobody can read, each once")

        // Every server is handled, or kept with the reason. The files can have a server twice, each time with another problem.
        let global = "global_direct_shadows_or_duplicates"
        cli.facts["web-app"] = ["migration_state": "shadowed", "sources": [
            FolderBackend.file("web-app/.mcp.json", "claude", ["notion", "linear", "github!", "postgres-local", "slack~"]),
        ], "conflicts": [
            FolderBackend.conflict(global, "claude", server: "notion"), FolderBackend.conflict(global, "codex", server: "notion"),
            FolderBackend.conflict(global, "vscode", server: "linear"), FolderBackend.conflict(global, "cursor", server: "linear"),
            FolderBackend.conflict(global, "claude", server: "sentry"),
            FolderBackend.conflict("codex_missing_trust_row", "codex"), FolderBackend.conflict("something_new", "codex", message: "/tmp/dev/web-app: a new kind of conflict in /tmp/dev/web-app/.mcp.json."),
        ]]
        cli.plans["web-app"] = ["slug": "web-app-2", "adopted_servers": ["notion", "linear"],
                                "preserved_direct": ["github", "github (catalog URL mismatch)", "postgres-local", "slack",
                                                     "Team Notes (MCPScope cannot use its name or address)"], "skipped_secret_servers": ["github"]]
        cli.connect("web-app", agents: ["claude"], at: "other/web-app")
        var review = try await review("web-app", store)
        try expect(review.row == nil && review.handled == ["linear", "notion"]
            && review.kept.map(\.name) == ["Team Notes", "github", "github", "postgres-local", "slack"]
            && review.kept.map(\.reason) == ["MCPScope cannot use its name or address.", "Has a key in the file.",
                                             "MCPScope knows this name with another address.", "Each agent starts it on this Mac.",
                                             "Each agent signs in to it itself."]
            && Set(review.kept.map(\.id)).count == review.kept.count, "each server with every reason")
        try expect(review.text == "linear, notion and sentry are also in the global settings of Claude Code, Codex, Cursor and VS Code. "
            + "Agents could load them twice or go around MCPScope.", "the servers that agents also get from somewhere else")
        try expect(review.removal == "Also remove notion from my global settings", "only what these agents get from MCPScope, and nothing from Cursor or VS Code")
        try expect(review.removalEffect.hasSuffix(" loses it."), "what one server means for the others: \(review.removalEffect)")
        try expect(review.notes == [
            "MCPScope calls it web-app-2, because another repository has the name web-app.",
            "Codex does not trust this folder yet, so it ignores its settings. Open the folder once in Codex and accept.",
            "A new kind of conflict in .mcp.json.",
        ], "what else the user should know")
        try expect(review.effect(dataFolder: "~/.mcpscope").contains(" for Claude Code, Codex, Antigravity and OpenCode in this repository"), "the agents that get files")
        review = try await choose(store) { $0.removesGlobalEntries = true }
        try expect(review.button == "Connect…", "a question before the global settings change")
        review = try await choose(store) { $0.readOnly = true }
        try expect(review.button == "Connect Read Only", "no question without a change")

        cli.plans["web-app"] = ["notes": ["/tmp/dev/web-app: from now on Git can delete /tmp/dev/web-app/.mcp.json without a question.",
                                          "MCPScope does not keep timeout of linear in /tmp/dev/web-app/.mcp.json.", "linear was not open to Codex. Now it is."],
                                "left_files": [["agent": "opencode", "path": FolderBackend.path("web-app/.opencode/opencode.json"), "reason": "it is a link"]]]
        try expect(try await self.review("web-app", store).notes.suffix(4) == ["From now on Git can delete .mcp.json without a question.",
            "MCPScope does not keep timeout of linear in .mcp.json.", "linear was not open to Codex. Now it is.",
            ".opencode/opencode.json: it is a link."], "what else connecting does")
    }

    /// MCPScope writes into every worktree. What only a worktree has stays there.
    static func checkWorktrees() async throws {
        let cli = FolderBackend(), store = makeStore(cli), direct = "direct_url_bypassing_broker"
        cli.configs = [("web-app", "web-app", "web-app"), ("web-app-one", "web-app-one", "web-app")]
        cli.facts["web-app"] = ["migration_state": "unmanaged_direct", "sources": [
            FolderBackend.file("web-app/.mcp.json", "claude", ["linear"]),
            FolderBackend.file("web-app-one/.codex/config.toml", "codex", ["linear", "notion", "sentry="], scope: "worktree"),
            FolderBackend.file("web-app-two/.mcp.json", "claude", ["figma", "notion"], scope: "worktree"),
        ]]
        cli.plans["web-app"] = ["adopted_servers": ["linear"]]
        var review = try await review("web-app", store)
        try expect(review.handled == ["linear"] && review.kept.map(\.name) == ["figma", "notion"]
            && review.kept.map(\.reason) == ["Only in the worktree web-app-two.", "Only in the worktrees web-app-one and web-app-two."],
            "the servers that only worktrees have")
        try expect(review.worktrees == "web-app-one and web-app-two have their own MCP settings. MCPScope connects every worktree.",
                   "no list that looks complete, and also a worktree that only the check knows")

        func note(_ folder: String, _ agent: String) -> [String: Any] {
            FolderBackend.conflict(direct, agent, server: "notion").merging(["repo_config_path": FolderBackend.path(folder)]) { $1 }
        }
        cli.connect("web-app", agents: Agent.connectable, worktrees: ["web-app-two", "web-app-one"], worktreeOwner: "web-app")
        cli.plans = [:]
        cli.facts["web-app"]?["conflicts"] = [note("web-app-one/.codex/config.toml", "codex"), note("web-app-two/.mcp.json", "claude")]
        review = try await self.review("web-app", store)
        try expect(review.worktrees == "web-app-one, web-app-two" && review.notes
            == ["notion goes to its server directly in web-app-one and web-app-two, not through MCPScope (Claude Code and Codex)."], "where a server is")
        cli.facts["web-app"]?["conflicts"] = [note("web-app/.cursor/mcp.json", "cursor"), note("web-app-two/.mcp.json", "claude")]
        try expect(try await self.review("web-app", store).notes
            == ["notion goes to its server directly here and in web-app-two, not through MCPScope (Claude Code and Cursor)."], "the same server in two places")
        cli.connect("web-app", agents: Agent.connectable, worktrees: ["web-app-one", "web-app-two"])
        try expect(try await self.review("web-app", store).worktrees == nil, "scanned folders cannot imply ownership")
    }

    static func checkSeparateSwitches() async throws {
        let cli = FolderBackend(), store = makeStore(cli)
        let main = "web-app", name = "web-app-fix", path = FolderBackend.path(name)
        func link(_ owner: String?) {
            cli.connect(main, agents: ["claude"], worktrees: [name, "web-app-other"], worktreeOwner: owner)
        }
        link(main)
        await store.refresh().value
        guard let row = store.repo(main), let tree = row.worktrees.first else { throw Failure(description: "expected a worktree") }
        let audit = ["main_worktree": FolderBackend.path(main), "worktree_of": main, "recommended_action": "none",
                     "explanation": "MCPScope already keeps this worktree up to date."]
        let risks = [["code": "worktree", "message": "This worktree will have its own switches."]]
        cli.facts[name] = audit
        cli.plans[name] = ["risks": risks, "use_path": FolderBackend.path(main), "agents": ["claude"]]

        // Neither the previous scan nor a change since the last refresh may select the main folder.
        _ = try await scan(name, store)
        cli.calls = []
        link("another")
        await store.reviewWorktree(tree, in: row).value
        try expect(try currentReview(store).isBlocked && cli.calls == ["status"], "a new owner stops the review before the audit")
        link(main)
        cli.facts[name]?["git_root"] = FolderBackend.path(main)
        await store.reviewWorktree(tree, in: row).value
        try expect(try currentReview(store).isBlocked && cli.adopts.isEmpty, "a folder inside another root cannot be split off")
        cli.facts[name] = audit
        cli.plans[name]?["risks"] = []
        await store.reviewWorktree(tree, in: row).value
        try expect(try currentReview(store).isBlocked, "a dry run without explicit worktree confirmation cannot proceed")
        cli.plans[name]?["risks"] = risks
        cli.facts[name]?["migration_state"] = "foreign_managed"
        cli.plans[name]?["agents"] = [String]()
        await store.reviewWorktree(tree, in: row).value
        let foreign = try currentReview(store).repo
        try expect(foreign.options.readOnly && foreign.options.agents == ["claude"], "even a read-only preview keeps the owner's agents")
        cli.facts[name] = audit
        cli.plans[name]?["agents"] = ["claude"]
        await store.reviewWorktree(tree, in: row).value
        let review = try currentReview(store)
        try expect(store.route == .connect && store.scan.value?.repos.map(\.root) == [path] && review.worktrees == nil
            && review.repo.agents == ["claude"] && review.button == "Use Separate Switches…"
            && review.effect(dataFolder: "").contains("this worktree only"), "a deliberate review with the inherited agents")
        let chosen = try await choose(store) { $0.setAgent("codex", on: true) }
        await store.connect(chosen.repo).value
        guard let question = store.confirmation else { throw Failure(description: "expected the worktree question") }
        try expect(question.message == risks.first?["message"] && !cli.calls.contains("scan")
            && !cli.calls.contains("audit web-app") && cli.adopts.allSatisfy { $0.hasPrefix("adopt web-app-fix dry-run") },
            "only the chosen worktree is reviewed, without a write")
        link(nil)
        store.accept(question)
        try await eventually("the worktree changed during confirmation") { !store.isPending(.repo(path)) }
        try expect(try currentReview(store).isBlocked && cli.adopts.allSatisfy { $0.contains("dry-run") },
                   "losing ownership during confirmation stops the write")
        link(main)
        await store.refresh().value
        await store.reviewWorktree(tree, in: row).value
        let again = try await choose(store) { $0.setAgent("codex", on: true) }
        await store.connect(again.repo).value
        guard let current = store.confirmation else { throw Failure(description: "expected a fresh worktree question") }
        cli.duringConnect = { [unowned cli] in
            cli.facts[name] = nil
            cli.plans[name] = nil
        }
        store.accept(current)
        try await eventually("the worktree is connected separately") { store.repo(name) != nil && !store.isPending(.repo(path)) }
        try expect(cli.confirmed == ["worktree"] && store.repo(name)?.vendors == ["claude", "codex"] && store.repo(main)?.vendors == ["claude"]
            && cli.adopts.filter { !$0.contains("dry-run") }.count == 1, "one confirmed change with the selected agents")
    }

    static func checkConnecting() async throws {
        let cli = FolderBackend(), store = makeStore(cli)
        cli.plans["web-app"] = ["adopted_servers": ["notion"]]
        _ = try await review("web-app", store)
        let chosen = try await choose(store) { $0.setAgent("codex", on: false) }
        cli.calls = []
        cli.plans["web-app"] = nil
        await store.connect(chosen.repo).value
        // The list of connected repositories comes before the second look at the folder. Otherwise the page would say for
        // a moment that this one is not connected.
        try expect(Array(cli.calls.prefix(4)) == ["adopt web-app dry-run takeover agents=claude,agy,opencode", "adopt web-app takeover agents=claude,agy,opencode",
                                                  "status", "audit web-app"], "the order of the commands")
        let review = try currentReview(store)
        try expect(review.title == "Connected" && review.row?.vendors == ["claude", "agy", "opencode"] && !review.isOpen
            && !store.isPending(.repo(review.repo.root)), "a review that closes when its work is done")
        try expect(!cli.calls.contains("check"), "no look at the config files before somebody wants to know")
        await store.loadConfigFiles().value

        // The agents that leave lose their entries, and the notice names a file that MCPScope could not clean. It does not say
        // again what the page said before.
        cli.plans["web-app"] = ["notes": ["linear had a time limit."]]
        let fewer = try await choose(store) { $0.setAgent("opencode", on: false) }
        try expect(fewer.isWorthwhile && fewer.effect(dataFolder: "").contains("It removes its entries for OpenCode."), "what an agent loses that leaves")
        cli.plans["web-app"] = ["left_files": [["agent": "opencode", "path": "/tmp/opencode.json", "reason": "somebody changed it"]], "preserved_direct": ["files"],
                                "notes": ["linear had a time limit.", "The last change was stopped, and since then `github` is gone.",
                                          "/tmp/web-app: wiki is gone. A backup has a copy: `mcpscope restore 1` puts it back, or says where it is."]]
        await store.connect(fewer.repo).value
        try expect(store.notices.last?.kind == .warning && store.notices.last?.detail == """
            1 server stays as before.
            The last change was stopped, and since then \u{201C}github\u{201D} is gone.
            /tmp/web-app: wiki is gone. A backup has a copy.
            /tmp/opencode.json: somebody changed it.
            """, "what is new, and a file that still has entries: \(store.notices.last?.detail ?? "")")
        // The sidebar shows what the first look has found, until somebody looks again.
        try await eventually("a second look at the config files") { cli.calls.filter { $0 == "check" }.count == 2 }

        // Read only ends the work for the agents, so there is a backup.
        cli.plans["web-app"] = ["backup_id": "before"]
        await store.connect(try await choose(store) { $0.readOnly = true }.repo).value
        try expect(store.notices.last?.text == "web-app is connected read only." && store.notices.last?.backupID == "before", "a way back from read only")
        try expect(!(try currentReview(store).isOpen), "no next step after the user has made it read only")

        // Undo takes the choice back too. Otherwise the page would offer the same change again.
        await store.askToUndo(store.notices.last!).value
        guard let undo = store.confirmation else { throw Failure(description: "expected a question before the undo") }
        cli.connect("web-app", agents: ["opencode", "agy"])
        store.accept(undo)
        try await eventually("the state before") { store.notices.last?.text == "The change is undone." && !store.isPending(.backup("before")) }
        let before = try currentReview(store)
        try expect(!before.isOpen && !before.repo.options.readOnly && before.repo.options.agents == ["agy", "opencode"], "the choices of the state before")

        // Somebody changes the agents on the page of the repository.
        cli.connect("web-app", agents: ["claude"])
        await store.refresh().value
        try expect(!(try currentReview(store).isOpen), "no offer to change that back")
    }

    /// The files can change while the page shows them. Whatever the command line tool says then, the page shows the new state.
    static func checkOldReviews() async throws {
        let cli = FolderBackend(), store = makeStore(cli)
        let old = try await review("web-app", store).repo
        cli.facts["web-app"] = ["migration_state": "unmanaged_direct", "plan_sha256": "plan-2",
                                "sources": [FolderBackend.file("web-app/.mcp.json", "claude", ["notion"])]]
        await store.connect(old).value
        var review = try currentReview(store)
        try expect(store.notices.last?.kind == .warning && store.notices.last?.text == "The MCP settings changed since you looked at web-app."
            && store.repos.isEmpty && review.title == "Has its own servers", "a new review, not a change that nobody has seen")

        // The same while a question is open. The user can also have to accept more than before.
        func risk(_ codes: String...) { cli.plans["web-app"] = ["risks": codes.map { ["code": $0, "message": "This affects \($0)."] }] }
        func answer() throws { store.accept(try question()) }
        func question() throws -> Confirmation {
            guard let question = store.confirmation else { throw Failure(description: "expected a question about the changed connection plan") }
            return question
        }
        risk("prune")
        await store.connect(review.repo).value
        cli.facts["web-app"]?["plan_sha256"] = "plan-3"
        try answer()
        try await eventually("a new review after the question") { store.notices.last?.kind == .warning && !store.isPending(.repo(old.root)) }
        review = try currentReview(store)
        try expect(store.repos.isEmpty && review.repo.audit?.planSHA256 == "plan-3", "no change after an old question")
        await store.connect(review.repo).value
        risk("prune", "untrack")
        try answer()
        try await eventually("a second question") { store.confirmation?.title == "Continue with web-app?" && !store.isPending(.repo(old.root)) }

        // When a real change ends halfway, only the command line tool knows what is in the files now.
        cli.errors["connect web-app"] = "MCPScope could not put back the backup."
        cli.duringConnect = { cli.facts["web-app"]?["plan_sha256"] = "plan-4" }
        try answer()
        // The error arrives before the refresh ends. Connect ignores a second click while the first is still pending.
        try await eventually("the words of the command line tool") {
            store.notices.last?.detail == "MCPScope could not put back the backup." && !store.isPending(.repo(old.root))
        }
        try expect(store.notices.last?.kind == .error && (try currentReview(store).repo.audit?.planSHA256) == "plan-4", "an error, and the state after it")
        cli.errors = [:]
        await store.connect(try currentReview(store).repo).value
        try answer()
        try await eventually("a connected repository") { store.repo("web-app") != nil }
    }

    /// The catalog and the global settings belong to all repositories, so a change there makes every list on the page old.
    static func checkSharedSettings() async throws {
        let cli = FolderBackend(), store = makeStore(cli)
        cli.configs = ["api-server", "docs-1", "docs-2", "docs-3", "docs-4", "web-app"].map { ($0, $0, $0) }
        cli.candidates = [FolderBackend.candidate("notion", ["claude"])]
        guard let repo = try await scan("", store).repos.last else { throw Failure(description: "expected a repository") }
        await store.loadImports().value
        // For how many repositories Connect is off when a command comes for the first time. A look before a restore does not count.
        var waiting: [String: Int] = [:]
        cli.onCall = { call in
            if call == "restore before" { waiting = [:] }
            waiting[call] = waiting[call] ?? store.scan.value?.repos.filter(\.isBeingChecked).count
        }
        /// Every repository is read again. Until its turn comes, nobody can connect one with its old plan.
        func expectNewPlans(after change: String, _ item: PendingItem) async throws {
            try await eventually("new plans after \(change)") {
                waiting["audit api-server"] != nil && !store.isPending(item) && store.scan.value?.repos.contains(where: \.isBeingChecked) == false
            }
            // Several checks run at the same time, so any of them can be the first.
            try expect(waiting.filter { $0.key.hasPrefix("audit ") }.values.max() == 6, "no Connect with an old plan after \(change): \(waiting)")
            waiting = [:]
        }
        (cli.calls, cli.candidates) = ([], [FolderBackend.candidate("notion", ["claude"], ["already_in_catalog": true])])
        // The second click comes while the first change runs, so its plan is old when it is its turn.
        (cli.isSlow, cli.duringConnect) = (true, { cli.facts["docs-4"] = ["plan_sha256": "plan-2"] })
        let second = store.scan.value?.repos.first { $0.name == "docs-4" }
        for change in [store.connect(repo), second.map(store.connect)] { await change?.value }
        (cli.isSlow, cli.duringConnect) = (false, {})
        try expect(waiting["status"] == 5, "no Connect with an old plan after the first change: \(waiting)")
        try expect(store.repo("docs-4") == nil && store.notices.last?.text == "The MCP settings changed since you looked at docs-4.",
                   "a new look before the second change: \(store.notices)")
        try await eventually("no offer to import a server that MCPScope has now") { store.imports.value?.selected.isEmpty == true }
        try await eventually("a new look at the other repository") { cli.calls.contains("adopt api-server dry-run takeover") }

        (cli.calls, cli.candidates) = ([], [FolderBackend.candidate("sentry", ["claude"])])
        store.askToDisconnect("web-app", removingFiles: false)
        guard let goodbye = store.confirmation else { throw Failure(description: "expected a question before the end") }
        store.accept(goodbye)
        try await eventually("the list after the end of a connection") { store.imports.value?.selected.map(\.name) == ["sentry"] && store.repos.isEmpty }

        (cli.calls, waiting) = ([], [:])
        store.setImportRemovesGlobalEntries(true)
        store.importSelected()
        guard let question = store.confirmation else { throw Failure(description: "expected a question before an import that removes") }
        store.accept(question)
        try await eventually("a new look at every repository") {
            Set(cli.calls).isSuperset(of: ["import sentry prune", "audit api-server", "audit web-app"])
        }
        try await expectNewPlans(after: "an import", .global(.importing))

        let time = "2026-01-02T03:04:05Z"
        store.askToRestore(try FolderBackend.answer(["id": "before", "kind": "import", "created_at": time, "completed_at": time, "repo_slug": "", "repo_path": ""]))
        guard let undo = store.confirmation else { throw Failure(description: "expected a question before a restore") }
        store.accept(undo)
        try await eventually("the state after the restore") { waiting["status"] == 6 }
        try await expectNewPlans(after: "a restore", .backup("before"))

        // Connecting takes over a server of a repository, but not while MCPScope has another one with its name.
        var draft = ServerDraft()
        (draft.name, draft.address) = ("linear", "https://mcp.linear.app/mcp")
        try expect(await store.addServer(draft).value, "a new server: \(store.notices)")
        try await expectNewPlans(after: "a new server", .server("linear"))
        store.askToRemoveServer("linear")
        guard let removal = store.confirmation else { throw Failure(description: "expected a question before a removal") }
        store.accept(removal)
        try await expectNewPlans(after: "a removal", .server("linear"))
    }

    static func checkConnectedRepos() async throws {
        let cli = FolderBackend(), store = makeStore(cli)
        cli.connect("web-app", agents: Agent.connectable)
        var review = try await review("web-app", store)
        try expect(review.glyph == .fine && review.title == "Connected" && !review.isOpen && review.reviewButton == "Connect Again…"
            && review.openButton == "Open web-app", "no review without any news")
        review = try await choose(store) { $0.readOnly = true }
        try expect(review.button == "Make Read Only…" && review.isWorthwhile, "a change that asks first")

        cli.plans["web-app"] = ["adopted_servers": ["sentry"]]
        review = try await self.review("web-app", store)
        try expect(review.glyph == .problem && !review.isBlocked && review.isOpen && review.button == "Connect Again"
            && review.text == "sentry still goes around MCPScope. Connect it again to change that.", "a new server in the files")
        try await checkFilesOfOthers(cli, store)
        cli.plans = [:]
        cli.facts["web-app"] = ["migration_state": "proxied", "conflicts": [FolderBackend.conflict("wrong_broker_endpoint", "codex", server: "linear")]]
        review = try await self.review("web-app", store)
        try expect(review.isWorthwhile && review.notes == ["The entry for linear points to another repository (Codex)."], "an entry of another repository")
        try await checkChangedFiles(cli, store)

        // The check says "shadowed" then, because it finds a global copy before it misses the files.
        cli.facts["web-app"] = ["migration_state": "shadowed", "sources": [], "conflicts": [
            FolderBackend.conflict("global_direct_shadows_or_duplicates", "claude", server: "notion"),
        ]]
        review = try await self.review("web-app", store)
        try expect(review.isWorthwhile && review.text == "Its config files are missing. Connect it again to write them.", "missing files")
        try await checkCopies(cli, store)
        cli.connect("web-app", agents: Agent.connectable, isOn: false)
        for state in ["clean", "proxied"] {
            cli.facts["web-app"] = ["migration_state": state, "sources": []]
            review = try await self.review("web-app", store)
            try expect(!review.isOpen && review.text == "None of its servers is on. Open it to turn some on.", "nothing to test in a repository without servers")
        }
        cli.facts["web-app"] = ["migration_state": "shadowed", "sources": [], "conflicts": [
            FolderBackend.conflict("global_direct_shadows_or_duplicates", "claude", server: "notion"),
        ]]
        try expect(try await self.review("web-app", store).text == "None of its servers is on. Open it to turn some on.\nnotion is in the global settings of "
            + "Claude Code. Agents reach it here without MCPScope. Connect Again can remove it there.", "a server that is off here, but not for the agents")

        cli.connect("notes", agents: [])
        cli.outsideGit = ["notes"]
        cli.configs = [("notes", "", "")]
        cli.facts["notes"] = ["sources": [FolderBackend.file("notes/.mcp.json", "claude", ["notion"])], "migration_state": "unmanaged_direct"]
        review = try await self.review("notes", store)
        try expect(review.glyph == .fine && review.title == "Connected read only" && !review.isOpen && review.reviewButton == nil,
                   "read only is all that MCPScope can do outside Git")
    }

    /// Somebody has changed what MCPScope wrote, so a switch cannot change that file any more.
    private static func checkChangedFiles(_ cli: FolderBackend, _ store: AppStore) async throws {
        func changed(_ agent: String, _ file: String, _ reason: String) -> [String: Any] {
            let path = FolderBackend.path("web-app/" + file)
            return FolderBackend.conflict("blocked_file", agent, message: "\(path): \(reason).").merging(["repo_config_path": path]) { $1 }
        }
        cli.facts["web-app"] = ["migration_state": "proxied", "conflicts": [changed("codex", ".codex/config.toml", "somebody changed the entry linear")]]
        var review = try await review("web-app", store)
        try expect(review.glyph == .problem && review.isWorthwhile && review.button == "Connect Again"
            && review.text == "MCPScope can no longer change .codex/config.toml. Connect it again to repair that. "
                + "Your own changes in .codex/config.toml are replaced. The backup keeps them."
            && review.notes == [".codex/config.toml: somebody changed the entry linear."], "a file that somebody has changed")
        cli.plans["web-app"] = ["adopted_servers": ["sentry"]]
        try expect(try await self.review("web-app", store).text == "sentry still goes around MCPScope. Connect it again to change that. "
            + "Your own changes in .codex/config.toml are replaced. The backup keeps them.", "the loss, also when another repair comes first")
        cli.plans = [:]
        cli.facts["web-app"]?["explanation"] = "web-app is already connected. But MCPScope cannot update its files. Repair .codex/config.toml."
        cli.errors["adopt web-app"] = "MCPScope may not write these config files, so it changed nothing."
        review = try await self.review("web-app", store)
        try expect(review.isBlocked && review.text == "Repair .codex/config.toml." && review.notes.isEmpty, "a file that the user has to repair, told once")
        cli.errors = [:]
    }

    /// The servers of a connected repository can still be in the global settings.
    private static func checkCopies(_ cli: FolderBackend, _ store: AppStore) async throws {
        let global = "global_direct_shadows_or_duplicates"
        cli.connect("web-app", agents: Agent.connectable)
        cli.facts["web-app"] = ["migration_state": "shadowed", "conflicts": [
            FolderBackend.conflict(global, "claude", server: "notion"), FolderBackend.conflict(global, "cursor", server: "notion"),
        ]]
        var review = try await review("web-app", store)
        try expect(review.glyph == .problem && review.title == "Connected, with a problem" && !review.isOpen
            && review.removal == "Also remove notion from my global settings"
            && review.text == "notion is also in the global settings of Claude Code and Cursor. Agents could load it twice or go around MCPScope. "
                + "Connect Again can remove it from the settings of Claude Code.", "copies that MCPScope can remove")
        review = try await choose(store) { $0.removesGlobalEntries = true }
        try expect(review.isOpen && review.isWorthwhile && review.button == "Connect Again…" && cli.adopts.last == "adopt web-app dry-run takeover prune",
                   "a question before it does that")
        review = try await choose(store) { $0.setAgent("claude", on: false) }
        try expect(review.removal == nil && review.button == "Connect Again" && cli.adopts.last?.contains("prune") == false,
                   "nothing to remove without the agent that has the copy")
        cli.facts["web-app"] = ["migration_state": "shadowed", "conflicts": [FolderBackend.conflict(global, "claude", server: "notion")]]
        try expect(try await self.review("web-app", store).text.hasSuffix(" Connect Again can remove it there."), "a short word when it can remove all of them")
        cli.facts["web-app"] = ["migration_state": "shadowed", "conflicts": [FolderBackend.conflict(global, "cursor", server: "notion")]]
        review = try await self.review("web-app", store)
        try expect(review.glyph == .fine && review.title == "Connected" && review.text.hasPrefix("notion is also in the global settings of Cursor."),
                   "only good to know about an agent that MCPScope does not serve")
    }

    /// The dry run names every server in every file. The page offers only a repair that works.
    private static func checkFilesOfOthers(_ cli: FolderBackend, _ store: AppStore) async throws {
        cli.connect("web-app", agents: ["claude", "agy", "opencode"])
        cli.plans["web-app"] = ["adopted_servers": ["notion"]]
        cli.facts["web-app"] = ["migration_state": "proxied", "sources": [
            FolderBackend.file("web-app/.mcp.json", "claude", ["notion="]), FolderBackend.file("web-app/.cursor/mcp.json", "cursor", ["notion"]),
            FolderBackend.file("web-app/.codex/config.toml", "codex", ["notion"], isTracked: true),
        ], "conflicts": [FolderBackend.conflict("direct_url_bypassing_broker", "cursor", server: "notion")]]
        var review = try await review("web-app", store)
        try expect(review.glyph == .fine && !review.isOpen && review.handled.isEmpty
            && review.notes == ["notion goes to its server directly here, not through MCPScope (Cursor)."], "files that MCPScope never changes")
        let preferred = ["repo_config_path": FolderBackend.path("web-app/.opencode/opencode.jsonc")]
        cli.facts["web-app"]?["conflicts"] = [FolderBackend.conflict("direct_url_bypassing_broker", "opencode", server: "notion").merging(preferred) { $1 }]
        review = try await self.review("web-app", store)
        try expect(review.glyph == .problem && review.title == "Connected, with a problem" && review.notes.isEmpty
            && review.text == "notion goes to its server directly, not through MCPScope. OpenCode prefers .opencode/opencode.jsonc, so remove the entry there by hand.",
            "an agent that MCPScope serves, told where everybody sees it")
        cli.connect("web-app", agents: [])
        try expect(try await self.review("web-app", store).notes.isEmpty, "nothing about it for read only, because every server is like that")
        cli.connect("web-app", agents: ["claude", "agy", "opencode"])
        let folder = FolderBackend.path("web-app"), remedy = ["remediation": "A backup has a copy: `mcpscope restore 1` puts it back, or says where it is."]
        let hide = "Hide them from npm with: printf '%s\\n' /.mcp.json >> \(folder)/.gitignore"
        let package = FolderBackend.conflict("npm_package", "", message: "npm publish in \(folder) would publish .mcp.json.")
        cli.facts["web-app"]?["conflicts"] = [package.merging(["remediation": hide]) { $1 }]
        review = try await self.review("web-app", store)
        try expect(review.notes.contains { $0.hasSuffix(hide) }, "keep the destination in a command: \(review.notes)")

        let gone = "\(folder): this server of yours is gone, because Git or somebody else replaced or deleted the file: wiki in \(folder)/.mcp.json."
        cli.facts["web-app"]?["conflicts"] = [FolderBackend.conflict("lost_servers", "", message: gone).merging(remedy) { $1 }]
        review = try await self.review("web-app", store)
        try expect(review.glyph == .problem && review.title == "Connected, with a problem" && review.notes.isEmpty
            && review.text == "This server of yours is gone, because Git or somebody else replaced or deleted the file: wiki in .mcp.json. A copy is in Backups.",
            "a server of the user that went away, as on the Health page: \(review.text) \(review.notes)")

        cli.facts["web-app"] = ["migration_state": "shadowed", "sources": [FolderBackend.file("web-app/.mcp.json", "claude", ["notion"])], "conflicts": [
            FolderBackend.conflict("direct_url_bypassing_broker", "claude", server: "notion"),
        ]]
        review = try await self.review("web-app", store)
        try expect(review.isWorthwhile && review.text == "notion still goes around MCPScope. Connect it again to change that." && review.notes.isEmpty,
                   "an entry that the user has put back, told once")
        cli.facts["web-app"] = nil
        await store.connect(review.repo).value
        try expect(store.notices.last?.text == "web-app is connected. 1 server goes through MCPScope.", "every server that goes through MCPScope, not only new ones")

        // A global server that this repository does not use.
        cli.facts["web-app"] = ["migration_state": "shadowed", "conflicts": [
            FolderBackend.conflict("global_direct_shadows_or_duplicates", "claude", server: "sentry"),
        ]]
        review = try await self.review("web-app", store)
        try expect(review.glyph == .problem && review.text == "sentry is in the global settings of Claude Code. Agents reach it here without MCPScope. "
            + "Remove it there if no other repository needs it.", "no second copy of a server that is not here")
    }

    static func checkRiskQuestions() async throws {
        let cli = FolderBackend(), store = makeStore(cli)
        let repo = try await review("web-app", store).repo
        func question(_ codes: String...) throws -> ConnectQuestion {
            ConnectQuestion(about: try codes.map { try FolderBackend.answer(["code": $0, "message": "This affects \($0)."]) }, in: repo)
        }
        let prune = try question("prune"), untrack = try question("untrack"), both = try question("untrack", "prune"), new = try question("something_new")
        try expect(prune.title == "Also remove the global copies?" && prune.button == "Connect and Remove" && prune.isDestructive
            && prune.message == "This affects prune.", "the command line tool says what goes away, and where")
        try expect(untrack.title == "Make web-app read only?" && untrack.button == "Make Read Only" && !untrack.isDestructive, "no danger in reading")
        try expect(both.title == "Continue with web-app?" && both.message == untrack.message + "\n\n" + prune.message, "one question about two effects")
        try expect(new.message == "This affects something_new.", "the text of the CLI about an effect that the app does not know")
    }

    static func checkImportList() async throws {
        let cli = FolderBackend(), store = makeStore(cli)
        let future = FolderBackend.candidate("linear", ["claude"], ["importable": false, "skip_reason": "unknown_reason"])
        let candidate = try JSONDecoder().decode(OnboardCandidate.self, from: JSONSerialization.data(withJSONObject: future))
        try expect(candidate.skipExplanation == "MCPScope cannot add this server.", "a reason from a newer tool")
        cli.connect("web-app", agents: ["claude"])
        cli.candidates = [
            FolderBackend.candidate("sentry", ["codex"]),
            FolderBackend.candidate("broken", ["claude"], ["importable": false, "skip_reason": "missing_command"]),
            FolderBackend.candidate("github", ["claude"], ["importable": false, "vault_importable": true, "suggested_auth_tier": "vaulted_header"]),
            FolderBackend.candidate("My Notes", ["claude", "cursor"], ["id": "my-notes"]),
            FolderBackend.candidate("notion", ["claude"], ["already_in_catalog": true]),
            FolderBackend.candidate("slack", ["cursor"], ["importable": false, "skip_reason": "vendor_managed", "reason": "The CLI knows why."]),
        ]
        cli.hints = ["api-server", "web-app", "api-server"]
        await store.refresh().value
        await store.loadImports().value
        func listNow() throws -> ImportList {
            guard let draft = store.imports.value else { throw Failure(description: "expected servers") }
            return ImportList(draft)
        }
        var list = try listNow()
        let order = ["My Notes", "sentry", "github", "broken", "slack"]
        try expect(list.rows.map(\.candidate.name) == order && list.known == ["notion"], "the servers that can be chosen first")
        try expect(list.rows.map(\.note) == ["MCPScope calls it my-notes.", nil, "This server needs its key. Turn on \u{201C}Also store the keys\u{201D}.",
                                             "The entry has no command.", "The CLI knows why."], "a word about each server that needs one")
        try expect(list.summary == "6 servers found in Claude Code, Codex and Cursor." && list.rows[0].agents == "Claude Code and Cursor"
            && list.button == "Import 2 Servers" && list.withKeys == "github", "what the page says about all of them")
        try expect(store.folderHints == [FolderBackend.path("api-server")], "folders to connect, each once, without the connected ones")

        try expect(list.promise == "MCPScope only reads these files.", "a promise that holds for a plain import")
        store.setImportStoresSecrets(true)
        store.setImportRemovesGlobalEntries(true)
        list = try listNow()
        try expect(list.rows.map(\.candidate.name) == order && list.button == "Import 3 Servers…" && list.rows[2].isSelected, "no row moves after a choice")
        try expect(list.promise == "An import changes these files.", "no promise that this import breaks")
        store.setAllImports(selected: false)
        list = try listNow()
        try expect(!list.canImport && list.button == "Import" && list.promise == "MCPScope only reads these files.", "nothing to import")

        // An empty list can mean that a file has an error.
        cli.candidates = []
        await store.loadImports().value
        try expect(try listNow().emptyText == "Your agents have no MCP servers in their global settings.", "agents without servers")
        cli.warnings = ["MCPScope skipped a file.", "MCPScope skipped a file."]
        await store.loadImports().value
        try expect(try listNow().emptyText == "MCPScope found no servers in the files that it could read." && listNow().warnings.count == 1,
                   "files that nobody can read, each sentence once")
    }

    // MARK: Settings

    /// The link that the Terminal uses can lead to another copy of MCPScope. The settings ask before they replace it.
    static func checkOtherCopy() throws {
        let fm = FileManager.default, folder = fm.temporaryDirectory.appendingPathComponent("mcpscope-other-copy-\(UUID().uuidString)")
        defer { try? fm.removeItem(at: folder) }
        let home = folder.appendingPathComponent("home").path, link = "\(home)/.local/bin/mcpscope"
        func binary(_ name: String) throws -> URL {
            let file = folder.appendingPathComponent(name).appendingPathComponent("mcpscope")
            try fm.createDirectory(at: file.deletingLastPathComponent(), withIntermediateDirectories: true)
            try Data("#!/bin/sh\n".utf8).write(to: file)
            return file
        }
        let mine = try binary("mine"), other = try binary("other")
        try CLIRunner.installCLILink(binaryURL: other, at: link)
        let status = CLIRunner.cliLinkStatus(for: mine, homeDir: home, pathEnv: "")
        try expect(status.otherCopy == other.path && !status.installed && !status.conflict, "a link to another copy")
        try CLIRunner.installCLILink(binaryURL: mine, at: link)
        try expect(CLIRunner.cliLinkStatus(for: mine, homeDir: home, pathEnv: "").otherCopy == nil, "the link to this copy")
        // The other copy is gone, so there is nothing to ask about.
        try fm.removeItem(at: other)
        try CLIRunner.installCLILink(binaryURL: other, at: link)
        try expect(CLIRunner.cliLinkStatus(for: mine, homeDir: home, pathEnv: "").otherCopy == nil, "a link that leads nowhere")
    }

    static func checkSettingsTexts() throws {
        func service(installed: Bool, loaded: Bool) throws -> ServiceStatus {
            try FolderBackend.answer(["platform": "darwin", "label": "", "plist_path": "", "binary_path": "", "installed": installed, "loaded": loaded,
                                      "socket_alive": true])
        }
        let background = try service(installed: true, loaded: true)
        try expect(ServiceNote(background, state: .running).text.hasPrefix("The service runs in the background."), "a background service")
        try expect(ServiceNote(try service(installed: false, loaded: false), state: .running).text.hasPrefix("The service stops when you quit"), "a service of the app")
        try expect(ServiceNote(nil, state: .running).text == "Reading the state…", "no promise before anybody has looked")
        try expect(ServiceNote(background, state: .notRunning).repair == .start && ServiceNote(background, state: .starting).repair == nil,
                   "a button only for a service that does not start by itself")
        try expect(ServiceNote(try service(installed: true, loaded: false), state: .running).repair == .register, "a service that macOS did not load")
        try expect(ServiceNote(nil, state: .cannotStart, hasOldData: true).repair == .moveData, "no start before the old data has moved")
        let unreadable = ServiceNote(background, state: .unknown)
        try expect(unreadable.repair == .showDetails && unreadable.text.hasPrefix("MCPScope cannot read its state"), "nobody knows if the service runs")

        func link(installed: Bool = false, conflict: Bool = false, inPath: Bool = true, other: String? = nil) -> CommandLineToolNote {
            CommandLineToolNote(CLILinkStatus(linkPath: NSHomeDirectory() + "/.local/bin/mcpscope", targetPath: "", installed: installed,
                                              conflict: conflict, inShellPath: inPath, otherCopy: other))
        }
        try expect(link().action == .install && !link().isProblem, "no tool")
        try expect(link(installed: true).text == "~/.local/bin/mcpscope" && link(installed: true).action == .remove, "where the tool is")
        let unknown = link(installed: true, inPath: false)
        try expect(unknown.isProblem && unknown.text.contains("Add ~/.local/bin to the PATH"), "a tool that the shell does not find")
        try expect(link(conflict: true).action == .showFile && link(conflict: true).isProblem, "a file of somebody else")
        try expect(link(other: "/opt/mcpscope").action == .replace && link(other: "/opt/mcpscope").text.contains("/opt/mcpscope"), "another copy")

        func versions(service: String) throws -> VersionNote {
            VersionNote(try FolderBackend.answer(["cli_version": "0.4.0", "cli_commit": "abc", "cli_path": "/opt/mcpscope", "daemon_version": service,
                                                  "daemon_commit": "abc", "daemon_outdated": false, "app_version": "0.3.0", "app_outdated": false]),
                        app: "0.4.0", service: service.isEmpty ? .notRunning : .running, system: "27.2")
        }
        let running = try versions(service: "0.3.2"), stopped = try versions(service: "")
        try expect(running.line == "App 0.4.0, command line tool 0.4.0, service 0.3.2", "the version of each part, and of the app that runs")
        try expect(running.report == "MCPScope 0.4.0\nCommand line tool 0.4.0 (abc)\nService 0.3.2 (abc)\nmacOS 27.2", "a report without any path")
        try expect(stopped.line == "App 0.4.0, command line tool 0.4.0. The service is not running." && stopped.report.contains("Service: not running"),
                   "no version of a service that does not run")
    }
}

/// Knows only made-up folders in /tmp/dev. Each is a Git repository without config files, if a check says nothing else.
@MainActor
private final class FolderBackend: PartialBackend {
    /// The config files that a scan finds: their folder, its repository and the main folder of that one.
    var configs: [(folder: String, gitRoot: String, main: String)] = []
    var outsideGit: Set<String> = []
    /// What the check of a folder says besides the usual, and what connecting it does.
    var facts: [String: [String: Any]] = [:]
    var plans: [String: [String: Any]] = [:]
    /// "audit web-app" fails with this text.
    var errors: [String: String] = [:]
    /// The files that MCPScope may not write for an agent. The own settings of Claude Code are another way.
    var blocked: [String: [[String: String]]] = [:]
    /// "connect web-app" fails only when it is no dry run, and after this.
    var duringConnect: () -> Void = {}
    var confirmed: [String] = []
    var candidates: [[String: Any]] = []
    var hints: [String] = []
    var warnings: [String] = []
    private var rows: [String: [String: Any]] = [:]
    private var connected: Set<String> = []

    var calls: [String] = [] {
        didSet { if let call = calls.last { onCall(call) } }
    }
    var onCall: (String) -> Void = { _ in }
    var isSlow = false
    var adopts: [String] { calls.filter { $0.hasPrefix("adopt") } }

    static func path(_ folder: String) -> String { folder.isEmpty ? "/tmp/dev" : "/tmp/dev/" + folder }
    private static func name(_ path: String) -> String { String(path.dropFirst("/tmp/dev/".count)) }

    static func answer<T: Decodable>(_ json: Any) throws -> T {
        try JSONDecoder().decode(T.self, from: JSONSerialization.data(withJSONObject: json))
    }

    // MARK: Facts

    /// A name with "!" at its end has a key in the file, one with "~" its own sign-in, and one with "=" goes through MCPScope.
    static func file(_ file: String, _ agent: String, _ servers: [String], isTracked: Bool = false, scope: String = "repo",
                     error: String = "") -> [String: Any] {
        let rows = servers.map { entry -> [String: Any] in
            let name = entry.filter { !"!~=".contains($0) }
            return ["name": name, "transport": name.hasSuffix("local") ? "stdio" : "http", "routes_through_proxy": entry.hasSuffix("="),
                    "has_inline_secrets": entry.hasSuffix("!"), "suggested_auth_tier": entry.hasSuffix("~") ? "vendor_managed" : "broker"]
        }
        return ["scope": scope, "vendor": agent, "config_path": path(file), "git_tracked": isTracked, "parse_error": error, "servers": rows]
    }

    static func note(_ agent: String, _ file: String, _ reason: String, _ repair: String) -> [String: String] {
        ["agent": agent, "path": path(file), "reason": reason, "repair": repair]
    }

    static func conflict(_ code: String, _ agent: String, server: String = "", message: String = "") -> [String: Any] {
        ["severity": "warning", "code": code, "vendor": agent, "server": server, "global_config_path": path("global.json"), "message": message]
    }

    static func candidate(_ name: String, _ agents: [String], _ more: [String: Any] = [:]) -> [String: Any] {
        let usual: [String: Any] = [
            "id": name, "name": name, "transport": "http", "suggested_auth_tier": "broker", "has_inline_secrets": false, "vault_importable": false,
            "importable": true, "already_in_catalog": false,
            "sources": agents.map { ["vendor": $0, "config_path": path("global.json"), "server_name": name] },
        ]
        return usual.merging(more) { $1 }
    }

    /// Without agents it is connected read only.
    func connect(_ slug: String, agents: [String], at folder: String? = nil, isOn: Bool = true, worktrees: [String] = [],
                 worktreeOwner: String? = nil) {
        let trees = worktrees.map { folder in
            var tree = ["path": Self.path(folder)]
            tree["owner"] = worktreeOwner
            return tree
        }
        rows[slug] = ["slug": slug, "path": Self.path(folder ?? slug), "vendors": agents, "gateway_enabled": true, "servers": [
            ["name": "notion", "broker_alive": true, "killed": false, "transport": "http", "auth_tier": "broker", "enabled": isOn, "exposure": "native"],
        ], "worktrees": trees]
        connected.insert(folder ?? slug)
    }

    // MARK: Answers

    func status() async throws -> StatusSnapshot {
        calls.append("status")
        return try Self.answer(["version": "0.4.0", "manifest_path": "", "broker_reachable": true, "broker_transport": "unix", "broker_url": "",
                                "catalog": [], "attention": [], "repos": rows.keys.sorted().map { rows[$0]! }] as [String: Any])
    }

    func checkConfigFiles() async throws -> ConfigFilesReport {
        calls.append("check")
        return try Self.answer(["actions": [Any]()])
    }

    func scan(rootPath: String, depth: Int) async throws -> ScanReport {
        calls.append("scan")
        let found = configs.filter { Self.path($0.folder).hasPrefix(rootPath) }.map { config -> [String: Any] in
            ["repo_root": Self.path(config.folder), "config_path": Self.path(config.folder) + "/.mcp.json", "format": "claude", "sha256": "",
             "is_symlink": false, "contains_secrets": false, "servers": [], "git_root": config.gitRoot.isEmpty ? "" : Self.path(config.gitRoot),
             "main_worktree": config.main.isEmpty ? "" : Self.path(config.main)]
        }
        return try Self.answer(["roots_scanned": [rootPath], "skipped_dirs": 0, "configs": found] as [String: Any])
    }

    func audit(repoPath: String?) async throws -> AuditReport {
        let path = repoPath ?? "", name = Self.name(path)
        calls.append("audit \(name)")
        if isSlow { try? await Task.sleep(for: .milliseconds(20)) }
        if let error = errors["audit \(name)"] { throw CLIRunnerError.executionFailed(code: 1, stderr: error) }
        let gitRoot = name.isEmpty || outsideGit.contains(name) ? "" : path, isConnected = connected.contains(name)
        let usual: [String: Any] = [
            "repo_path": path, "slug": name, "in_manifest": isConnected, "migration_state": isConnected ? "proxied" : "clean", "can_adopt_safe": true,
            "requires_takeover": false, "recommended_action": "adopt", "explanation": "", "plan_sha256": "plan", "conflicts": [],
            "sources": isConnected ? [Self.file("\(name)/.mcp.json", "claude", ["notion="])] : [], "git_root": gitRoot, "main_worktree": gitRoot,
        ]
        return try Self.answer([
            "timestamp": "", "conflicts": [], "repos": [usual.merging(facts[name] ?? [:]) { $1 }],
            "summary": ["global_sources": 0, "repos_audited": 1, "critical_count": 0, "warning_count": 0, "direct_remote_hits": 0],
        ] as [String: Any])
    }

    func adopt(repoPath: String, agents: [String], fromConfig: String?, planSHA: String?, claudeLocalFallback: Bool, takeoverForeign: Bool,
               pruneGlobal: Bool, shadowOnly: Bool, confirm: [String], dryRun: Bool) async throws -> AdoptResult {
        let name = Self.name(repoPath)
        let flags = [dryRun ? "dry-run" : nil, takeoverForeign ? "takeover" : nil, claudeLocalFallback ? "fallback" : nil, pruneGlobal ? "prune" : nil,
                     shadowOnly ? "shadow" : nil, agents == Agent.connectable || shadowOnly ? nil : "agents=" + agents.joined(separator: ",")]
        calls.append((["adopt", name] + flags.compactMap { $0 }).joined(separator: " "))
        if isSlow { try? await Task.sleep(for: .milliseconds(20)) }
        if let error = errors["adopt \(name)"] { throw CLIRunnerError.executionFailed(code: 1, stderr: error) }
        let inTheWay = (blocked[name] ?? []).filter { note in
            !shadowOnly && agents.contains(note["agent"] ?? "") && !(claudeLocalFallback && note["repair"]?.hasSuffix("fallback") == true)
        }
        if !inTheWay.isEmpty { throw BlockedFiles(try Self.answer(inTheWay), message: "MCPScope may not change this file") }
        guard planSHA == facts[name]?["plan_sha256"] as? String ?? "plan" else {
            throw CLIRunnerError.executionFailed(code: 1, stderr: "words that the app does not know")
        }
        if !dryRun {
            confirmed = confirm
            duringConnect()
            if let error = errors["connect \(name)"] { throw CLIRunnerError.executionFailed(code: 1, stderr: error) }
            connect(name, agents: agents)
        }
        let usual: [String: Any] = ["mode": shadowOnly ? "track_only" : "adopted", "slug": name, "repo_path": repoPath, "plan_sha256": "plan", "adopted_servers": []]
        return try Self.answer(usual.merging(plans[name] ?? [:]) { $1 })
    }

    func removeRepo(slug: String, clean: Bool) async throws -> RemoveRepoResult {
        calls.append("remove-repo \(slug)")
        (rows[slug], connected) = (nil, connected.subtracting([slug]))
        return try Self.answer(["removed": slug])
    }

    func restore(backupID: String) async throws -> RestoreResult {
        calls.append("restore \(backupID)")
        return try Self.answer(["backup_id": backupID, "restored_items": ["/tmp/dev/web-app/.mcp.json"], "removed_paths": [String]()])
    }

    func addServer(_ server: NewServer) async throws { calls.append("add \(server.name)") }

    func removeServer(name: String) async throws -> RemoveServerResult {
        calls.append("remove \(name)")
        return try Self.answer(["server": name, "repos": [String]()] as [String: Any])
    }

    func onboardPlan() async throws -> OnboardPlan {
        try Self.answer(["plan_sha256": "plan", "sources_scanned": [], "candidates": candidates, "warnings": warnings, "project_hints": hints.map {
            ["vendor": "claude", "repo_path": Self.path($0), "servers": ["notion"]] as [String: Any]
        }] as [String: Any])
    }

    func onboardApply(planSHA: String, servers: [String], vaultHeaders: Bool, pruneGlobal: Bool) async throws -> OnboardApplyResult {
        calls.append("import \(servers.joined(separator: ","))" + (pruneGlobal ? " prune" : ""))
        return try Self.answer(["dry_run": false, "plan_sha256": planSHA, "imported_servers": servers, "vaulted_servers": [], "skipped_servers": [],
                                "pruned_global": []] as [String: Any])
    }
}
